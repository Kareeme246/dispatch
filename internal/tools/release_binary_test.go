package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

type releaseServer struct {
	archive []byte
	sums    string
	urls    []string
}

func (r *releaseServer) LookPath(file string) (string, error) { return file, nil }

func (r *releaseServer) Run(_ context.Context, _ string, _ string, args ...string) ([]byte, []byte, error) {
	path, url := args[2], args[3]
	r.urls = append(r.urls, url)
	content := r.archive
	if strings.HasSuffix(url, "checksums.txt") {
		content = []byte(r.sums)
	}
	return nil, nil, os.WriteFile(path, content, 0o644)
}

func releaseArchive(t *testing.T, content string) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	files := tar.NewWriter(zipped)
	for name, body := range map[string]string{"README.md": "read me", "dispatch": content} {
		if err := files.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := files.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestDownloadBinaryChecksTheChecksum(t *testing.T) {
	archive := releaseArchive(t, "the binary")
	sum := sha256.Sum256(archive)
	release := &releaseServer{archive: archive, sums: hex.EncodeToString(sum[:]) + "  dispatch_1.2.3_linux_amd64.tar.gz\n"}
	path, err := NewManager(release).DownloadBinary(context.Background(), "1.2.3", "linux", "amd64", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "the binary" {
		t.Fatalf("unexpected binary %q", got)
	}
	if !strings.Contains(strings.Join(release.urls, " "), "/releases/download/v1.2.3/dispatch_1.2.3_linux_amd64.tar.gz") {
		t.Fatalf("unexpected urls %v", release.urls)
	}
	release.archive = releaseArchive(t, "something else")
	if _, err := NewManager(release).DownloadBinary(context.Background(), "v1.2.3", "linux", "amd64", t.TempDir()); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	release.sums = ""
	if _, err := NewManager(release).DownloadBinary(context.Background(), "1.2.3", "linux", "amd64", t.TempDir()); err == nil || !strings.Contains(err.Error(), "no checksum") {
		t.Fatalf("expected a missing checksum error, got %v", err)
	}
	if _, err := NewManager(release).DownloadBinary(context.Background(), "dev", "linux", "amd64", t.TempDir()); err == nil {
		t.Fatal("a development build has no release")
	}
}
