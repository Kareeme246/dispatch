package sandbox

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const maxFileName = 200

func Pack(files map[string]File) (*bytes.Reader, error) {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !filepath.IsLocal(name) || path.Clean(name) != name {
			return nil, fmt.Errorf("%q is not a path inside the sandbox home", name)
		}
		file := files[name]
		header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(file.Mode), Size: int64(len(file.Data))}
		if err := w.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := w.Write(file.Data); err != nil {
			return nil, err
		}
		if out.Len() > MaxFilesIn {
			return nil, fmt.Errorf("the prompts and scripts are larger than %d MB together", MaxFilesIn>>20)
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return bytes.NewReader(out.Bytes()), nil
}

type File struct {
	Data []byte
	Mode os.FileMode
}

func unpack(stream io.Reader, to string, limits Limits) ([]string, error) {
	parent := filepath.Dir(to)
	fresh, err := os.MkdirTemp(parent, "."+filepath.Base(to)+"-new-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(fresh) }()
	if err := os.Chmod(fresh, 0o755); err != nil {
		return nil, err
	}
	refused, err := unpackInto(stream, fresh, limits)
	if err != nil {
		return refused, err
	}
	return refused, replaceDir(fresh, to)
}

func unpackInto(stream io.Reader, dir string, limits Limits) ([]string, error) {
	const perFile = 4 << 10
	capped := &io.LimitedReader{R: stream, N: limits.TotalBytes + int64(limits.Files)*perFile + 1}
	archive := tar.NewReader(capped)
	refused := []string{}
	seen := map[string]bool{}
	var total int64
	for entries := 0; ; entries++ {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			_, err = io.Copy(io.Discard, capped)
			if err == nil && capped.N <= 0 {
				err = errors.New("the files are larger than dispatch accepts")
			}
			return refused, err
		}
		if capped.N <= 0 {
			return refused, fmt.Errorf("the files are larger than %d MB together", limits.TotalBytes>>20)
		}
		if err != nil {
			return refused, fmt.Errorf("read the files from the sandbox: %w", err)
		}
		if entries >= limits.Files {
			return refused, fmt.Errorf("there are more than %d files", limits.Files)
		}
		name := strings.TrimPrefix(header.Name, "./")
		if why := refuseFile(header, name, seen, limits); why != "" {
			refused = append(refused, fmt.Sprintf("%.80q: %s", header.Name, why))
			continue
		}
		seen[strings.ToLower(name)] = true
		if total += header.Size; total > limits.TotalBytes {
			return refused, fmt.Errorf("the files are larger than %d MB together", limits.TotalBytes>>20)
		}
		if err := writeNew(filepath.Join(dir, name), archive); err != nil {
			return refused, err
		}
	}
}

func refuseFile(header *tar.Header, name string, seen map[string]bool, limits Limits) string {
	switch {
	case header.Typeflag != tar.TypeReg:
		return "not a regular file"
	case name == "" || len(name) > maxFileName || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\"):
		return "not a plain file name"
	case strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return "not a plain file name"
	case seen[strings.ToLower(name)]:
		return "same name as another file"
	case header.Size > limits.FileBytes:
		return fmt.Sprintf("larger than %d MB", limits.FileBytes>>20)
	default:
		return ""
	}
}

func writeNew(target string, from io.Reader) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Close())
}

func replaceDir(fresh, target string) error {
	info, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		return os.Rename(fresh, target)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		old := fresh + "-old"
		if err := os.Rename(target, old); err != nil {
			return err
		}
		if err := os.Rename(fresh, target); err != nil {
			return errors.Join(err, os.Rename(old, target))
		}
		return os.RemoveAll(old)
	}
	return syncDir(fresh, target)
}

func syncDir(fresh, target string) error {
	incoming, err := os.ReadDir(fresh)
	if err != nil {
		return err
	}
	existing, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	existingByLower := make(map[string][]os.DirEntry, len(existing))
	for _, entry := range existing {
		lower := strings.ToLower(entry.Name())
		existingByLower[lower] = append(existingByLower[lower], entry)
	}
	keepLower := make(map[string]bool, len(incoming))
	for _, entry := range incoming {
		name := entry.Name()
		lower := strings.ToLower(name)
		keepLower[lower] = true
		exactRegular := false
		for _, prev := range existingByLower[lower] {
			if prev.Name() == name && prev.Type().IsRegular() {
				exactRegular = true
				continue
			}
			if err := os.RemoveAll(filepath.Join(target, prev.Name())); err != nil {
				return err
			}
		}
		src := filepath.Join(fresh, name)
		dst := filepath.Join(target, name)
		if exactRegular && sameFileContents(src, dst) {
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	for _, entry := range existing {
		if !keepLower[strings.ToLower(entry.Name())] {
			if err := os.RemoveAll(filepath.Join(target, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameFileContents(a, b string) bool {
	infoA, errA := os.Lstat(a)
	infoB, errB := os.Lstat(b)
	if errA != nil || errB != nil || !infoA.Mode().IsRegular() || !infoB.Mode().IsRegular() || infoA.Size() != infoB.Size() {
		return false
	}
	dataA, errA := os.ReadFile(a)
	dataB, errB := os.ReadFile(b)
	return errA == nil && errB == nil && bytes.Equal(dataA, dataB)
}
