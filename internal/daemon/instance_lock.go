package daemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

const DefaultStopWait = 5 * time.Second

var daemonLockWait = 2 * time.Second

type instanceLock struct {
	file *os.File
	path string
}

func acquireInstanceLock(ctx context.Context, path string, wait time.Duration) (*instanceLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon lock %s: %w", path, err)
	}
	deadline := time.Now().Add(wait)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		lockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if lockErr == nil {
			return &instanceLock{file: f, path: path}, nil
		}
		if !errors.Is(lockErr, syscall.EWOULDBLOCK) && !errors.Is(lockErr, syscall.EAGAIN) {
			_ = f.Close()
			return nil, fmt.Errorf("lock daemon %s: %w", path, lockErr)
		}
		if wait <= 0 || !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("another daemon already owns %s (lock %s held)", filepath.Dir(path), path)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *instanceLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}

func IsLockHeld(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	f, err := os.OpenFile(cfg.LockPath(), os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func WaitUntilStopped(ctx context.Context, cfg *config.Config, pid int, wait time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if wait <= 0 {
		wait = DefaultStopWait
	}
	if pid <= 0 && cfg != nil {
		pid = readPIDFile(cfg.PIDPath())
	}
	deadline := time.Now().Add(wait)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		locked := cfg != nil && IsLockHeld(cfg)
		alive := !locked && pid > 0 && pid != os.Getpid() && isProcessAlive(pid)
		if !locked && !alive {
			return nil
		}
		if !time.Now().Before(deadline) {
			if alive {
				return fmt.Errorf("daemon pid %d did not exit within %s", pid, wait)
			}
			return fmt.Errorf("daemon did not finish shutting down within %s", wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func isProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	return !isZombieProcess(pid)
}

func isZombieProcess(pid int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	stat := strings.TrimSpace(string(out))
	if stat == "" {
		return true
	}
	return strings.HasPrefix(stat, "Z")
}

func readPIDFile(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func bindOwnedSocket(sockPath string) (net.Listener, os.FileInfo, error) {
	if _, err := os.Stat(sockPath); err == nil {
		conn, dialErr := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("daemon already listening on %s", sockPath)
		}
	}
	tmpPath, err := tempSocketPath(filepath.Dir(sockPath))
	if err != nil {
		return nil, nil, fmt.Errorf("allocate temp socket %s: %w", sockPath, err)
	}
	ln, err := net.Listen("unix", tmpPath)
	if err != nil {
		return nil, nil, fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	_ = os.Chmod(tmpPath, 0o600)
	info, err := os.Lstat(tmpPath)
	if err != nil {
		_ = ln.Close()
		_ = os.Remove(tmpPath)
		return nil, nil, fmt.Errorf("stat daemon socket %s: %w", sockPath, err)
	}
	if err := os.Rename(tmpPath, sockPath); err != nil {
		_ = ln.Close()
		_ = os.Remove(tmpPath)
		return nil, nil, fmt.Errorf("install daemon socket %s: %w", sockPath, err)
	}
	return ln, info, nil
}

func tempSocketPath(dir string) (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, "."+hex.EncodeToString(buf[:])), nil
}

func writeOwnedPIDFile(baseDir, pidPath string) (os.FileInfo, error) {
	tmp, err := os.CreateTemp(baseDir, "daemon.pid.*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(strconv.Itoa(os.Getpid()) + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	info, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := os.Rename(tmpPath, pidPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return info, nil
}

func removeOwnedFile(path string, owned os.FileInfo) {
	if owned == nil {
		return
	}
	cur, err := os.Lstat(path)
	if err != nil {
		return
	}
	if os.SameFile(cur, owned) {
		_ = os.Remove(path)
	}
}

func streamCommandLines(ctx context.Context, name string, args []string, onLine func(string)) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return
	}
	_ = pw.Close()

	done := make(chan struct{})
	closeRead := sync.OnceFunc(func() {
		_ = pr.Close()
	})
	go func() {
		select {
		case <-ctx.Done():
			closeRead()
		case <-done:
		}
	}()

	scanner := bufio.NewScanner(pr)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)
	for scanner.Scan() {
		onLine(scanner.Text())
	}
	close(done)
	closeRead()
	_ = cmd.Wait()
}
