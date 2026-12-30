//go:build !windows

package hubstore

import "os"

func replaceFile(tmp, destPath string) error {
	return os.Rename(tmp, destPath)
}
