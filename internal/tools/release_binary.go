package tools

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxBinarySize = 512 << 20

func (m *Manager) DownloadBinary(ctx context.Context, version, goos, goarch, dir string) (string, error) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !IsValidReleaseTag("v" + version) {
		return "", fmt.Errorf("%s is not a released version", version)
	}
	base := fmt.Sprintf("https://github.com/%s/releases/download/v%s/", RepoSlug, version)
	name := fmt.Sprintf("dispatch_%s_%s_%s.tar.gz", version, goos, goarch)
	archive, sums := filepath.Join(dir, name), filepath.Join(dir, "checksums.txt")
	for path, url := range map[string]string{archive: base + name, sums: base + "checksums.txt"} {
		if _, stderr, err := m.runner.Run(ctx, "", "curl", "-fsSL", "-o", path, url); err != nil {
			return "", fmt.Errorf("download %s: %s", url, compactError(stderr, err))
		}
	}
	if err := verifyChecksum(archive, sums); err != nil {
		return "", err
	}
	target := filepath.Join(dir, binaryName)
	return target, extractBinary(archive, target)
}

func verifyChecksum(archive, sums string) error {
	list, err := os.ReadFile(sums)
	if err != nil {
		return err
	}
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, in); err != nil {
		return err
	}
	name := filepath.Base(archive)
	for line := range strings.SplitSeq(string(list), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			if strings.EqualFold(fields[0], hex.EncodeToString(sum.Sum(nil))) {
				return nil
			}
			return fmt.Errorf("checksum of %s does not match", name)
		}
	}
	return fmt.Errorf("no checksum published for %s", name)
}

func extractBinary(archive, target string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	unzipped, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	files := tar.NewReader(unzipped)
	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s holds no %s binary", filepath.Base(archive), binaryName)
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg || filepath.Base(header.Name) != binaryName {
			continue
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(files, maxBinarySize))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	}
}
