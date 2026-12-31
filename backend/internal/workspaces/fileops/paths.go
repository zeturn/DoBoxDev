package fileops

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
)

// openDirectory walks one directory at a time so file operations can use a
// pinned parent and cannot resolve an intermediate symlink to .dobox.
func openDirectory(root *os.Root, name string, create bool) (*os.Root, error) {
	dir, err := root.OpenRoot(".")
	if err != nil || name == "." {
		return dir, err
	}
	for part := range strings.SplitSeq(name, "/") {
		if create {
			err = dir.Mkdir(part, 0755)
			if err != nil && !errors.Is(err, fs.ErrExist) {
				dir.Close()
				return nil, err
			}
		}
		next, err := openChildDirectory(dir, part)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func Move(root *os.Root, from, to string) Result {
	if !ValidPath(from) || !ValidPath(to) || from == "." || to == "." {
		return pathError()
	}
	if strings.HasPrefix(to, from+"/") {
		return Result{Error: "Move the folder to a location outside itself."}
	}
	src, err := openDirectory(root, path.Dir(from), false)
	if err != nil {
		return resultError(err)
	}
	defer src.Close()
	if _, err := src.Lstat(path.Base(from)); err != nil {
		return resultError(err)
	}
	dst, err := openDirectory(root, path.Dir(to), true)
	if err != nil {
		return resultError(err)
	}
	defer dst.Close()
	return resultError(moveNoReplace(src, path.Base(from), dst, path.Base(to)))
}
