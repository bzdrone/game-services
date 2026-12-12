package boardfiles

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPathsStayUnderTheBase(t *testing.T) {
	for _, bad := range []string{"", "/x.json", "../x.json", "a/../../x.json", "a/../b.json", "a\\b.json", "./a.json"} {
		if _, err := cleanPath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if p, err := cleanPath("time-to-spare/1.json"); err != nil || p != "time-to-spare/1.json" {
		t.Errorf("good path: %q %v", p, err)
	}
}

func TestFolderReplacesFiles(t *testing.T) {
	dir := t.TempDir()
	f := NewFolder(dir)
	ctx := context.Background()
	for _, body := range []string{"first", "second"} {
		if err := f.PublishFile(ctx, "b/1.json", []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, "b", "1.json"))
	if err != nil || string(got) != "second" {
		t.Fatalf("file %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b", "1.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("temporary file left: %v", err)
	}
	if err := f.PublishFile(ctx, "../escape.json", []byte("x")); err == nil {
		t.Fatal("escaping path accepted")
	}
}
