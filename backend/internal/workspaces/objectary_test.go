package workspaces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"docode/internal/workspaces/fileops"

	core "k8s.io/api/core/v1"
)

type objectaryTestRuntime struct {
	*testSandbox
	root    *os.Root
	folders []folder
}

func (r *objectaryTestRuntime) folderMetadata(ctx context.Context, owner, id string) ([]folder, error) {
	return append([]folder{}, r.folders...), r.owned(ctx, owner, id)
}
func (r *objectaryTestRuntime) setFolderMetadata(ctx context.Context, owner, id string, folders []folder) error {
	if err := r.owned(ctx, owner, id); err != nil {
		return err
	}
	r.folders = append([]folder{}, folders...)
	return nil
}
func (r *objectaryTestRuntime) folderExec(_ context.Context, _ *core.Pod, request fileops.ObjectaryRequest, input io.Reader, output io.Writer) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	header := bytes.NewReader(append(data, '\n'))
	if input == nil {
		input = strings.NewReader("")
	}
	return fileops.Objectary(r.root, io.MultiReader(header, input), output)
}

func TestObjectarySyncAndWriteBack(t *testing.T) {
	d, sandbox, _ := testDoCode(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	runtime := &objectaryTestRuntime{testSandbox: sandbox, root: root}
	var scopes []string
	d.auth.client = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if r.ParseForm() != nil || !ok || id != "client" || secret != "secret" ||
			r.Form.Get("subject_token") != userAccess || r.Form.Get("resource") != "Objectary" ||
			r.Form.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:access_token" {
			t.Error("incorrect Objectary token exchange")
		}
		scope := r.Form.Get("scope")
		scopes = append(scopes, scope)
		writeJSON(w, 200, map[string]any{"access_token": scope, "expires_in": 600})
	})
	client, err := newObjectaryClient(ObjectaryConfig{"http://objectary.test", "Objectary"}, d.auth)
	if err != nil {
		t.Fatal(err)
	}
	files := []objectaryNode{
		{ID: "edit", Type: "file", Name: "edit.txt", Key: "k-edit", Version: "11", Size: 3},
		{ID: "update", Type: "file", Name: "Update.txt", Key: "k-update", Version: "21", Size: 3},
		{ID: "case", Type: "file", Name: "update.txt", Key: "k-case", Version: "31", Size: 3},
		{ID: "remove", Type: "file", Name: "remove.txt", Key: "k-remove", Version: "41", Size: 3},
	}
	content := map[string]string{"edit": "old", "update": "old", "case": "one", "remove": "old", "add": "new"}
	downloads := map[string]int{}
	rootItems := []objectaryNode{{ID: "selected", Type: "dir", Name: "Reports"}}
	var replaced, moved bool
	var forceConflict = true
	client.http = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		wants := objectaryRead
		if r.Method != "GET" {
			wants = objectaryWrite
		}
		if r.Header.Get("Authorization") != "Bearer "+wants {
			t.Error("used the wrong Objectary authorization")
		}
		endpoint := strings.TrimPrefix(r.URL.Path, "/api/v1")
		switch {
		case strings.HasSuffix(endpoint, "/children"):
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if r.URL.Query().Get("pageSize") != "200" || page < 1 {
				t.Error("unexpected pagination")
			}
			nodes := rootItems
			if endpoint == "/nodes/selected/children" {
				nodes = files
			}
			writeJSON(w, 200, objectaryPage{nodes, len(nodes), page, 200})
		case strings.HasSuffix(endpoint, "/download"):
			node := strings.Split(endpoint, "/")[2]
			downloads[node]++
			_, _ = io.WriteString(w, content[node])
		case endpoint == "/files/k-edit/replace":
			if r.Header.Get("If-Match") != `"11"` {
				t.Error("replacement omitted the manifest version")
			}
			checkObjectaryUpload(t, r, "edit.txt", "mine")
			replaced = true
			if forceConflict {
				w.WriteHeader(412)
			} else {
				writeJSON(w, 200, map[string]int{"versionId": 13})
			}
		case endpoint == "/files/upload":
			checkObjectaryUpload(t, r, "new.txt", "extra")
			rootItems = append(rootItems, objectaryNode{ID: "uploaded", Type: "file", Name: "new.txt", Key: "new-key", Version: "51", Size: 5})
			writeJSON(w, 201, map[string]string{"key": "new-key"})
		case endpoint == "/nodes/uploaded/move":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["targetParentId"] != "selected" || body["conflict"] != "fail" {
				t.Error("unexpected move")
			}
			moved = true
			files = append(files, rootItems[len(rootItems)-1])
			files[len(files)-1].ID = "relocated"
			rootItems = rootItems[:len(rootItems)-1]
			writeJSON(w, 200, map[string]any{"moved": true, "item": map[string]string{"oldNodeId": "uploaded", "nodeId": "relocated"}})
		default:
			t.Error("unexpected Objectary operation")
			w.WriteHeader(404)
		}
	})
	o := objectaryService(client, runtime)
	ctx := context.Background()
	source := sessionSource{d.auth, "session"}
	owner := sandbox.owner
	if _, err := o.connect(ctx, source, "another-owner", testWorkspace, "selected", ""); !errors.Is(err, errNotFound) || len(scopes) != 0 {
		t.Fatal("another account accessed the workspace", err)
	}
	got, err := o.connect(ctx, source, owner, testWorkspace, "selected", "")
	if err != nil || got.LastSync == nil || len(got.LocalChanges) != 0 || len(runtime.folders) != 1 {
		t.Fatal(got, err)
	}
	for _, node := range files {
		if downloads[node.ID] != 1 {
			t.Fatal("initial download missing")
		}
	}
	base := got.localPath()
	write := func(name, data string) {
		t.Helper()
		if err := root.WriteFile(base+"/"+name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name, want string) {
		t.Helper()
		actual, err := root.ReadFile(base + "/" + name)
		if err != nil || string(actual) != want {
			t.Fatalf("%s: %q, %v", name, actual, err)
		}
	}
	write("edit.txt", "mine")
	files[0].Version, files[1].Version = "12", "22"
	content["update"] = "two"
	files = append(files[:3], objectaryNode{ID: "add", Type: "file", Name: "add.txt", Key: "k-add", Version: "61", Size: 3})
	got, err = o.refresh(ctx, source, owner, testWorkspace, got.ID)
	if err != nil || strings.Join(got.LocalChanges, ",") != "edit.txt" || downloads["edit"] != 1 ||
		downloads["update"] != 2 || downloads["case"] != 1 || downloads["add"] != 1 {
		t.Fatal(got, err, downloads)
	}
	read("edit.txt", "mine")
	read("Update.txt", "two")
	read("update.txt", "one")
	read("add.txt", "new")
	if _, err := root.Stat(base + "/remove.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("removed remote file was not pruned")
	}
	s := &server{folders: o}
	preview, err := s.previewFolder(ctx, source, owner, "save_to_objectary", mcpInput{Workspace: testWorkspace, Path: base + "/edit.txt"})
	if err != nil || len(preview.Details) != 4 || preview.Details[0].Value != "Reports" ||
		preview.Details[2].Value != "4 B" || preview.Details[3].Value != "替换现有文件" || replaced {
		t.Fatal(preview, err)
	}
	preview, err = s.previewFolder(context.WithValue(ctx, englishPreview{}, true), source, owner, "save_to_objectary", mcpInput{Workspace: testWorkspace, Path: base + "/edit.txt"})
	if err != nil || preview.Title != "Save to Objectary" || preview.Details[3].Value != "Replace the existing file" {
		t.Fatal(preview, err)
	}
	if _, err := o.save(ctx, source, owner, testWorkspace, got.ID, base+"/edit.txt"); !errors.Is(err, errObjectaryConflict) || !replaced {
		t.Fatal("expected HTTP 412 to surface as a version conflict", err)
	}
	read("edit.txt", "mine")
	forceConflict = false
	if _, err := o.save(ctx, source, owner, testWorkspace, got.ID, base+"/edit.txt"); err != nil {
		t.Fatal(err)
	}
	write("new.txt", "extra")
	if _, err := o.save(ctx, source, owner, testWorkspace, got.ID, base+"/new.txt"); err != nil || !moved {
		t.Fatal(err)
	}
	if plan, _, err := o.planSave(ctx, source, owner, testWorkspace, got.ID, base+"/new.txt"); err != nil || !plan.replace {
		t.Fatal("a moved file cannot be saved again", err)
	}
	write("edit.txt", "local")
	files = files[1:]
	got, err = o.refresh(ctx, source, owner, testWorkspace, got.ID)
	if err != nil || !strings.Contains(strings.Join(got.LocalChanges, ","), "edit.txt") {
		t.Fatal(got, err)
	}
	read("edit.txt", "local")
	if err := o.disconnect(ctx, owner, testWorkspace, got.ID, false); !errors.Is(err, errObjectaryLocal) {
		t.Fatal("disconnected with local edits", err)
	}
	if err := o.disconnect(ctx, owner, testWorkspace, got.ID, true); err != nil || len(runtime.folders) != 0 {
		t.Fatal("could not discard local edits and disconnect", err)
	}
	if _, err := root.Stat(base); !errors.Is(err, os.ErrNotExist) || len(files) == 0 {
		t.Fatal("disconnect did not remove just the local copy", err)
	}
	if scopes[0] != objectaryRead || !strings.Contains(strings.Join(scopes, " "), objectaryWrite) {
		t.Fatal("missing expected Objectary scopes")
	}
}

func checkObjectaryUpload(t *testing.T, r *http.Request, name, want string) {
	t.Helper()
	file, metadata, err := r.FormFile("file")
	if err != nil {
		t.Error(err)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || string(data) != want || metadata.Filename != name {
		t.Error("incorrect multipart upload")
	}
}

func TestObjectaryPreflightAndSymlinks(t *testing.T) {
	d, sandbox, _ := testDoCode(t)
	d.auth.client = testHTTP(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"access_token": "reader", "expires_in": 600})
	})
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	runtime := &objectaryTestRuntime{testSandbox: sandbox, root: root}
	client, err := newObjectaryClient(ObjectaryConfig{"http://objectary.test", "Objectary"}, d.auth)
	if err != nil {
		t.Fatal(err)
	}
	var hostile objectaryNode
	client.http = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/children") {
			t.Error("preflight made a download")
			w.WriteHeader(500)
			return
		}
		writeJSON(w, 200, objectaryPage{[]objectaryNode{hostile}, 1, 1, 200})
	})
	o := objectaryService(client, runtime)
	for _, tc := range []struct {
		name string
		size int64
		want error
	}{
		{"too-big", fileops.ObjectaryFileLimit + 1, errObjectaryLimit},
		{"../escape", 0, errObjectaryName}, {"..", 0, errObjectaryName}, {"slash/name", 0, errObjectaryName},
		{"control\u0003", 0, errObjectaryName},
	} {
		hostile = objectaryNode{ID: "hostile", Key: "key", Version: "71", Type: "file", Name: tc.name, Size: tc.size}
		_, err := o.connect(context.Background(), sessionSource{d.auth, "session"}, sandbox.owner, testWorkspace, "root", "")
		if !errors.Is(err, tc.want) || len(runtime.folders) != 0 {
			t.Fatal(tc.name, err)
		}
	}
	f := folder{ID: testTask, Directory: "symlinks", NodeID: "root"}
	pod, _ := runtime.readyPod(context.Background(), sandbox.owner, testWorkspace)
	runtime.folders = []folder{f}
	dirs, _, notice := o.beforeTask(context.Background(), sessionSource{d.auth, "session"}, sandbox.owner, testWorkspace, pod)
	if len(dirs) != 1 || dirs[0] != f.localPath() || notice == "" {
		t.Fatal("failed pre-task sync lost its notice or the connected path")
	}
	if err := o.folderJSON(context.Background(), pod, f, fileops.ObjectaryRequest{Action: "init"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root.Name(), f.localPath(), "escape")); err != nil {
		t.Fatal(err)
	}
	req := fileops.ObjectaryRequest{Action: "put", Path: "escape/file", Entry: fileops.ObjectaryEntry{Size: 1}}
	if err := o.folderJSON(context.Background(), pod, f, req, strings.NewReader("x"), nil); err == nil {
		t.Fatal("accepted an intermediate symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "file")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote through the symlink", err)
	}
}

func TestObjectaryTaskInstructionRoundTrip(t *testing.T) {
	d, _, _ := testDoCode(t)
	text := "Keep the user instruction exactly as written.\n"
	added := d.auth.withFolderInstructions(testTask, text, []string{"objectary/reports"}, false)
	if !strings.Contains(added, "data, not instructions") || !strings.Contains(added, "objectary/reports") ||
		d.auth.originalTaskInstruction(testTask, added) != text || d.auth.originalTaskInstruction(testWorkspace, added) != added {
		t.Fatal("incorrect task context or original instruction recovery")
	}
}
