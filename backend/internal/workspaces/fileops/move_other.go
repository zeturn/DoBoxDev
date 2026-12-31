//go:build !linux && !windows

package fileops

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

var moveMu sync.Mutex

func moveNoReplace(src *os.Root, from string, dst *os.Root, to string) error {
	moveMu.Lock()
	defer moveMu.Unlock()
	info, err := src.Lstat(from)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		if err := os.Link(filepath.Join(src.Name(), from), filepath.Join(dst.Name(), to)); err != nil {
			return err
		}
		if err := src.Remove(from); err != nil {
			_ = dst.Remove(to)
			return err
		}
		return nil
	}
	if _, err := dst.Lstat(to); err == nil {
		return fs.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(filepath.Join(src.Name(), from), filepath.Join(dst.Name(), to))
}
