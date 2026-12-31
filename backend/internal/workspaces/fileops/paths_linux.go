package fileops

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func openChildDirectory(root *os.Root, name string) (*os.Root, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	return os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", fd))
}

func openRegular(root *os.Root, name string) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func moveNoReplace(src *os.Root, from string, dst *os.Root, to string) error {
	srcDir, err := src.Open(".")
	if err != nil {
		return err
	}
	defer srcDir.Close()
	dstDir, err := dst.Open(".")
	if err != nil {
		return err
	}
	defer dstDir.Close()
	return unix.Renameat2(int(srcDir.Fd()), from, int(dstDir.Fd()), to, unix.RENAME_NOREPLACE)
}
