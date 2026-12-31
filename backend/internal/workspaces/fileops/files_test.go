package fileops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceTextPersistsAcrossOpen(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	const name = "src/main.py"
	if result := Run(root, "create", name, strings.NewReader("print('created')\n")); result.Error != "" {
		t.Fatal(result.Error)
	}
	if result := Run(root, "create", name, strings.NewReader("duplicate")); result.Error == "" {
		t.Fatal("create overwrote an existing file")
	}
	const saved = "print('saved')\n"
	if result := Run(root, "write", name, strings.NewReader(saved)); result.Error != "" {
		t.Fatal(result.Error)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	root, err = os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	result := Run(root, "read", name, nil)
	if result.Content == nil || *result.Content != saved {
		t.Fatalf("saved text was not restored: %+v", result)
	}
	listing := Run(root, "list", "src", nil)
	if listing.Entries == nil || len(*listing.Entries) != 1 || (*listing.Entries)[0].Name != "main.py" {
		t.Fatalf("unexpected workspace entries: %+v", listing)
	}
}

func TestEditorStaysInsideWorkspace(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "workspace")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "elsewhere.txt"), []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if result := Run(root, "read", "../elsewhere.txt", nil); result.Error == "" {
		t.Fatal("read accepted a path outside the workspace")
	}
	if err := os.Symlink(parent, filepath.Join(dir, "external")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if result := Run(root, "write", "external/elsewhere.txt", strings.NewReader("changed")); result.Error == "" {
		t.Fatal("write accepted an external directory")
	}
}
