package config

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func (c *Config) Update(mutate func(*Config)) error {
	if err := c.EnsureDirs(); err != nil {
		return err
	}
	lock, err := os.OpenFile(c.ConfigPath()+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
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
