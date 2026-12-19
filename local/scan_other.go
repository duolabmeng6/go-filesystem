//go:build !darwin && !linux

package local

import (
	"os"
	"path/filepath"
)

func (a *Adapter) openScanDirectory(parent string) (*os.File, error) {
	dir, _, err := a.existingDirectory(parent)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	return f, mapLocalError(err)
}

func scanItem(dir *os.File, name string) (os.FileInfo, error) {
	return os.Lstat(filepath.Join(dir.Name(), name))
}
