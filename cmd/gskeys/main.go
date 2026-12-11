// Command gskeys creates the service's signing and HMAC keys in SSM
// Parameter Store and writes the matching .well-known files.
//
//	gskeys create -issuer URL -key-id ID -signing-key-param NAME -mac-key-param NAME [flags] [-yes]
//	gskeys files  -issuer URL -key-id ID -signing-key-param NAME [flags]
//
// create generates both keys in memory, stores them as SecureString
// parameters (never replacing existing ones), reads the signing key back to
// check it, and writes the two public files to -out. Without -yes it only
// prints what it would do. files rebuilds the public files from the stored
// signing key and changes nothing in AWS.
//
// Private key material is never written to disk or printed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"gameservices/internal/keys"
)

type tagFlags map[string]string

func (t tagFlags) String() string { return fmt.Sprint(map[string]string(t)) }

func (t tagFlags) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" || val == "" {
		return errors.New("use KEY=VALUE")
	}
	t[k] = val
	return nil
}

func main() {
	if len(os.Args) < 2 || (os.Args[1] != "create" && os.Args[1] != "files") {
		fmt.Fprintln(os.Stderr, "usage: gskeys create|files -issuer URL -key-id ID -signing-key-param NAME [-mac-key-param NAME] [-out DIR] [-profile P] [-region R] [-tag K=V]... [-yes]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	var s keys.Setup
	tags := tagFlags{}
	fs.StringVar(&s.Issuer, "issuer", "", "https issuer URL serving the .well-known files, no trailing slash")
	fs.StringVar(&s.KeyID, "key-id", "", "key ID (kid) for tokens and the JWKS")
	fs.StringVar(&s.SigningKeyParam, "signing-key-param", "", "SSM parameter for the RSA signing key")
	fs.StringVar(&s.MACKeyParam, "mac-key-param", "", "SSM parameter for the HMAC key (create only)")
	fs.Var(tags, "tag", "tag for created parameters, KEY=VALUE (repeatable)")
	outDir := fs.String("out", filepath.Join("out", "well-known"), "folder for the .well-known files; must not already hold them")
	profile := fs.String("profile", "", "AWS shared config profile")
	region := fs.String("region", "", "AWS region")
	yes := fs.Bool("yes", false, "create: actually store the keys")
	_ = fs.Parse(os.Args[2:])
	s.Tags = tags

	validate := s.Validate
	if cmd == "files" {
		validate = s.ValidateFiles
	}
	if err := validate(); err != nil {
		fail(err)
	}

	if cmd == "create" && !*yes {
		fmt.Println("Would create, in", describeTarget(*profile, *region)+":")
		fmt.Printf("  SecureString %s (RSA %d bit, PKCS#8 PEM)\n", s.SigningKeyParam, keys.SigningKeyBits)
		fmt.Printf("  SecureString %s (%d random bytes, base64)\n", s.MACKeyParam, keys.MACKeyBytes)
		if len(tags) > 0 {
			fmt.Println("  tags:", sortedTags(tags))
		}
		fmt.Println("and write", filepath.Join(*outDir, keys.OpenIDConfigurationPath), "and", filepath.Join(*outDir, keys.JWKSPath))
		fmt.Println("for issuer", s.Issuer, "with key ID", s.KeyID+".")
		fmt.Println("Existing parameters are never replaced. Run again with -yes to do it.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st, err := newSSMStore(ctx, *profile, *region)
	if err != nil {
		fail(err)
	}

	var res keys.Result
	if cmd == "create" {
		res, err = keys.Create(ctx, st, s, *outDir)
	} else {
		res, err = keys.RebuildFiles(ctx, st, s, *outDir)
	}
	if err != nil {
		fail(err)
	}
	if cmd == "create" {
		fmt.Println("Stored", s.SigningKeyParam, "and", s.MACKeyParam, "in", describeTarget(*profile, *region)+".")
	}
	fmt.Println("Signing key", res.KeyID, "public fingerprint", res.Fingerprint)
	for _, f := range res.Files {
		fmt.Println("Wrote", f)
	}
	fmt.Println("Upload both files with content type application/json at the same paths under the issuer.")
}

func describeTarget(profile, region string) string {
	p, r := profile, region
	if p == "" {
		p = "default profile"
	} else {
		p = "profile " + p
	}
	if r == "" {
		r = "its default region"
	}
	return p + ", " + r
}

func sortedTags(t map[string]string) string {
	var parts []string
	for k, v := range t {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

// ssmStore implements keys.Store with SSM Parameter Store. SecureString
// parameters use the AWS-managed key, which has no monthly charge.
type ssmStore struct{ client *ssm.Client }

func newSSMStore(ctx context.Context, profile, region string) (*ssmStore, error) {
	var opts []func(*config.LoadOptions) error
	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		return nil, errors.New("no AWS region; pass -region")
	}
	return &ssmStore{client: ssm.NewFromConfig(cfg)}, nil
}

func (s *ssmStore) Exists(ctx context.Context, name string) (bool, error) {
	_, err := s.client.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(false)})
	var notFound *types.ParameterNotFound
	if errors.As(err, &notFound) {
		return false, nil
	}
	return err == nil, err
}

func (s *ssmStore) PutSecret(ctx context.Context, name, value string, tags map[string]string) error {
	in := &ssm.PutParameterInput{
		Name:      aws.String(name),
		Value:     aws.String(value),
		Type:      types.ParameterTypeSecureString,
		Tier:      types.ParameterTierStandard,
		Overwrite: aws.Bool(false),
	}
	for k, v := range tags {
		in.Tags = append(in.Tags, types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}
	_, err := s.client.PutParameter(ctx, in)
	var exists *types.ParameterAlreadyExists
	if errors.As(err, &exists) {
		return fmt.Errorf("%w: %s", keys.ErrParameterExists, name)
	}
	return err
}

func (s *ssmStore) GetSecret(ctx context.Context, name string) (string, error) {
	out, err := s.client.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.Parameter.Value), nil
}
