package config

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

var (
	ErrLocked = errors.New("locked by another process")
	flock     = syscall.Flock
)

func (c *Config) Lock(name string, wait bool) (release func(), err error) {
	if err := c.EnsureDirs(); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(c.BaseDir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	for {
		err = flock(int(lock.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return func() { _ = lock.Close() }, nil
}

func (c *Config) Update(mutate func(*Config)) error {
	release, err := c.Lock(filepath.Base(c.ConfigPath())+".lock", true)
	if err != nil {
		return err
	}
	defer release()
	fresh, err := Load(c.BaseDir)
	if err != nil {
		return err
	}
	mutate(fresh)
	if err := fresh.Save(); err != nil {
		return err
	}
	mutate(c)
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
