package fileops

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"
)

const (
	ObjectaryFileLimit  = 50 << 20
	ObjectaryTotalLimit = 300 << 20
	ObjectaryFileCount  = 2000
)

type ObjectaryEntry struct {
	NodeID  string `json:"nodeId"`
	Key     string `json:"key"`
	Version string `json:"versionId"`
	Size    int64  `json:"size"`
	Hash    string `json:"sha256"`
}

type ObjectaryLocal struct {
	Hash string `json:"sha256,omitempty"`
	Size int64  `json:"size"`
	Kind string `json:"kind"`
}

type objectaryPending struct {
	Path  string         `json:"path"`
	Entry ObjectaryEntry `json:"entry"`
}

type ObjectaryManifest struct {
	Files       map[string]ObjectaryEntry `json:"files"`
	Directories []string                  `json:"directories,omitempty"`
	Pending     *objectaryPending         `json:"pending,omitempty"`
}

type ObjectaryState struct {
	Exists   bool                      `json:"exists"`
	Manifest ObjectaryManifest         `json:"manifest"`
	Local    map[string]ObjectaryLocal `json:"local"`
}

type ObjectaryRequest struct {
	Action      string         `json:"action"`
	ID          string         `json:"id"`
	Directory   string         `json:"directory"`
	Path        string         `json:"path,omitempty"`
	Expected    string         `json:"expected,omitempty"`
	Entry       ObjectaryEntry `json:"entry,omitempty"`
	Directories []string       `json:"directories,omitempty"`
	Discard     bool           `json:"discard_changes,omitempty"`
}

type ObjectaryResult struct {
	Error    string `json:"error,omitempty"`
	Conflict bool   `json:"conflict,omitempty"`
}

func ObjectaryName(name string) bool {
	return name != "." && len(name) <= 255 && ValidPath(name) && !strings.Contains(name, "/") &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

func ObjectaryPath(name string) bool {
	if !ValidPath(name) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if !ObjectaryName(part) {
			return false
		}
	}
	return true
}

const objectaryMetadataLimit = 16 << 20

var errObjectaryChanged = errors.New("The local copy changed during the operation.")
var errObjectaryPath = errors.New("The connected folder contains an unsafe or inaccessible path.")
var errObjectaryStream = errors.New("The sandbox could not stream the connected file.")

func Objectary(root *os.Root, input io.Reader, output io.Writer) error {
	reader := bufio.NewReader(input)
	var err error
	// Read the request in bounded fragments, leaving the following bytes for put.
	var header []byte
	for {
		fragment, readErr := reader.ReadSlice('\n')
		header = append(header, fragment...)
		if len(header) > objectaryMetadataLimit {
			return json.NewEncoder(output).Encode(ObjectaryResult{Error: "The folder operation is too large."})
		}
		if readErr != bufio.ErrBufferFull {
			err = readErr
			break
		}
	}
	var req ObjectaryRequest
	if err != nil || json.Unmarshal(header, &req) != nil || !TaskID.MatchString(req.ID) || !ObjectaryName(req.Directory) ||
		(req.Path != "" && !ObjectaryPath(req.Path)) {
		return json.NewEncoder(output).Encode(ObjectaryResult{Error: errObjectaryPath.Error()})
	}
	value, err := objectaryOperation(root, req, reader, output)
	if errors.Is(err, errObjectaryStream) {
		return err
	}
	if err != nil {
		message := "The sandbox could not access the connected folder."
		if errors.Is(err, errObjectaryPath) || errors.Is(err, errObjectaryChanged) {
			message = err.Error()
		}
		value = ObjectaryResult{Error: message, Conflict: errors.Is(err, errObjectaryChanged)}
	}
	if value == nil {
		return nil
	}
	return json.NewEncoder(output).Encode(value)
}

func objectaryManifest(root *os.Root, id string) (ObjectaryManifest, error) {
	manifest := ObjectaryManifest{Files: map[string]ObjectaryEntry{}}
	state, err := openDirectory(root, ".dobox/objectary", false)
	if errors.Is(err, fs.ErrNotExist) {
		return manifest, nil
	}
	if err != nil {
		return manifest, err
	}
	defer state.Close()
	file, err := openRegular(state, id+".json")
	if errors.Is(err, fs.ErrNotExist) {
		return manifest, nil
	}
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > objectaryMetadataLimit {
		return manifest, errObjectaryPath
	}
	data, err := io.ReadAll(io.LimitReader(file, objectaryMetadataLimit))
	if err != nil || json.Unmarshal(data, &manifest) != nil || manifest.Files == nil || len(manifest.Files) > 2*ObjectaryFileCount {
		return manifest, errObjectaryPath
	}
	for name := range manifest.Files {
		if !ObjectaryPath(name) {
			return manifest, errObjectaryPath
		}
	}
	for _, name := range manifest.Directories {
		if !ObjectaryPath(name) {
			return manifest, errObjectaryPath
		}
	}
	if manifest.Pending != nil && !ObjectaryPath(manifest.Pending.Path) {
		return manifest, errObjectaryPath
	}
	return manifest, nil
}

func storeObjectaryManifest(root *os.Root, id string, manifest ObjectaryManifest) error {
	state, err := openDirectory(root, ".dobox/objectary", true)
	if err != nil {
		return err
	}
	defer state.Close()
	data, err := json.Marshal(manifest)
	if err != nil || len(data) > objectaryMetadataLimit {
		return errObjectaryPath
	}
	temp := ".dobox-manifest-" + rand.Text()
	file, err := state.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer state.Remove(temp)
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return state.Rename(temp, id+".json")
}

func objectaryRegular(dir *os.Root, name string) (*os.File, int64, error) {
	file, err := openRegular(dir, name)
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > ObjectaryFileLimit {
		file.Close()
		return nil, 0, errObjectaryPath
	}
	return file, info.Size(), nil
}

func objectaryHash(dir *os.Root, name string) (string, int64, error) {
	file, _, err := objectaryRegular(dir, name)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, ObjectaryFileLimit+1))
	if err != nil || n > ObjectaryFileLimit {
		return "", 0, errObjectaryPath
	}
	return hex.EncodeToString(hash.Sum(nil)), n, nil
}

func objectaryPathHash(dir *os.Root, name string) (string, error) {
	parent, err := openDirectory(dir, path.Dir(name), false)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	hash, _, err := objectaryHash(parent, path.Base(name))
	return hash, err
}

// A put records its new hash before the rename. A reader can recover the
// finished baseline after interruption without changing anything on disk.
func resolveObjectaryPending(dir *os.Root, manifest *ObjectaryManifest) {
	pending := manifest.Pending
	if pending == nil {
		return
	}
	if dir != nil {
		hash, err := objectaryPathHash(dir, pending.Path)
		if err == nil && hash == pending.Entry.Hash {
			manifest.Files[pending.Path] = pending.Entry
		}
	}
	manifest.Pending = nil
}

func scanObjectary(dir *os.Root, prefix string, local map[string]ObjectaryLocal, tracked map[string]ObjectaryEntry) error {
	reader, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer reader.Close()
	for {
		batch, err := reader.ReadDir(128)
		for _, item := range batch {
			if len(local) >= 12000 {
				return errObjectaryPath
			}
			name := item.Name()
			relative := path.Join(prefix, name)
			// item.Info() finds nothing in a directory opened by descriptor with Go 1.26.0.
			stat, statErr := dir.Lstat(name)
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			if statErr != nil {
				return statErr
			}
			entry := ObjectaryLocal{Size: stat.Size(), Kind: "other"}
			switch {
			case !ObjectaryName(name) || !ObjectaryPath(relative):
			case stat.IsDir():
				entry.Kind = "dir"
				local[relative] = entry
				child, err := openChildDirectory(dir, name)
				if err != nil {
					return err
				}
				err = scanObjectary(child, relative, local, tracked)
				child.Close()
				if err != nil {
					return err
				}
			case stat.Mode().IsRegular():
				entry.Kind = "file"
				// Untracked files and files whose size differs are already local changes.
				if baseline, ok := tracked[relative]; ok && stat.Size() == baseline.Size && stat.Size() <= ObjectaryFileLimit {
					entry.Hash, entry.Size, statErr = objectaryHash(dir, name)
					if statErr != nil {
						return statErr
					}
				}
			}
			local[relative] = entry
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func objectaryOperation(root *os.Root, req ObjectaryRequest, input io.Reader, output io.Writer) (any, error) {
	manifest, err := objectaryManifest(root, req.ID)
	if err != nil {
		return nil, err
	}
	location := "objectary/" + req.Directory
	dir, err := openDirectory(root, location, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		if req.Action == "inspect" {
			parent, err := openDirectory(root, "objectary", false)
			if err == nil {
				defer parent.Close()
				if info, err := parent.Lstat(req.Directory); err == nil && !info.IsDir() {
					local := map[string]ObjectaryLocal{".": {Kind: "other", Size: info.Size()}}
					return ObjectaryState{true, manifest, local}, nil
				}
			}
		}
		if req.Action != "disconnect" || !req.Discard {
			return nil, errObjectaryPath
		}
	}
	if dir != nil {
		defer dir.Close()
	}
	resolveObjectaryPending(dir, &manifest)
	switch req.Action {
	case "inspect":
		local := map[string]ObjectaryLocal{}
		if dir != nil {
			if err := scanObjectary(dir, "", local, manifest.Files); err != nil {
				return nil, err
			}
		}
		return ObjectaryState{dir != nil, manifest, local}, nil
	case "init":
		if dir != nil {
			return nil, errObjectaryChanged
		}
		parent, err := openDirectory(root, "objectary", true)
		if err != nil {
			return nil, err
		}
		defer parent.Close()
		return ObjectaryResult{}, parent.Mkdir(req.Directory, 0755)
	case "disconnect":
		if dir != nil && !req.Discard {
			local := map[string]ObjectaryLocal{}
			if err := scanObjectary(dir, "", local, manifest.Files); err != nil {
				return nil, err
			}
			if len(ObjectaryChanges(ObjectaryState{true, manifest, local})) != 0 {
				return nil, errObjectaryChanged
			}
		}
		parent, err := openDirectory(root, "objectary", false)
		if err == nil {
			defer parent.Close()
			if err := parent.RemoveAll(req.Directory); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		state, err := openDirectory(root, ".dobox/objectary", false)
		if errors.Is(err, fs.ErrNotExist) {
			return ObjectaryResult{}, nil
		}
		if err != nil {
			return nil, err
		}
		defer state.Close()
		err = state.Remove(req.ID + ".json")
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return ObjectaryResult{}, err
	case "directories":
		if dir == nil {
			dir, err = openDirectory(root, location, true)
			if err != nil {
				return nil, err
			}
			defer dir.Close()
		}
		for _, directory := range req.Directories {
			if !ObjectaryPath(directory) {
				return nil, errObjectaryPath
			}
			child, err := openDirectory(dir, directory, true)
			if err != nil {
				return nil, err
			}
			child.Close()
		}
		// Remove obsolete directories only when they are empty.
		for i := len(manifest.Directories) - 1; i >= 0; i-- {
			name := manifest.Directories[i]
			if slices.Contains(req.Directories, name) {
				continue
			}
			parent, err := openDirectory(dir, path.Dir(name), false)
			if err == nil {
				if stat, err := parent.Lstat(path.Base(name)); err == nil && stat.IsDir() {
					_ = parent.Remove(path.Base(name))
				}
				parent.Close()
			}
		}
		manifest.Directories = req.Directories
		return ObjectaryResult{}, storeObjectaryManifest(root, req.ID, manifest)
	case "record":
		if dir == nil || req.Path == "" || req.Entry.Hash == "" {
			return nil, errObjectaryPath
		}
		manifest.Files[req.Path] = req.Entry
		return ObjectaryResult{}, storeObjectaryManifest(root, req.ID, manifest)
	}
	if req.Path == "" {
		return nil, errObjectaryPath
	}
	if dir == nil {
		if req.Action == "remove" {
			delete(manifest.Files, req.Path)
			return ObjectaryResult{}, storeObjectaryManifest(root, req.ID, manifest)
		}
		return nil, errObjectaryPath
	}
	parent, err := openDirectory(dir, path.Dir(req.Path), req.Action == "put")
	if errors.Is(err, fs.ErrNotExist) && req.Action == "remove" {
		delete(manifest.Files, req.Path)
		return ObjectaryResult{}, storeObjectaryManifest(root, req.ID, manifest)
	}
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name := path.Base(req.Path)
	switch req.Action {
	case "read":
		file, _, err := objectaryRegular(parent, name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		if _, err := output.Write([]byte{1}); err != nil {
			return nil, errObjectaryStream
		}
		if _, err := io.Copy(output, io.LimitReader(file, ObjectaryFileLimit+1)); err != nil {
			return nil, errObjectaryStream
		}
		return nil, nil
	case "remove":
		if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			if err := requireObjectaryHash(parent, name, req.Expected); err != nil {
				return nil, err
			}
			if err := parent.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		delete(manifest.Files, req.Path)
		return ObjectaryResult{}, storeObjectaryManifest(root, req.ID, manifest)
	case "put":
		return ObjectaryResult{}, putObjectary(root, parent, req, &manifest, name, input)
	default:
		return nil, errObjectaryPath
	}
}

func requireObjectaryHash(parent *os.Root, name, expected string) error {
	_, err := parent.Lstat(name)
	if expected == "" && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil && expected != "" {
		if hash, _, err := objectaryHash(parent, name); err == nil && hash == expected {
			return nil
		}
	}
	return errObjectaryChanged
}

func putObjectary(root, parent *os.Root, req ObjectaryRequest, manifest *ObjectaryManifest, name string, input io.Reader) error {
	size := req.Entry.Size
	if size < 0 || size > ObjectaryFileLimit {
		return errObjectaryPath
	}
	temp := ".dobox-objectary-" + rand.Text()
	file, err := parent.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer parent.Remove(temp)
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(input, size+1))
	if err := errors.Join(copyErr, file.Sync(), file.Close()); err != nil || n != size {
		return errObjectaryPath
	}
	if err := requireObjectaryHash(parent, name, req.Expected); err != nil {
		return err
	}
	req.Entry.Hash = hex.EncodeToString(hash.Sum(nil))
	manifest.Pending = &objectaryPending{req.Path, req.Entry}
	if err := storeObjectaryManifest(root, req.ID, *manifest); err != nil {
		return err
	}
	if err := requireObjectaryHash(parent, name, req.Expected); err != nil {
		return err
	}
	if req.Expected == "" {
		err = moveNoReplace(parent, temp, parent, name)
	} else {
		err = parent.Rename(temp, name)
	}
	if err != nil {
		return err
	}
	manifest.Pending = nil
	manifest.Files[req.Path] = req.Entry
	return storeObjectaryManifest(root, req.ID, *manifest)
}

func ObjectaryChanges(state ObjectaryState) []string {
	result := []string{}
	for name, local := range state.Local {
		if local.Kind == "dir" {
			if !slices.Contains(state.Manifest.Directories, name) {
				result = append(result, name+"/")
			}
		} else if baseline, ok := state.Manifest.Files[name]; !ok || local.Hash == "" || local.Hash != baseline.Hash {
			result = append(result, name)
		}
	}
	slices.Sort(result)
	return result
}
