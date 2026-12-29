package config

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var masterIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (c *Config) MasterIDPath() string {
	return filepath.Join(c.BaseDir, "master_id")
}

func ValidMasterID(id string) bool {
	return masterIDPattern.MatchString(id)
}

func (c *Config) MasterID() (string, error) {
	path := c.MasterIDPath()
	id, err := readMasterID(path)
	if !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	id, err = newUUID()
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(c.BaseDir, "master_id.*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.WriteString(id + "\n")
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return "", err
	}
	if err := os.Link(tmp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return readMasterID(path)
}

func readMasterID(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(raw))
	if !ValidMasterID(id) {
		return "", fmt.Errorf("%s does not hold a valid master ID", path)
	}
	return id, nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
