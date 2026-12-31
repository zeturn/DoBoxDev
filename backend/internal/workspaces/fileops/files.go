package fileops

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"
)

const MaxFileSize = 512 * 1024

type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

type Result struct {
	Entries *[]Entry `json:"entries,omitempty"`
	Content *string  `json:"content,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func ValidPath(name string) bool {
	return len(name) <= 1024 && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}

func Run(root *os.Root, action, name string, input io.Reader) Result {
	if !ValidPath(name) || (name == "." && action != "list") {
		return Result{Error: "Enter a path inside the workspace."}
	}
	var err error
	var result Result
	switch action {
	case "list":
		result, err = list(root, name)
	case "read":
		result, err = read(root, name)
	case "write", "create":
		err = save(root, name, input, action == "create")
	default:
		return Result{Error: "Unknown file operation."}
	}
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
	return result
}

type userError string

func (e userError) Error() string { return string(e) }

func list(root *os.Root, name string) (Result, error) {
	directory, err := root.Open(name)
	if err != nil {
		return Result{}, err
	}
	defer directory.Close()
	const maxEntries = 2000
	items, err := directory.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return Result{}, err
	}
	if len(items) > maxEntries {
		return Result{}, userError("This folder has too many entries for the editor. Browse it in the terminal.")
	}
	entries := make([]Entry, 0, len(items))
	for _, entry := range items {
		if entry.IsDir() || entry.Type().IsRegular() {
			entries = append(entries, Entry{Name: entry.Name(), Dir: entry.IsDir()})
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
	file, err := root.Open(name)
	if err != nil {
		return Result{}, err
	}
	defer file.Close()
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
