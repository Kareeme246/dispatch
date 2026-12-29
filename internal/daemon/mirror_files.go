package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	copyAttempts     = 3
	syncFilesTimeout = 25 * time.Second
	copyTimeout      = 10 * time.Minute
)

var errFileMoved = errors.New("the file changed while it was copied")

func filesSettled(status model.RunStatus) bool {
	switch status {
	case model.RunBlocked, model.RunIdle, model.RunParked, model.RunAwaitingMerge:
		return true
	default:
		return status.IsTerminal()
	}
}

func (d *Daemon) queueCopy(run model.Run) {
	sl := d.serverLink(run.Owner)
	if sl == nil {
		return
	}
	sl.mu.Lock()
	sl.pending[run.ID] = true
	sl.mu.Unlock()
	kick(sl.copies)
}

func (sl *serverLink) takePending() (string, bool) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	for id := range sl.pending {
		delete(sl.pending, id)
		return id, true
	}
	return "", false
}

func (d *Daemon) copyLoop(ctx context.Context, sl *serverLink) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sl.copies:
		}
		for ctx.Err() == nil {
			client, err := sl.Client()
			if err != nil {
				break
			}
			id, ok := sl.takePending()
			if !ok {
				break
			}
			d.copySettled(ctx, sl, client, id)
		}
	}
}

func (d *Daemon) copySettled(ctx context.Context, sl *serverLink, client *ipc.Client, id string) {
	run, err := d.store.GetRun(id)
	if err != nil || run.Owner != sl.Target.Alias {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	refresh := true
	for copied := 1; copied > 0 && err == nil; refresh = false {
		copied, err = d.copyRunFiles(ctx, client, run, refresh)
	}
	if err != nil {
		var remote *ipc.RemoteError
		if !errors.As(err, &remote) && !errors.Is(err, errFileMoved) {
			sl.mu.Lock()
			sl.pending[id] = true
			sl.mu.Unlock()
		}
		d.logRun(run, debuglog.Entry{Level: "warn", Component: "files", RunID: run.ID, Host: run.Owner, Action: "files.copy", Error: err.Error()})
		_ = d.links.pause(ctx, handoffRetryDelay)
	}
	shown := d.shown(run)
	d.broadcastEvent("run.updated", &shown)
}

func (d *Daemon) syncRunFiles(ctx context.Context, id string) error {
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil || !run.IsMirror() || run.Handoff != "" {
		return err
	}
	_, client, err := d.serverClient(run.Owner)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, syncFilesTimeout)
	defer cancel()
	_, err = d.copyRunFiles(ctx, client, run, true)
	return err
}

func (d *Daemon) runFilesLock(id string) *sync.Mutex {
	d.links.fileMu.Lock()
	defer d.links.fileMu.Unlock()
	lock := d.links.files[id]
	if lock == nil {
		lock = &sync.Mutex{}
		d.links.files[id] = lock
	}
	return lock
}

func (d *Daemon) copyRunFiles(ctx context.Context, client *ipc.Client, run model.Run, refresh bool) (int, error) {
	lock := d.runFilesLock(run.ID)
	lock.Lock()
	defer lock.Unlock()
	root, err := os.OpenRoot(run.RunDir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(ipc.ArtifactDir, 0o755); err != nil {
		return 0, err
	}
	fetch := runFetcher{ctx: ctx, client: client, root: root, runID: run.ID, refresh: refresh}
	copied := 0
	for attempt := 1; ; attempt++ {
		n, err := fetch.all()
		copied += n
		if err == nil {
			break
		}
		if !errors.Is(err, errFileMoved) || attempt == copyAttempts {
			return copied, err
		}
	}
	if copied > 0 {
		_, err = d.store.SyncRunArtifacts(run)
	}
	return copied, err
}

type runFetcher struct {
	ctx     context.Context
	client  *ipc.Client
	root    *os.Root
	runID   string
	refresh bool
}

func (f *runFetcher) all() (copied int, err error) {
	var files []ipc.RunFile
	if _, err := f.client.Call(f.ctx, "run.files", ipc.RunFilesParams{ID: f.runID, Refresh: f.refresh}, &files); err != nil {
		return 0, err
	}
	f.refresh = false
	var moved error
	for _, file := range files {
		if !isRunFileName(file.Name) || !isRunLog(file.Name) && file.Size > ipc.MaxFileSize {
			continue
		}
		fetch := f.whole
		if isRunLog(file.Name) {
			fetch = f.log
		}
		changed, err := fetch(file)
		if changed {
			copied++
		}
		if errors.Is(err, errFileMoved) {
			moved = err
		} else if err != nil {
			return copied, fmt.Errorf("copy %s: %w", file.Name, err)
		}
	}
	return copied, moved
}

func (f runFetcher) chunk(name string, offset int64) (ipc.RunFileChunk, error) {
	var chunk ipc.RunFileChunk
	_, err := f.client.Call(f.ctx, "run.file", ipc.RunFileParams{ID: f.runID, Name: name, Offset: offset}, &chunk)
	return chunk, err
}

func (f runFetcher) log(file ipc.RunFile) (bool, error) {
	out, err := f.root.OpenFile(file.Name, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	defer func() { _ = out.Close() }()
	info, err := out.Stat()
	if err != nil {
		return false, err
	}
	offset := info.Size()
	if offset == file.Size {
		return false, nil
	}
	if offset > file.Size {
		offset = 0
	}
	for {
		chunk, err := f.chunk(file.Name, offset)
		if err != nil {
			return offset != info.Size(), err
		}
		if chunk.Size < offset {
			offset = 0
			continue
		}
		if offset == 0 {
			if err := out.Truncate(0); err != nil {
				return false, err
			}
		}
		if len(chunk.Data) == 0 {
			return true, nil
		}
		if _, err := out.WriteAt(chunk.Data, offset); err != nil {
			return true, err
		}
		offset += int64(len(chunk.Data))
		if offset >= chunk.Size {
			return true, nil
		}
	}
}

func (f runFetcher) whole(file ipc.RunFile) (bool, error) {
	if f.sum(file.Name) == file.SHA256 {
		return false, nil
	}
	dir, base := path.Split(file.Name)
	temp := dir + "." + base + ".part"
	out, err := f.root.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.root.Remove(temp) }()
	sum := sha256.New()
	err = f.stream(file, io.MultiWriter(out, sum))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if hex.EncodeToString(sum.Sum(nil)) != file.SHA256 {
		return false, errFileMoved
	}
	return true, f.root.Rename(temp, file.Name)
}

func (f runFetcher) stream(file ipc.RunFile, out io.Writer) error {
	for offset := int64(0); offset < file.Size; {
		chunk, err := f.chunk(file.Name, offset)
		if err != nil {
			var remote *ipc.RemoteError
			if errors.As(err, &remote) {
				return errFileMoved
			}
			return err
		}
		if len(chunk.Data) == 0 || chunk.Size != file.Size {
			return errFileMoved
		}
		if _, err := out.Write(chunk.Data); err != nil {
			return err
		}
		offset += int64(len(chunk.Data))
	}
	return nil
}

func (f runFetcher) sum(name string) string {
	in, _, err := openRunFile(f.root, name)
	if err != nil {
		return ""
	}
	defer func() { _ = in.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, in); err != nil {
		return ""
	}
	return hex.EncodeToString(sum.Sum(nil))
}
