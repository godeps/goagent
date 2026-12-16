//go:build !windows

package platform

import (
	"errors"
	"os"
)

func Private(path string, info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0077 == 0
}
func PrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || !Private(path, info) {
		return errors.New("connection directory must be private (0700) and not a symlink")
	}
	return nil
}
