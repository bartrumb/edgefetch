//go:build !linux

package priv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LockDownSecretPaths is a no-op on non-Linux development platforms (macOS / Windows).
func LockDownSecretPaths(_ ...string) error {
	return nil
}

// LockDownSecretPathsStrict is a no-op on non-Linux development platforms (macOS / Windows).
func LockDownSecretPathsStrict(_ ...string) error {
	return nil
}

// PrepareHubDataDir ensures `hubDir` exists as a non-symlink directory (`0700`) on non-Linux platforms.
func PrepareHubDataDir(_, hubDir string) error {
	if strings.TrimSpace(hubDir) == "" {
		return errors.New("hub data directory must not be empty")
	}
	clean := filepath.Clean(hubDir)
	lst, err := os.Lstat(clean)
	if err == nil {
		if lst.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink hub data directory %s", clean)
		}
		if !lst.IsDir() {
			return fmt.Errorf("hub data path %s is not a directory", clean)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat %s: %w", clean, err)
	}
	if err := os.MkdirAll(clean, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", clean, err)
	}
	return nil
}

// DropRoot is a no-op on non-Linux development platforms (macOS / Windows).
func DropRoot() error {
	return nil
}
