package fileops

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type GitResult struct {
	Repo   bool          `json:"repo"`
	Branch string        `json:"branch"`
	Files  []ChangedFile `json:"files"`
}

type DiffResult struct {
	Diff string `json:"diff"`
}

const gitFailure = userError("Git could not read this workspace repository.")

type workspaceGit struct {
	dir, index, objects, metadata string
}

func (g workspaceGit) run(ctx context.Context, out io.Writer, args ...string) error {
	flags := []string{"--no-pager",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"-c", "core.attributesFile=" + os.DevNull, "-c", "core.quotepath=false"}
	cmd := exec.CommandContext(ctx, "git", append(flags, args...)...)
	cmd.Dir, cmd.Stdout = g.dir, out
	cmd.WaitDelay = time.Second
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") && !strings.HasPrefix(entry, "LC_ALL=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_DIR="+g.metadata)
	if args[0] != "init" {
		cmd.Env = append(cmd.Env, "GIT_WORK_TREE="+g.dir)
	}
	if g.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+g.index, "GIT_OBJECT_DIRECTORY="+g.objects)
	}
	return cmd.Run()
}

func (g workspaceGit) value(ctx context.Context, args ...string) (string, error) {
	out := prefixBuffer{limit: 8192}
	err := g.run(ctx, &out, args...)
	if out.truncated {
		return "", gitFailure
	}
	return strings.TrimSuffix(strings.TrimSuffix(out.String(), "\n"), "\r"), err
}

func gitExit(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

func workspaceRepo(ctx context.Context, root *os.Root) (workspaceGit, bool, func(), error) {
	noop := func() {}
	meta, common, err := gitDirectories(root)
	if err != nil || meta == "" {
		return workspaceGit{}, false, noop, err
	}
	original := workspaceGit{dir: root.Name(), metadata: filepath.Join(root.Name(), filepath.FromSlash(meta))}
	format, err := original.value(ctx, "rev-parse", "--show-object-format")
	if err != nil || (format != "sha1" && format != "sha256") {
		return workspaceGit{}, false, noop, gitFailure
	}
	head, err := original.value(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil && !gitExit(err, 1) {
		return workspaceGit{}, false, noop, gitFailure
	}
	branch, err := original.value(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil && !gitExit(err, 1) {
		return workspaceGit{}, false, noop, gitFailure
	}

	// Status and diff may invoke clean/process filters from repository
	// configuration. Use a private metadata directory with only trusted
	// config and HEAD, while reading the user's objects, index and worktree.
	temp, err := os.MkdirTemp("", "dobox-git-")
	if err != nil {
		return workspaceGit{}, false, noop, gitFailure
	}
	cleanup := func() { _ = os.RemoveAll(temp) }
	g := workspaceGit{dir: root.Name(), metadata: temp}
	if g.run(ctx, io.Discard, "init", "--bare", "--template=", "--object-format="+format) != nil {
		cleanup()
		return workspaceGit{}, false, noop, gitFailure
	}
	g.index = filepath.Join(original.metadata, "index")
	g.objects = filepath.Join(root.Name(), filepath.FromSlash(common), "objects")
	if info, err := openDirectory(root, path.Join(common, "info"), false); err == nil {
		defer info.Close()
		if err := os.MkdirAll(filepath.Join(temp, "info"), 0700); err != nil {
			cleanup()
			return workspaceGit{}, false, noop, gitFailure
		}
		for _, name := range []string{"exclude", "attributes"} {
			if err := copyGitInfo(info, name, filepath.Join(temp, "info", name)); err != nil {
				cleanup()
				return workspaceGit{}, false, noop, gitFailure
			}
		}
	}
	for _, key := range []string{"core.filemode", "core.ignorecase", "core.autocrlf", "core.symlinks"} {
		value, err := original.value(ctx, "config", "--local", "--no-includes", "--get", key)
		if err == nil && (value == "true" || value == "false" || key == "core.autocrlf" && value == "input") {
			if err := g.run(ctx, io.Discard, "config", "--local", key, value); err != nil {
				cleanup()
				return workspaceGit{}, false, noop, gitFailure
			}
		}
	}
	if head != "" {
		if err := os.WriteFile(filepath.Join(temp, "HEAD"), []byte(head+"\n"), 0600); err != nil {
			cleanup()
			return workspaceGit{}, false, noop, gitFailure
		}
	}
	if branch != "" {
		if !strings.HasPrefix(branch, "refs/") ||
			(head != "" && g.run(ctx, io.Discard, "update-ref", branch, head) != nil) ||
			g.run(ctx, io.Discard, "symbolic-ref", "HEAD", branch) != nil {
			cleanup()
			return workspaceGit{}, false, noop, gitFailure
		}
	}
	return g, head != "", cleanup, nil
}

// A gitfile and a worktree's commondir may point to metadata elsewhere in
// this workspace. Keep the shadow repository and external paths out of that
// resolution, just as with normal file operations.
func gitDirectories(root *os.Root) (metadata, common string, err error) {
	info, err := root.Lstat(".git")
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", gitFailure
	}
	metadata = ".git"
	if !info.IsDir() {
		pointer, err := readGitPointer(root, ".git")
		target, ok := strings.CutPrefix(pointer, "gitdir: ")
		if err != nil || !ok {
			return "", "", gitFailure
		}
		metadata, err = gitRelativePath(root.Name(), ".", target)
		if err != nil {
			return "", "", err
		}
	}
	dir, err := openDirectory(root, metadata, false)
	if err != nil {
		return "", "", gitFailure
	}
	defer dir.Close()
	common = metadata
	pointer, err := readGitPointer(dir, "commondir")
	if errors.Is(err, fs.ErrNotExist) {
		return metadata, common, nil
	}
	if err != nil {
		return "", "", gitFailure
	}
	common, err = gitRelativePath(root.Name(), metadata, pointer)
	if err != nil {
		return "", "", err
	}
	commonDir, err := openDirectory(root, common, false)
	if err != nil {
		return "", "", gitFailure
	}
	commonDir.Close()
	return metadata, common, nil
}

func readGitPointer(root *os.Root, name string) (string, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	const limit = 4096
	if !info.Mode().IsRegular() || info.Size() > limit {
		return "", gitFailure
	}
	file, err := openRegular(root, name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", gitFailure
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return "", gitFailure
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

func gitRelativePath(workspace, parent, target string) (string, error) {
	if target == "" {
		return "", gitFailure
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(workspace, filepath.FromSlash(parent), target)
	}
	relative, err := filepath.Rel(workspace, target)
	name := filepath.ToSlash(relative)
	if err != nil || name == "." || !ValidPath(name) {
		return "", gitFailure
	}
	return name, nil
}

func copyGitInfo(root *os.Root, name, destination string) error {
	file, err := openRegular(root, name)
	if err != nil {
		return nil // Only regular files in the repository contribute rules.
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return gitFailure
	}
	return os.WriteFile(destination, data, 0600)
}

func GitStatus(root *os.Root) (GitResult, error) {
	result := GitResult{Files: []ChangedFile{}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	g, _, cleanup, err := workspaceRepo(ctx, root)
	defer cleanup()
	if err != nil || g.metadata == "" {
		return result, err
	}
	result.Repo = true
	out := prefixBuffer{limit: 8 << 20}
	err = g.run(ctx, &out, "status", "--porcelain=v1", "-z", "-b", "--untracked-files=all",
		"--ignore-submodules=dirty", "--", ".", ":(exclude,glob)**/.dobox/**")
	if err != nil {
		return result, gitFailure
	}
	records := strings.Split(out.String(), "\x00")
	for i := 0; i+1 < len(records) && len(result.Files) < 1000; i++ {
		record := records[i]
		if branch, ok := strings.CutPrefix(record, "## "); ok {
			branch = strings.TrimPrefix(branch, "No commits yet on ")
			branch = strings.TrimPrefix(branch, "Initial commit on ")
			if branch == "HEAD (no branch)" {
				branch = ""
			}
			result.Branch = branch
			continue
		}
		if len(record) < 4 {
			continue
		}
		code, name := record[:2], record[3:]
		if strings.ContainsAny(code, "RC") {
			i++ // Rename/copy records store the source after the destination.
		}
		if ValidPath(name) {
			result.Files = append(result.Files, ChangedFile{Path: name, Status: gitStatusCode(code)})
		}
	}
	return result, nil
}

func gitStatusCode(code string) string {
	for _, status := range "RDA?" {
		if strings.ContainsRune(code, status) {
			return string(status)
		}
	}
	return "M"
}

func GitDiff(root *os.Root, name string) (DiffResult, error) {
	result := DiffResult{}
	if !ValidPath(name) || name == "." {
		return result, userError(pathError().Error)
	}
	dir, err := openDirectory(root, path.Dir(name), false)
	if err == nil {
		defer dir.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return result, userError("Enter a path through workspace folders.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	g, hasHead, cleanup, err := workspaceRepo(ctx, root)
	defer cleanup()
	if err != nil || g.metadata == "" {
		return result, err
	}
	out := prefixBuffer{limit: 512 << 10}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=dirty"}
	if hasHead {
		if err := g.run(ctx, &out, append(args, "HEAD", "--", ":(literal)"+name, ":(exclude,glob)**/.dobox/**")...); err != nil {
			return result, gitFailure
		}
	}
	if out.buffer.Len() == 0 && dir != nil {
		info, err := dir.Lstat(path.Base(name))
		if err == nil && info.Mode().IsRegular() {
			if hasHead {
				// An unchanged tracked file also has an empty HEAD diff.
				if g.run(ctx, io.Discard, "ls-files", "--error-unmatch", "--", ":(literal)"+name) == nil {
					return result, nil
				}
			}
			err := g.run(ctx, &out, append(args, "--no-index", "--", "/dev/null", name)...)
			if err != nil && !gitExit(err, 1) {
				return result, gitFailure
			}
		}
	}
	result.Diff = out.String()
	// Replace invalid bytes within the same byte budget before JSON encoding.
	result.Diff = strings.ToValidUTF8(result.Diff, "?")
	return result, nil
}
