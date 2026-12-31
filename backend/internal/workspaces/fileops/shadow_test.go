package fileops

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestWorkspaceSnapshotAndSearch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	put := func(name, content string) {
		t.Helper()
		if err := root.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"nested", "node_modules", "go/pkg"} {
		if err := root.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{root.Name(), root.Name() + "/nested"} {
		if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, out)
		}
		if out, err := exec.Command("git", "-C", dir, "config", "filter.test.clean", "false").CombinedOutput(); err != nil {
			t.Fatalf("git config: %v: %s", err, out)
		}
	}
	put(".gitattributes", "*.txt filter=test\n")
	put("nested/a.txt", "needle before\n")
	put("removed", "previous user change\n")
	put("node_modules/skip", "needle\n")
	put("go/pkg/skip", "needle\n")
	put("binary", "needle\x00")
	put("large", strings.Repeat("needle", scanSize))
	id := strings.Repeat("a", 32)
	if err := Snapshot(root, id); err != nil {
		t.Fatal(err)
	}
	if config, _ := root.ReadFile(shadow + "/config"); strings.Contains(string(config), "filter") || len(config) == 0 {
		t.Fatalf("unexpected config: %s", config)
	}
	before, err := Changes(root, id)
	if err != nil || len(before.Files) != 0 {
		t.Fatalf("initial changes: %+v, %v", before, err)
	}
	put("nested/a.txt", "needle after\n")
	put("added", "new file\n")
	if err := root.Remove("removed"); err != nil {
		t.Fatal(err)
	}
	after, err := Changes(root, id)
	if err != nil || fmt.Sprint(after.Files) != "[{added A} {nested/a.txt M} {removed D}]" || !strings.Contains(after.Diff, "+needle after") {
		t.Fatalf("changes: %+v, %v", after, err)
	}
	if _, err := root.Stat(".git/index"); !os.IsNotExist(err) {
		t.Fatalf("user index: %v", err)
	}
	hits, err := Search(root, "needle", ".")
	if err != nil || hits.Output != "nested/a.txt:1:needle after\n" {
		t.Fatalf("search: %+v, %v", hits, err)
	}
	files := Run(root, "list", ".", nil)
	for _, entry := range *files.Entries {
		if entry.Name == ".dobox" {
			t.Fatal("listed .dobox")
		}
	}
	if ValidPath(".dobox/test") || Run(root, "read", ".dobox", nil).Error == "" {
		t.Fatal("allowed private path")
	}
	if err := Snapshot(root, "../bad"); err == nil {
		t.Fatal("allowed invalid task ID")
	}
	for i := range 10 {
		if err := Snapshot(root, fmt.Sprintf("%032x", i)); err != nil {
			t.Fatal(err)
		}
	}
	refs, err := os.ReadDir(root.Name() + "/" + shadow + "/refs/docode")
	if err != nil || len(refs) != 10 {
		t.Fatalf("snapshot retention: %d, %v", len(refs), err)
	}
}

func TestSnapshotPlainDirectoryAndSearchLimit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	id := strings.Repeat("b", 32)
	if err := Snapshot(root, id); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("file.txt", []byte(strings.Repeat("hit "+strings.Repeat("x", 802)+"\n", 501)), 0600); err != nil {
		t.Fatal(err)
	}
	changes, err := Changes(root, id)
	if err != nil || !changes.Truncated || len(changes.Diff) != 400000 || len(changes.Files) != 1 || changes.Files[0].Status != "A" {
		t.Fatalf("diff limit: %d bytes, %+v, %v, %v", len(changes.Diff), changes.Files, changes.Truncated, err)
	}
	hits, err := Search(root, "hit", "file.txt")
	if err != nil || !hits.Truncated || strings.Contains(hits.Output, "file.txt:501:") {
		t.Fatalf("search limit: %d bytes, %v, %v", len(hits.Output), hits.Truncated, err)
	}
	if _, err := root.Stat(".git"); !os.IsNotExist(err) {
		t.Fatalf("user git directory exists: %v", err)
	}
}
