package keys

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gameservices/internal/tokens"
)

// Store holds secret parameters. The deployed implementation is SSM
// Parameter Store with SecureString parameters.
type Store interface {
	// Exists reports whether a parameter exists, without reading its value.
	Exists(ctx context.Context, name string) (bool, error)
	// PutSecret creates an encrypted parameter. It must fail rather than
	// replace an existing one.
	PutSecret(ctx context.Context, name, value string, tags map[string]string) error
	// GetSecret reads and decrypts a parameter.
	GetSecret(ctx context.Context, name string) (string, error)
}

// ErrParameterExists means a key parameter already exists. Replacing keys
// signs players out, so setup never overwrites them.
var ErrParameterExists = errors.New("key parameter already exists")

// Setup describes one key setup.
type Setup struct {
	Issuer          string // https URL serving the .well-known files, no trailing slash
	KeyID           string // kid published in the JWKS and put in tokens
	SigningKeyParam string
	MACKeyParam     string
	Tags            map[string]string
}

// Result describes what Create did. It holds no secret material.
type Result struct {
	KeyID       string
	Fingerprint string
	Files       []string
}

var (
	paramName = regexp.MustCompile(`^(/[A-Za-z0-9_.-]+)+$`)
	keyID     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// ValidateFiles checks what publishing the .well-known files needs.
func (s Setup) ValidateFiles() error {
	if !strings.HasPrefix(s.Issuer, "https://") || strings.HasSuffix(s.Issuer, "/") {
		return errors.New("issuer must be an https URL without a trailing slash")
	}
	if !keyID.MatchString(s.KeyID) {
		return errors.New("key ID must be 1 to 64 letters, digits, '.', '_' or '-'")
	}
	return validateParam(s.SigningKeyParam)
}

// Validate checks a full setup before anything is generated or stored.
func (s Setup) Validate() error {
	if err := s.ValidateFiles(); err != nil {
		return err
	}
	if err := validateParam(s.MACKeyParam); err != nil {
		return err
	}
	if s.SigningKeyParam == s.MACKeyParam {
		return errors.New("the two key parameters must differ")
	}
	return nil
}

func validateParam(p string) error {
	if !paramName.MatchString(p) || len(p) > 1011 {
		return fmt.Errorf("parameter name %q must be a path such as /service/env/name", p)
	}
	return nil
}

// Create generates both keys, stores them, reads the signing key back to
// check it, and writes the .well-known files into outDir. It stores nothing if
// either parameter already exists, and writes no files if storing fails.
// Private key material never leaves memory except through the Store.
func Create(ctx context.Context, st Store, s Setup, outDir string) (Result, error) {
	if err := s.Validate(); err != nil {
		return Result{}, err
	}
	if err := checkFilesAbsent(outDir); err != nil {
		return Result{}, err
	}
	for _, p := range []string{s.SigningKeyParam, s.MACKeyParam} {
		exists, err := st.Exists(ctx, p)
		if err != nil {
			return Result{}, fmt.Errorf("checking %s: %w", p, err)
		}
		if exists {
			return Result{}, fmt.Errorf("%w: %s", ErrParameterExists, p)
		}
	}

	signing, err := NewSigningKey()
	if err != nil {
		return Result{}, err
	}
	signingPEM, err := EncodeSigningKey(signing)
	if err != nil {
		return Result{}, err
	}
	mac, err := NewMACKey()
	if err != nil {
		return Result{}, err
	}

	if err := st.PutSecret(ctx, s.SigningKeyParam, signingPEM, s.Tags); err != nil {
		return Result{}, fmt.Errorf("storing %s: %w", s.SigningKeyParam, err)
	}
	if err := st.PutSecret(ctx, s.MACKeyParam, EncodeMACKey(mac), s.Tags); err != nil {
		return Result{}, fmt.Errorf("storing %s (the signing key was stored; delete it before retrying): %w", s.MACKeyParam, err)
	}

	// Read back and compare, so the published files match what the service will load.
	stored, err := loadPublicKey(ctx, st, s.SigningKeyParam)
	if err != nil {
		return Result{}, err
	}
	if !stored.Equal(&signing.PublicKey) {
		return Result{}, errors.New("stored signing key does not match the generated key")
	}
	storedMAC, err := st.GetSecret(ctx, s.MACKeyParam)
	if err != nil {
		return Result{}, fmt.Errorf("reading back %s: %w", s.MACKeyParam, err)
	}
	if _, err := ParseMACKey(storedMAC); err != nil {
		return Result{}, err
	}

	files, err := WriteFiles(outDir, s.Issuer, s.KeyID, stored)
	if err != nil {
		return Result{}, err
	}
	return Result{KeyID: s.KeyID, Fingerprint: Fingerprint(stored), Files: files}, nil
}

// RebuildFiles writes the .well-known files from the stored signing key, for
// when the files are lost. It changes nothing in the store.
func RebuildFiles(ctx context.Context, st Store, s Setup, outDir string) (Result, error) {
	if err := s.ValidateFiles(); err != nil {
		return Result{}, err
	}
	if err := checkFilesAbsent(outDir); err != nil {
		return Result{}, err
	}
	pub, err := loadPublicKey(ctx, st, s.SigningKeyParam)
	if err != nil {
		return Result{}, err
	}
	files, err := WriteFiles(outDir, s.Issuer, s.KeyID, pub)
	if err != nil {
		return Result{}, err
	}
	return Result{KeyID: s.KeyID, Fingerprint: Fingerprint(pub), Files: files}, nil
}

func loadPublicKey(ctx context.Context, st Store, param string) (*rsa.PublicKey, error) {
	pemText, err := st.GetSecret(ctx, param)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", param, err)
	}
	key, err := ParseSigningKey(pemText)
	if err != nil {
		return nil, err
	}
	return &key.PublicKey, nil
}

// Well-known file paths, relative to the issuer and to outDir.
const (
	OpenIDConfigurationPath = ".well-known/openid-configuration"
	JWKSPath                = ".well-known/jwks.json"
)

// WriteFiles writes the OpenID configuration and JWKS under outDir, laid out
// as they are served, refusing to replace existing files.
func WriteFiles(outDir, issuer, kid string, pub *rsa.PublicKey) ([]string, error) {
	jwks, err := tokens.JWKS(map[string]*rsa.PublicKey{kid: pub})
	if err != nil {
		return nil, err
	}
	config, err := tokens.OpenIDConfiguration(issuer)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(outDir, ".well-known"), 0o755); err != nil {
		return nil, err
	}
	var written []string
	for _, f := range []struct {
		rel  string
		body []byte
	}{{OpenIDConfigurationPath, config}, {JWKSPath, jwks}} {
		path := filepath.Join(outDir, filepath.FromSlash(f.rel))
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return written, err
		}
		_, werr := file.Write(f.body)
		cerr := file.Close()
		if werr != nil {
			return written, werr
		}
		if cerr != nil {
			return written, cerr
		}
		written = append(written, path)
	}
	return written, nil
}

func checkFilesAbsent(outDir string) error {
	for _, rel := range []string{OpenIDConfigurationPath, JWKSPath} {
		path := filepath.Join(outDir, filepath.FromSlash(rel))
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists; choose an empty output folder", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
