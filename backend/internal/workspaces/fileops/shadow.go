package fileops

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var TaskID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var treeID = regexp.MustCompile(`^[a-f0-9]{40}$`)

const shadow = ".dobox/docode.git"

type ChangedFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type ChangesResult struct {
	Tree      string        `json:"tree"`
	Files     []ChangedFile `json:"files"`
	Diff      string        `json:"diff"`
	Truncated bool          `json:"truncated"`
}

type shadowGit struct {
	workspace, gitDir, objects, alternates string
}

func (g shadowGit) git(input io.Reader, output io.Writer, args ...string) error {
	config := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false", "-c", "core.attributesFile=/dev/null", "-c", "core.quotepath=false", "-c", "gc.auto=0"}
	cmd := exec.Command("git", append(config, args...)...)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1")
	if args[0] != "init" {
		cmd.Env = append(cmd.Env, "GIT_DIR="+g.gitDir, "GIT_WORK_TREE="+g.workspace,
			"GIT_INDEX_FILE="+filepath.Join(g.gitDir, "index"))
	}
	if g.objects != "" {
		cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+g.objects)
	}
	if g.alternates != "" {
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+g.alternates)
	}
	cmd.Dir, cmd.Stdin, cmd.Stdout = g.workspace, input, output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("The workspace snapshot could not run git %s: %w", args[0], err)
	}
	return nil
}

func (g shadowGit) tree(root *os.Root) (string, error) {
	var paths, result bytes.Buffer
	count := 0
	err := workspaceFiles(root, ".", func(name string) error {
		count++
		if count > 20000 {
			return userError("The workspace snapshot supports up to 20,000 files.")
		}
		paths.WriteString(name)
		paths.WriteByte(0)
		return nil
	})
	if err != nil {
		return "", err
	}
	if err := g.git(&paths, io.Discard, "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
		return "", err
	}
	if err := g.git(nil, &result, "write-tree"); err != nil {
		return "", err
	}
	return strings.TrimSpace(result.String()), nil
}

func shadowDirectory(root *os.Root, create bool) error {
	for _, dir := range []string{".dobox", shadow, shadow + "/objects", shadow + "/refs", shadow + "/refs/docode"} {
		if create {
			if err := root.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() {
			return userError("The shadow repository directory is unavailable.")
		}
	}
	if create {
		// Keeps this directory out of the user's own Git status and commits.
		ignore, err := root.OpenFile(".dobox/.gitignore", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = ignore.WriteString("*\n")
		return errors.Join(err, ignore.Close())
	}
	return nil
}

func setupShadow(root *os.Root, create bool) (shadowGit, func(), error) {
	if err := shadowDirectory(root, create); err != nil {
		return shadowGit{}, nil, err
	}
	dir, err := os.MkdirTemp("", "dobox-shadow-")
	if err != nil {
		return shadowGit{}, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	g := shadowGit{workspace: root.Name(), gitDir: filepath.Join(dir, "repo")}
	err = g.git(nil, io.Discard, "init", "--bare", "--template=", "--object-format=sha1", g.gitDir)
	if err == nil && create {
		err = initializeShadow(root, g.gitDir)
	}
	if err != nil {
		cleanup()
		return shadowGit{}, nil, err
	}
	objects := filepath.Join(root.Name(), filepath.FromSlash(shadow), "objects")
	if create {
		g.objects = objects
	} else {
		g.alternates = objects
	}
	return g, cleanup, nil
}

func initializeShadow(root *os.Root, gitDir string) error {
	for _, name := range []string{"HEAD", "config"} {
		data, err := os.ReadFile(filepath.Join(gitDir, name))
		if err != nil {
			return err
		}
		file, err := root.OpenFile(shadow+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := file.Write(data)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return err
		}
	}
	return nil
}

func Snapshot(root *os.Root, id string) error {
	if !TaskID.MatchString(id) {
		return userError("Invalid task ID.")
	}
	g, cleanup, err := setupShadow(root, true)
	if err != nil {
		return err
	}
	defer cleanup()
	tree, err := g.tree(root)
	if err != nil {
		return err
	}
	refDir := shadow + "/refs/docode"
	temp := refDir + "/." + rand.Text()
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, writeErr := io.WriteString(file, tree+"\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := root.Rename(temp, refDir+"/"+id); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), refDir)
	if err != nil {
		return err
	}
	var refs []fs.FileInfo
	for _, entry := range entries {
		if entry.Type().IsRegular() && TaskID.MatchString(entry.Name()) {
			if info, err := entry.Info(); err == nil {
				refs = append(refs, info)
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Name() == id || refs[j].Name() == id {
			return refs[i].Name() == id && refs[j].Name() != id
		}
		return refs[i].ModTime().After(refs[j].ModTime())
	})
	for _, ref := range refs[min(len(refs), 10):] {
		if err := root.Remove(refDir + "/" + ref.Name()); err != nil {
			return err
		}
	}
	return nil
}

func Changes(root *os.Root, id string) (ChangesResult, error) {
	result := ChangesResult{Files: []ChangedFile{}}
	if !TaskID.MatchString(id) {
		return result, userError("Invalid task ID.")
	}
	g, cleanup, err := setupShadow(root, false)
	if err != nil {
		return result, err
	}
	defer cleanup()
	ref := shadow + "/refs/docode/" + id
	info, err := root.Lstat(ref)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 41 {
		return result, userError("The workspace snapshot is unavailable.")
	}
	base, err := root.ReadFile(ref)
	if err != nil {
		return result, userError("The workspace snapshot is unavailable.")
	}
	oldTree := strings.TrimSpace(string(base))
	if !treeID.MatchString(oldTree) {
		return result, userError("The workspace snapshot is invalid.")
	}
	tree, err := g.tree(root)
	if err != nil {
		return result, err
	}
	result.Tree = tree
	if tree == oldTree {
		return result, nil
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color"}
	var names bytes.Buffer
	if err := g.git(nil, &names, append(args, "--name-status", "-z", oldTree, tree, "--")...); err != nil {
		return result, err
	}
	fields := bytes.Split(names.Bytes(), []byte{0})
	for i := 0; i+1 < len(fields); i += 2 {
		result.Files = append(result.Files, ChangedFile{Status: string(fields[i]), Path: string(fields[i+1])})
	}
	diff := prefixBuffer{limit: 400000}
	err = g.git(nil, &diff, append(args, "--src-prefix=a/", "--dst-prefix=b/", oldTree, tree, "--")...)
	result.Diff, result.Truncated = diff.String(), diff.truncated
	return result, err
}
