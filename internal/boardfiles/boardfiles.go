// Package boardfiles writes published leaderboard files: to S3 on AWS, where
// CloudFront serves them, and to a local folder for the local server.
package boardfiles

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// CacheControl is set on every file, so readers see a board at most a
// minute old.
const CacheControl = "public, max-age=60"

// cleanPath refuses paths that could leave the files' base.
func cleanPath(p string) (string, error) {
	c := path.Clean(p)
	if p == "" || c != p || strings.HasPrefix(c, "/") || strings.HasPrefix(c, "..") || strings.Contains(c, "\\") {
		return "", errors.New("boardfiles: invalid path")
	}
	return c, nil
}

// S3 writes files under one prefix of a bucket, and nowhere else.
type S3 struct {
	client *s3.Client
	bucket string
	prefix string
}

// NewS3 returns an S3 publisher. prefix is put in front of every file's
// path, such as "leaderboards/".
func NewS3(client *s3.Client, bucket, prefix string) *S3 {
	return &S3{client: client, bucket: bucket, prefix: prefix}
}

// PublishFile implements leaderboards.Publisher.
func (p *S3) PublishFile(ctx context.Context, name string, body []byte) error {
	clean, err := cleanPath(name)
	if err != nil {
		return err
	}
	_, err = p.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:       aws.String(p.bucket),
		Key:          aws.String(p.prefix + clean),
		Body:         bytes.NewReader(body),
		ContentType:  aws.String("application/json"),
		CacheControl: aws.String(CacheControl),
	})
	return err
}

// Folder writes files under a local directory, replacing each atomically.
type Folder struct {
	dir string
}

// NewFolder returns a Folder publisher for dir.
func NewFolder(dir string) *Folder { return &Folder{dir: dir} }

// PublishFile implements leaderboards.Publisher.
func (f *Folder) PublishFile(_ context.Context, name string, body []byte) error {
	clean, err := cleanPath(name)
	if err != nil {
		return err
	}
	target := filepath.Join(f.dir, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// Memory keeps files in memory, for tests.
type Memory struct {
	mu    sync.Mutex
	files map[string][]byte
}

// NewMemory returns an empty Memory publisher.
func NewMemory() *Memory { return &Memory{files: map[string][]byte{}} }

// PublishFile implements leaderboards.Publisher.
func (m *Memory) PublishFile(_ context.Context, name string, body []byte) error {
	clean, err := cleanPath(name)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[clean] = bytes.Clone(body)
	return nil
}

// File returns a published file, or nil if none.
func (m *Memory) File(name string) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.files[name])
}
