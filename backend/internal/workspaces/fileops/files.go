package fileops

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxFileSize = 512 * 1024

type Entry struct {
	Name     string `json:"name"`
	Dir      bool   `json:"dir"`
	Size     *int64 `json:"size,omitempty"`
	Modified string `json:"modified"`
}

type Result struct {
	Entries *[]Entry `json:"entries,omitempty"`
	Content *string  `json:"content,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func ValidPath(name string) bool {
	if !validWorkspacePath(name) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if reservedDirectory(part) {
			return false
		}
	}
	return true
}

func reservedDirectory(name string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(strings.TrimRight(name, ". "), ".dobox")
	}
	return name == ".dobox"
}

// Keep the established path validation for the AI's existing Search operation.
func validWorkspacePath(name string) bool {
	return len(name) <= 1024 && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00") &&
		strings.SplitN(name, "/", 2)[0] != ".dobox"
}

func Run(root *os.Root, action, name string, input io.Reader) Result {
	if !ValidPath(name) || (name == "." && action != "list") {
		return pathError()
	}
	if action == "list" {
		dir, err := openDirectory(root, name, false)
		if err != nil {
			return resultError(err)
		}
		defer dir.Close()
		result, err := list(dir)
		if err != nil {
			return resultError(err)
		}
		return result
	}
	switch action {
	case "read", "write", "create", "upsert", "folder", "delete":
	default:
		return Result{Error: "Unknown file operation."}
	}
	parent, err := openDirectory(root, path.Dir(name), action == "create" || action == "upsert" || action == "folder")
	if err != nil {
		return resultError(err)
	}
	defer parent.Close()
	root, name = parent, path.Base(name)
	switch action {
	case "folder":
		err = root.Mkdir(name, 0755)
	case "delete":
		if _, err = root.Lstat(name); err == nil {
			err = root.RemoveAll(name)
		}
	case "read":
		result, err := read(root, name)
		if err != nil {
			return resultError(err)
		}
		return result
	case "upsert":
		data, readErr := io.ReadAll(io.LimitReader(input, MaxFileSize+1))
		err = readErr
		if err == nil {
			err = save(root, name, strings.NewReader(string(data)), false)
			if errors.Is(err, fs.ErrNotExist) {
				err = save(root, name, strings.NewReader(string(data)), true)
			}
		}
	case "write", "create":
		err = save(root, name, input, action == "create")
	}
	return resultError(err)
}

func pathError() Result {
	return Result{Error: "Enter a path inside the workspace."}
}

func resultError(err error) Result {
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Result{Error: "That file or folder no longer exists."}
		}
		if errors.Is(err, fs.ErrExist) {
			return Result{Error: "A file with that name already exists."}
		}
		var message userError
		if errors.As(err, &message) {
			return Result{Error: string(message)}
		}
		return Result{Error: "The workspace could not access that path."}
	}
	return Result{}
}

type userError string

func (e userError) Error() string { return string(e) }

func list(root *os.Root) (Result, error) {
	directory, err := root.Open(".")
	if err != nil {
		return Result{}, err
	}
	defer directory.Close()
	const maxEntries = 2000
	items, err := directory.ReadDir(maxEntries + 2)
	if err != nil && !errors.Is(err, io.EOF) {
		return Result{}, err
	}
	entries := make([]Entry, 0, len(items))
	count := 0
	for _, entry := range items {
		if reservedDirectory(entry.Name()) {
			continue
		}
		count++
		if count > maxEntries {
			return Result{}, userError("This folder has too many entries for the editor. Browse it in the terminal.")
		}
		if entry.IsDir() || entry.Type().IsRegular() {
			// Not entry.Info(): it looks the path up again, and that path can be a closed descriptor.
			info, err := root.Lstat(entry.Name())
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return Result{}, err
			}
			item := Entry{Name: entry.Name(), Dir: info.IsDir(), Modified: info.ModTime().UTC().Format(time.RFC3339)}
			if info.Mode().IsRegular() {
				size := info.Size()
				item.Size = &size
			} else if !info.IsDir() {
				continue
			}
			entries = append(entries, item)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	return Result{Entries: &entries}, nil
}

func read(root *os.Root, name string) (Result, error) {
	stat, err := root.Lstat(name)
	if err != nil {
		return Result{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > MaxFileSize {
		return Result{}, userError("The editor opens regular text files up to 512 KB. Use the terminal for this file.")
	}
	file, err := openRegular(root, name)
	if err != nil {
		return Result{}, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return Result{}, userError("Choose a regular file.")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
	if err != nil {
		return Result{}, err
	}
	if len(data) > MaxFileSize || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return Result{}, userError("The editor opens UTF-8 text files up to 512 KB. Use the terminal for this file.")
	}
	content := string(data)
	return Result{Content: &content}, nil
}

func save(root *os.Root, name string, input io.Reader, create bool) error {
	data, err := io.ReadAll(io.LimitReader(input, MaxFileSize+1))
	if err != nil {
		return err
	}
	if len(data) > MaxFileSize || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return userError("Save a UTF-8 text file up to 512 KB.")
	}
	parent := path.Dir(name)
	mode := fs.FileMode(0644)
	if create {
		if err := root.MkdirAll(parent, 0755); err != nil {
			return err
		}
	} else {
		stat, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !stat.Mode().IsRegular() {
			return userError("The editor saves regular text files.")
		}
		mode = stat.Mode().Perm()
	}
	temporary := path.Join(parent, ".dobox-save-"+rand.Text())
	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if create {
		return root.Link(temporary, name)
	}
	return root.Rename(temporary, name)
}
