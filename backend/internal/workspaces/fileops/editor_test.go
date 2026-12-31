package fileops

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func editorRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func requireFileSuccess(t *testing.T, result Result) {
	t.Helper()
	if result.Error != "" {
		t.Fatal(result.Error)
	}
}

func requireFileError(t *testing.T, result Result) {
	t.Helper()
	if result.Error == "" {
		t.Fatal("expected a workspace path error")
	}
}

func TestEditorFoldersAndMove(t *testing.T) {
	root := editorRoot(t)
	const directory = "src/中文 文件"
	requireFileSuccess(t, Run(root, "folder", directory, nil))
	requireFileError(t, Run(root, "folder", directory, nil))
	requireFileError(t, Run(root, "folder", ".dobox/nested", nil))
	requireFileSuccess(t, Run(root, "create", directory+"/empty.txt", strings.NewReader("")))
	listed := Run(root, "list", directory, nil)
	requireFileSuccess(t, listed)
	if len(*listed.Entries) != 1 || (*listed.Entries)[0].Size == nil || *(*listed.Entries)[0].Size != 0 {
		t.Fatalf("zero-byte file metadata: %+v", *listed.Entries)
	}
	item := (*listed.Entries)[0]
	if _, err := time.Parse(time.RFC3339, item.Modified); err != nil || !strings.HasSuffix(item.Modified, "Z") {
		t.Fatalf("modified = %q", item.Modified)
	}
	listed = Run(root, "list", "src", nil)
	requireFileSuccess(t, listed)
	if item := (*listed.Entries)[0]; !item.Dir || item.Size != nil {
		t.Fatalf("folder metadata: %+v", item)
	}
	requireFileError(t, Move(root, "src", directory+"/child"))
	requireFileError(t, Move(root, ".", "renamed"))
	requireFileError(t, Move(root, "src", ".dobox"))
	requireFileError(t, Move(root, "src", directory))
	requireFileSuccess(t, Move(root, directory, "new parent/中文"))
	requireFileSuccess(t, Run(root, "delete", "new parent", nil))
	requireFileError(t, Run(root, "delete", "new parent", nil))
	requireFileError(t, Run(root, "delete", ".", nil))
	requireFileError(t, Run(root, "delete", ".dobox", nil))
}

func TestConcurrentMoveDoesNotOverwrite(t *testing.T) {
	root := editorRoot(t)
	for _, file := range []string{"one", "two"} {
		requireFileSuccess(t, Run(root, "create", file, strings.NewReader(file)))
	}
	results := make(chan Result, 2)
	var group sync.WaitGroup
	for _, file := range []string{"one", "two"} {
		group.Go(func() { results <- Move(root, file, "target") })
	}
	group.Wait()
	close(results)
	success := 0
	for result := range results {
		if result.Error == "" {
			success++
		}
	}
	data, err := root.ReadFile("target")
	if err != nil || success != 1 || string(data) != "one" && string(data) != "two" {
		t.Fatalf("success = %d, target = %q, err = %v", success, data, err)
	}
}

func TestUploadBinaryAndLength(t *testing.T) {
	root := editorRoot(t)
	const name = "nested/中文 文本.bin"
	binary := []byte{0xff, 0, 0x80}
	for _, length := range []int64{2, 4} {
		requireFileError(t, Upload(root, name, false, length, bytes.NewReader(binary)))
		if _, err := root.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("length mismatch published a file: %v", err)
		}
	}
	requireFileSuccess(t, Upload(root, name, false, 3, bytes.NewReader(binary)))
	requireFileError(t, Upload(root, name, false, 0, strings.NewReader("")))
	requireFileError(t, Upload(root, name, true, 2, bytes.NewReader(binary)))
	if data, err := root.ReadFile(name); err != nil || !bytes.Equal(data, binary) {
		t.Fatalf("uploaded %v, err = %v", data, err)
	}
	requireFileSuccess(t, Upload(root, name, true, 0, strings.NewReader("")))
	requireFileError(t, Upload(root, ".dobox/a", true, 0, strings.NewReader("")))
}

func readDownload(t *testing.T, root *os.Root, name string) (DownloadHeader, []byte) {
	t.Helper()
	var out bytes.Buffer
	if err := Download(context.Background(), root, name, &out); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&out)
	line, err := reader.ReadBytes('\n')
	var header DownloadHeader
	if err != nil || json.Unmarshal(line, &header) != nil {
		t.Fatalf("download response header = %q, err = %v", line, err)
	}
	content, err := io.ReadAll(reader)
	if err != nil || int64(len(content)) != header.Size {
		t.Fatalf("payload size = %d, header = %+v, err = %v", len(content), header, err)
	}
	return header, content
}

func TestDownloadZIPLimitsAndHiddenFiles(t *testing.T) {
	root := editorRoot(t)
	const name = "中文 图片.svg"
	requireFileSuccess(t, Upload(root, name, false, 3, strings.NewReader("svg")))
	if err := root.Mkdir(".dobox", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(".dobox/secret", []byte("hidden"), 0600); err != nil {
		t.Fatal(err)
	}
	header, data := readDownload(t, root, name)
	if header.Name != name || header.Dir || string(data) != "svg" {
		t.Fatalf("header = %+v, payload = %q", header, data)
	}
	header, data = readDownload(t, root, ".")
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || !header.Dir || len(archive.File) != 1 || archive.File[0].Name != name {
		t.Fatalf("header = %+v, zip err = %v", header, err)
	}
	header, _ = readDownload(t, root, ".dobox/secret")
	if header.Error == "" {
		t.Fatal("download accessed hidden metadata")
	}
	large, err := root.Create("large")
	if err != nil {
		t.Fatal(err)
	}
	err = large.Truncate(MaxDownloadSize + 1)
	large.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"large", "."} {
		header, _ := readDownload(t, root, target)
		if header.Error != string(errDownloadSize) {
			t.Fatalf("oversize header for %q: %+v", target, header)
		}
	}
}

func TestEditorSymlinks(t *testing.T) {
	root := editorRoot(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "file"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(outside, "escape"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := root.Mkdir(".dobox", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(".dobox", "alias"); err != nil {
		t.Fatal(err)
	}
	requireFileError(t, Run(root, "list", "alias", nil))
	requireFileError(t, Run(root, "folder", "alias/subfolder", nil))
	requireFileError(t, Run(root, "delete", "escape/file", nil))
	requireFileError(t, Move(root, "escape/file", "inside"))
	requireFileError(t, Upload(root, "escape/file", true, 0, strings.NewReader("")))
	header, _ := readDownload(t, root, "escape/file")
	if header.Error == "" {
		t.Fatal("download followed an external symlink")
	}
	header, data := readDownload(t, root, ".")
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || !header.Dir || len(archive.File) != 0 {
		t.Fatalf("ZIP included hidden or linked files: %+v, %v", header, err)
	}
	requireFileSuccess(t, Run(root, "delete", "escape", nil))
	if _, err := os.Stat(filepath.Join(outside, "file")); err != nil {
		t.Fatalf("delete followed an external symlink: %v", err)
	}
}

func TestEditorSearchAndNames(t *testing.T) {
	root := editorRoot(t)
	const line = "Needle "
	requireFileSuccess(t, Run(root, "create", "a-中文/here.txt", strings.NewReader(line+strings.Repeat("中", 400))))
	requireFileSuccess(t, Run(root, "create", "z/中文 file.txt", strings.NewReader(strings.Repeat(line+"\n", 500))))
	requireFileSuccess(t, Run(root, "create", "node_modules/中文.txt", strings.NewReader("needle")))
	result, err := FindText(root, "nEEDLE", ".")
	if err != nil || len(result.Matches) != 500 || !result.Truncated {
		t.Fatalf("search count = %d, truncated = %v, err = %v", len(result.Matches), result.Truncated, err)
	}
	first := result.Matches[0]
	if first.Path != "a-中文/here.txt" || first.Line != 1 || !utf8.ValidString(first.Text) || utf8.RuneCountInString(first.Text) != 300 {
		t.Fatalf("first match = %+v", first)
	}
	old, err := Search(root, "needle", ".")
	if err != nil || old.Output != "" || old.Truncated {
		t.Fatalf("AI search changed: %+v, err = %v", old, err)
	}
	names, err := FindNames(root, "中f")
	if err != nil || len(names.Paths) != 1 || names.Paths[0] != "z/中文 file.txt" {
		t.Fatalf("names = %+v, err = %v", names, err)
	}
	names, err = FindNames(root, "中文")
	if err != nil || strings.Join(names.Paths, "|") != "z/中文 file.txt|a-中文/here.txt" {
		t.Fatalf("names = %+v, err = %v", names, err)
	}
	if _, err := FindText(root, "needle", ".dobox"); err == nil {
		t.Fatal("search accepted hidden path")
	}
}

func runEditorGit(t *testing.T, root *os.Root, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root.Name()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func TestEditorGitStatusAndDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	root := editorRoot(t)
	status, err := GitStatus(root)
	if err != nil || status.Repo || status.Files == nil {
		t.Fatalf("non-repo status = %+v, err = %v", status, err)
	}
	runEditorGit(t, root, "init", "--template=", "--initial-branch=main")
	status, err = GitStatus(root)
	if err != nil || !status.Repo || status.Branch != "main" || len(status.Files) != 0 {
		t.Fatalf("empty repo status = %+v, err = %v", status, err)
	}
	const name = "中文 空格.txt"
	requireFileSuccess(t, Run(root, "create", name, strings.NewReader("hello\n")))
	requireFileSuccess(t, Run(root, "create", "other.txt", strings.NewReader("other\n")))
	requireFileSuccess(t, Run(root, "create", "third.txt", strings.NewReader("third\n")))
	for _, staged := range []bool{false, true} {
		if staged {
			runEditorGit(t, root, "add", "--", name)
		}
		diff, err := GitDiff(root, name)
		if err != nil || !strings.Contains(diff.Diff, "+hello") {
			t.Fatalf("unborn diff staged=%v: %+v, err = %v", staged, diff, err)
		}
	}
	runEditorGit(t, root, "add", "--", "other.txt", "third.txt")
	runEditorGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "First")
	requireFileSuccess(t, Run(root, "write", name, strings.NewReader("updated\n")))
	runEditorGit(t, root, "mv", "--", "other.txt", "中文 rename.txt")
	requireFileSuccess(t, Run(root, "delete", "third.txt", nil))
	status, err = GitStatus(root)
	if err != nil || len(status.Files) != 3 {
		t.Fatalf("status = %+v, err = %v", status, err)
	}
	want := map[string]string{name: "M", "中文 rename.txt": "R", "third.txt": "D"}
	for _, changed := range status.Files {
		if want[changed.Path] != changed.Status {
			t.Fatalf("unexpected status: %+v", changed)
		}
	}
	diff, err := GitDiff(root, name)
	if err != nil || !strings.Contains(diff.Diff, "-hello\n+updated") {
		t.Fatalf("tracked diff = %+v, err = %v", diff, err)
	}
	if _, err := GitDiff(root, ".dobox/docode.git/HEAD"); err == nil {
		t.Fatal("diff accepted the shadow repository")
	}
}

func TestEditorGitIgnoresRepositoryCommands(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	root := editorRoot(t)
	runEditorGit(t, root, "init", "--template=")
	requireFileSuccess(t, Run(root, "create", "file.txt", strings.NewReader("old\n")))
	runEditorGit(t, root, "add", "--", "file.txt")
	runEditorGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "First")
	requireFileSuccess(t, Run(root, "create", ".gitattributes", strings.NewReader("*.txt filter=marker diff=marker\n")))
	requireFileSuccess(t, Run(root, "write", "file.txt", strings.NewReader("updated contents\n")))
	const mark = "echo executed > git-command-ran"
	runEditorGit(t, root, "config", "filter.marker.clean", mark)
	runEditorGit(t, root, "config", "filter.marker.required", "true")
	runEditorGit(t, root, "config", "diff.marker.command", mark)
	runEditorGit(t, root, "config", "diff.marker.textconv", mark)
	runEditorGit(t, root, "config", "core.fsmonitor", "git-command-ran")
	if err := root.MkdirAll(".git/info", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(".git/info/exclude", []byte("ignored.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	requireFileSuccess(t, Run(root, "create", "ignored.txt", strings.NewReader("ignored")))
	status, err := GitStatus(root)
	if err != nil || len(status.Files) != 2 {
		t.Fatalf("status = %+v, err = %v", status, err)
	}
	diff, err := GitDiff(root, "file.txt")
	if err != nil || !strings.Contains(diff.Diff, "+updated contents") {
		t.Fatalf("diff = %+v, err = %v", diff, err)
	}
	if _, err := root.Stat("git-command-ran"); !os.IsNotExist(err) {
		t.Fatalf("a repository command ran: %v", err)
	}
}
