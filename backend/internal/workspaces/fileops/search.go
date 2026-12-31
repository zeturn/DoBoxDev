package fileops

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

const scanSize = 1 << 20

func excluded(name string) bool {
	for _, part := range strings.Split(name, "/") {
		switch part {
		case ".git", "node_modules", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache", ".venv", "venv":
			return true
		}
	}
	switch strings.SplitN(name, "/", 2)[0] {
	case ".dobox", ".cache", ".npm", ".local", ".config":
		return true
	}
	return name == "go/pkg" || strings.HasPrefix(name, "go/pkg/")
}

func workspaceFiles(root *os.Root, start string, visit func(string) error) error {
	return walkWorkspaceFiles(root, start, scanSize, visit)
}

func walkWorkspaceFiles(root *os.Root, start string, sizeLimit int64, visit func(string) error) error {
	if excluded(start) {
		return nil
	}
	if start != "." {
		name := ""
		for _, segment := range strings.Split(start, "/") {
			if name != "" {
				name += "/"
			}
			name += segment
			info, err := root.Lstat(name)
			if err != nil {
				return err
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				return nil
			}
		}
	}
	return fs.WalkDir(root.FS(), start, func(name string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && name != start {
			return nil
		}
		if err != nil {
			return err
		}
		if excluded(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if sizeLimit >= 0 && info.Size() > sizeLimit {
			return nil
		}
		return visit(name)
	})
}

func Search(root *os.Root, query, start string) (CommandResult, error) {
	if !validWorkspacePath(start) || query == "" || len(query) > 4096 {
		return CommandResult{}, userError("Enter a search string and a path inside the workspace.")
	}
	var output = prefixBuffer{limit: 400000}
	var hits int
	err := workspaceFiles(root, start, func(name string) error {
		file, err := root.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(file, scanSize+1))
		file.Close()
		if err != nil {
			return err
		}
		if len(data) > scanSize || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		for i, line := range bytes.Split(data, []byte{'\n'}) {
			if bytes.Contains(line, []byte(query)) {
				if hits == 500 {
					output.truncated = true
					return fs.SkipAll
				}
				fmt.Fprintf(&output, "%s:%d:%s\n", name, i+1, line)
				hits++
			}
		}
		return nil
	})
	return CommandResult{Output: output.String(), Truncated: output.truncated}, err
}
