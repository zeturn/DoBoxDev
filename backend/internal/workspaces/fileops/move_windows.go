package fileops

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func moveNoReplace(src *os.Root, from string, dst *os.Root, to string) error {
	oldName, err := windows.UTF16PtrFromString(filepath.Join(src.Name(), from))
	if err != nil {
		return err
	}
	newName, err := windows.UTF16PtrFromString(filepath.Join(dst.Name(), to))
	if err != nil {
		return err
	}
	return windows.MoveFile(oldName, newName)
}
