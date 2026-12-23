//go:build !windows

package fsutil

import (
	"fmt"
	"os"
)

func EnsurePrivateDir(path string) error {
	if err := ensureDir(path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return fmt.Errorf("chmod dir: %w", err)
	}
	return nil
}

func RestrictFile(path string) error {
	return os.Chmod(path, 0o600)
}

func restrictOpenFile(f *os.File) error {
	return f.Chmod(0o600)
}
