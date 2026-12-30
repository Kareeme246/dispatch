package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/usage"
)

var errNotARunFile = errors.New("this run has no such file")

func isRunLog(name string) bool {
	return name == ipc.EventsLog || name == ipc.DebugLog
}

func isRunFileName(name string) bool {
	if isRunLog(name) || name == ipc.LastOutput || name == ipc.SandboxBlocked || name == usage.FileName {
		return true
	}
	dir, base := path.Split(name)
	return dir == ipc.ArtifactDir+"/" && base != "" && base != "." && base != ".." && !strings.ContainsAny(base, "/\\\x00")
}

func (d *Daemon) openRunDir(runID string) (*os.Root, error) {
	run, err := d.store.GetRun(runID)
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(run.RunDir)
}

func openRunFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	if !isRunFileName(name) {
		return nil, nil, errNotARunFile
	}
	if dir, _ := path.Split(name); dir != "" {
		if info, err := root.Lstat(path.Clean(dir)); err != nil || !info.IsDir() {
			return nil, nil, errNotARunFile
		}
	}
	listed, err := root.Lstat(name)
	if err != nil || !listed.Mode().IsRegular() {
		return nil, nil, errNotARunFile
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(listed, opened) {
		_ = f.Close()
		return nil, nil, errNotARunFile
	}
	return f, opened, nil
}

func (d *Daemon) runFiles(runID string) ([]ipc.RunFile, error) {
	root, err := d.openRunDir(runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	names := []string{ipc.EventsLog, ipc.DebugLog, ipc.LastOutput, ipc.SandboxBlocked, usage.FileName}
	if info, err := root.Lstat(ipc.ArtifactDir); err == nil && info.IsDir() {
		dir, err := root.Open(ipc.ArtifactDir)
		if err != nil {
			return nil, err
		}
		entries, err := dir.ReadDir(-1)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.Type().IsRegular() {
				names = append(names, ipc.ArtifactDir+"/"+entry.Name())
			}
		}
	}
	files := []ipc.RunFile{}
	for _, name := range names {
		file, err := describeRunFile(root, name)
		if errors.Is(err, errNotARunFile) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, nil
}

func describeRunFile(root *os.Root, name string) (ipc.RunFile, error) {
	f, info, err := openRunFile(root, name)
	if err != nil {
		return ipc.RunFile{}, err
	}
	defer func() { _ = f.Close() }()
	file := ipc.RunFile{Name: name, Size: info.Size()}
	if isRunLog(name) || file.Size > ipc.MaxFileSize {
		return file, nil
	}
	sum := sha256.New()
	if file.Size, err = io.Copy(sum, f); err != nil {
		return ipc.RunFile{}, fmt.Errorf("read %s: %w", name, err)
	}
	file.SHA256 = hex.EncodeToString(sum.Sum(nil))
	return file, nil
}

func (d *Daemon) runFileChunk(params ipc.RunFileParams) (ipc.RunFileChunk, error) {
	root, err := d.openRunDir(params.ID)
	if err != nil {
		return ipc.RunFileChunk{}, err
	}
	defer func() { _ = root.Close() }()
	f, info, err := openRunFile(root, params.Name)
	if err != nil {
		return ipc.RunFileChunk{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.NewSectionReader(f, max(0, params.Offset), ipc.MaxFileChunk))
	return ipc.RunFileChunk{Data: data, Size: info.Size()}, err
}
