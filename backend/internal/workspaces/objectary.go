package workspaces

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"docode/internal/workspaces/fileops"

	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/remotecommand"
)

const foldersAnnotation = "workspaces.dobox.dev/objectary-folders"

type folder struct {
	ID          string     `json:"id"`
	NodeID      string     `json:"node_id"`
	Name        string     `json:"name"`
	Directory   string     `json:"directory"`
	ConnectedAt time.Time  `json:"connected_at"`
	LastSync    *time.Time `json:"last_sync,omitempty"`
}

func (f folder) localPath() string { return "objectary/" + f.Directory }

type folderView struct {
	folder
	LocalChanges []string              `json:"local_changes"`
	ChangedFiles []fileops.ChangedFile `json:"changed_files,omitempty"`
}

type folderRuntime interface {
	readyPod(context.Context, string, string) (*core.Pod, error)
	folderMetadata(context.Context, string, string) ([]folder, error)
	setFolderMetadata(context.Context, string, string, []folder) error
	folderExec(context.Context, *core.Pod, fileops.ObjectaryRequest, io.Reader, io.Writer) error
}

type Objectary struct {
	client  *objectaryClient
	runtime folderRuntime
	locks   [256]chan struct{}
	saves   chan struct{}
}

func NewObjectary(cfg ObjectaryConfig, auth *Auth, runtime *Runtime) (*Objectary, error) {
	if cfg.URL == "" && cfg.Resource == "" {
		return nil, nil
	}
	client, err := newObjectaryClient(cfg, auth)
	if err != nil {
		return nil, err
	}
	return objectaryService(client, runtime), nil
}

func objectaryService(client *objectaryClient, runtime folderRuntime) *Objectary {
	o := &Objectary{client: client, runtime: runtime, saves: make(chan struct{}, 2)}
	for i := range o.locks {
		o.locks[i] = make(chan struct{}, 1)
	}
	return o
}

func (o *Objectary) lock(ctx context.Context, id string) (func(), error) {
	if !projectID.MatchString(id) {
		return nil, errNotFound
	}
	index, _ := strconv.ParseUint(id[:2], 16, 8)
	lock := o.locks[index]
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, operationError{409, "The workspace is busy with another folder operation."}
	}
}

func (r *Runtime) folderMetadata(ctx context.Context, owner, id string) ([]folder, error) {
	claim, err := r.claim(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	folders := []folder{}
	if value := claim.Annotations[foldersAnnotation]; value != "" && json.Unmarshal([]byte(value), &folders) != nil {
		return nil, errors.New("invalid folder metadata")
	}
	return folders, nil
}

func (r *Runtime) setFolderMetadata(ctx context.Context, owner, id string, folders []folder) error {
	claim, err := r.claim(ctx, owner, id)
	if err != nil {
		return err
	}
	if claim.DeletionTimestamp != nil {
		return errDeleting
	}
	value, err := json.Marshal(folders)
	if err != nil {
		return err
	}
	metadata := map[string]any{"metadata": map[string]any{"uid": claim.UID, "resourceVersion": claim.ResourceVersion,
		"annotations": map[string]string{foldersAnnotation: string(value)}}}
	patch, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	_, err = r.claims().Patch(ctx, claim.Name, types.MergePatchType, patch, meta.PatchOptions{})
	return err
}

func (r *Runtime) folderExec(ctx context.Context, pod *core.Pod, request fileops.ObjectaryRequest, data io.Reader, output io.Writer) error {
	frame, err := json.Marshal(request)
	if err != nil {
		return err
	}
	var input io.Reader = bytes.NewReader(append(frame, '\n'))
	if data != nil {
		input = io.MultiReader(input, data)
	}
	executor, err := r.executor(pod, []string{"/usr/local/bin/dobox-files", "objectary"}, true, false)
	if err != nil {
		return err
	}
	return executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: input, Stdout: output, Stderr: io.Discard})
}

func (o *Objectary) folderJSON(ctx context.Context, pod *core.Pod, f folder, req fileops.ObjectaryRequest, input io.Reader, out any) error {
	req.ID, req.Directory = f.ID, f.Directory
	output := boundedBuffer{limit: 32 << 20}
	if err := o.runtime.folderExec(ctx, pod, req, input, &output); err != nil {
		return err
	}
	var result fileops.ObjectaryResult
	if json.Unmarshal(output.Bytes(), &result) != nil {
		return errObjectaryUnavailable
	}
	if result.Error != "" {
		status := 422
		if result.Conflict {
			status = 409
		}
		return operationError{status, result.Error}
	}
	if out != nil && json.Unmarshal(output.Bytes(), out) != nil {
		return errObjectaryUnavailable
	}
	return nil
}

func (o *Objectary) inspect(ctx context.Context, pod *core.Pod, f folder) (fileops.ObjectaryState, error) {
	var result fileops.ObjectaryState
	err := o.folderJSON(ctx, pod, f, fileops.ObjectaryRequest{Action: "inspect"}, nil, &result)
	if err == nil && (result.Manifest.Files == nil || result.Local == nil) {
		err = errObjectaryUnavailable
	}
	return result, err
}

func (o *Objectary) list(ctx context.Context, owner, id string) ([]folderView, error) {
	folders, err := o.runtime.folderMetadata(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	result := make([]folderView, 0, len(folders))
	if len(folders) == 0 {
		return result, nil
	}
	pod, err := o.runtime.readyPod(ctx, owner, id)
	if err != nil && !errors.Is(err, errNotReady) {
		return nil, err
	}
	for _, f := range folders {
		item := folderView{folder: f}
		if pod != nil {
			state, err := o.inspect(ctx, pod, f)
			if err != nil {
				return nil, err
			}
			item.LocalChanges = fileops.ObjectaryChanges(state)
		}
		result = append(result, item)
	}
	return result, nil
}

type objectaryTree struct {
	dirs  []string
	files map[string]fileops.ObjectaryEntry
}

func (c *objectaryClient) tree(ctx context.Context, token, root string) (objectaryTree, error) {
	tree := objectaryTree{dirs: []string{}, files: map[string]fileops.ObjectaryEntry{}}
	type directory struct{ id, prefix string }
	queue := []directory{{root, ""}}
	nodes := map[string]bool{root: true}
	names := map[string]bool{}
	var total int64
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		err := c.eachChild(ctx, token, dir.id, func(node objectaryNode) (bool, error) {
			name := path.Join(dir.prefix, node.Name)
			if !validObjectaryID(node.ID) || !fileops.ObjectaryName(node.Name) || !fileops.ObjectaryPath(name) ||
				nodes[node.ID] || names[name] {
				return false, errObjectaryName
			}
			nodes[node.ID], names[name] = true, true
			switch node.Type {
			case "dir":
				if len(tree.dirs) >= 4000 {
					return false, operationError{422, "The Objectary folder contains too many subfolders."}
				}
				tree.dirs = append(tree.dirs, name)
				queue = append(queue, directory{node.ID, name})
			case "file":
				if node.Size < 0 || node.Size > fileops.ObjectaryFileLimit || total+node.Size > fileops.ObjectaryTotalLimit ||
					len(tree.files) >= fileops.ObjectaryFileCount {
					return false, errObjectaryLimit
				}
				if node.Key == "" || len(node.Key) > 1024 || !validObjectaryVersion(node.Version.String()) {
					return false, errObjectaryUnavailable
				}
				total += node.Size
				tree.files[name] = fileops.ObjectaryEntry{NodeID: node.ID, Key: node.Key, Version: node.Version.String(), Size: node.Size}
			default:
				return false, errObjectaryUnavailable
			}
			return false, nil
		})
		if err != nil {
			return tree, err
		}
	}
	slices.Sort(tree.dirs)
	return tree, nil
}

func (o *Objectary) sync(ctx context.Context, pod *core.Pod, f folder, token string, tree objectaryTree) (view folderView, err error) {
	var changes []fileops.ChangedFile
	defer func() {
		slices.SortFunc(changes, func(a, b fileops.ChangedFile) int { return strings.Compare(a.Path, b.Path) })
		view.ChangedFiles = changes
	}()
	state, err := o.inspect(ctx, pod, f)
	if err != nil {
		return folderView{}, err
	}
	if item, exists := state.Local["."]; exists && item.Kind != "dir" {
		return folderView{}, operationError{409, "The local folder has been replaced. Move the local item before refreshing."}
	}
	for name, baseline := range state.Manifest.Files {
		local, exists := state.Local[name]
		if _, present := tree.files[name]; present || (exists && (local.Kind != "file" || local.Hash == "" || local.Hash != baseline.Hash)) {
			continue
		}
		req := fileops.ObjectaryRequest{Action: "remove", Path: name, Expected: baseline.Hash}
		if err := o.folderJSON(ctx, pod, f, req, nil, nil); err != nil {
			return folderView{}, err
		}
		if exists {
			changes = append(changes, fileops.ChangedFile{Path: f.localPath() + "/" + name, Status: "D"})
		}
		delete(state.Local, name)
		delete(state.Manifest.Files, name)
	}
	blocked := func(name string) bool {
		for part := path.Dir(name); part != "."; part = path.Dir(part) {
			if item, exists := state.Local[part]; exists && item.Kind != "dir" {
				return true
			}
		}
		return false
	}
	dirs := make([]string, 0, len(tree.dirs))
	for _, name := range tree.dirs {
		item, exists := state.Local[name]
		if !blocked(name) && (!exists || item.Kind == "dir") {
			dirs = append(dirs, name)
		}
	}
	if !slices.Equal(dirs, state.Manifest.Directories) || !state.Exists || missingObjectaryDir(dirs, state.Local) {
		req := fileops.ObjectaryRequest{Action: "directories", Directories: dirs}
		if err := o.folderJSON(ctx, pod, f, req, nil, nil); err != nil {
			return folderView{}, err
		}
		state, err = o.inspect(ctx, pod, f)
		if err != nil {
			return folderView{}, err
		}
	}
	names := make([]string, 0, len(tree.files))
	for name := range tree.files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		entry := tree.files[name]
		local, exists := state.Local[name]
		baseline, tracked := state.Manifest.Files[name]
		if blocked(name) || (exists && (!tracked || local.Kind != "file" || local.Hash == "" ||
			local.Hash != baseline.Hash || (entry.Version == baseline.Version && entry.NodeID == baseline.NodeID))) {
			continue
		}
		resp, err := o.client.request(ctx, token, http.MethodGet, "/nodes/"+url.PathEscape(entry.NodeID)+"/download", nil, "", "", 0)
		if err != nil {
			return folderView{}, err
		}
		if resp.ContentLength >= 0 && resp.ContentLength != entry.Size {
			resp.Body.Close()
			return folderView{}, operationError{409, "The Objectary file changed during sync. Refresh the folder again."}
		}
		stop := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
		req := fileops.ObjectaryRequest{Action: "put", Path: name, Expected: local.Hash, Entry: entry}
		err = o.folderJSON(ctx, pod, f, req, resp.Body, nil)
		stop()
		resp.Body.Close()
		if err != nil {
			return folderView{}, err
		}
		// The sandbox checked and recorded the actual SHA-256 of this download.
		status := "A"
		if exists {
			status = "M"
		}
		changes = append(changes, fileops.ChangedFile{Path: f.localPath() + "/" + name, Status: status})
		delete(state.Local, name)
	}
	now := time.Now().UTC()
	f.LastSync = &now
	return folderView{folder: f, LocalChanges: fileops.ObjectaryChanges(state)}, nil
}

func missingObjectaryDir(dirs []string, local map[string]fileops.ObjectaryLocal) bool {
	for _, dir := range dirs {
		if local[dir].Kind != "dir" {
			return true
		}
	}
	return false
}

func folderSlug(name string) string {
	var result strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			result.WriteRune(r)
		case r == ' ':
			result.WriteByte('-')
		}
		if result.Len() >= 32 {
			break
		}
	}
	if result.Len() == 0 {
		return "folder"
	}
	return result.String()
}

func (o *Objectary) connect(ctx context.Context, source tokenSource, owner, id, node, parent string) (folderView, error) {
	folders, err := o.runtime.folderMetadata(ctx, owner, id)
	if err != nil {
		return folderView{}, err
	}
	if len(folders) >= 5 {
		return folderView{}, operationError{422, "Connect up to five Objectary folders to a workspace."}
	}
	if !validObjectaryID(node) || (parent != "" && !validObjectaryID(parent)) {
		return folderView{}, errToolArguments
	}
	if slices.ContainsFunc(folders, func(f folder) bool { return f.NodeID == node }) {
		return folderView{}, operationError{409, "This Objectary folder is already connected."}
	}
	pod, err := o.runtime.readyPod(ctx, owner, id)
	if err != nil {
		return folderView{}, err
	}
	token, err := o.client.token(ctx, source, objectaryRead)
	if err != nil {
		return folderView{}, err
	}
	name := "Objectary"
	if node != "root" {
		if parent == "" {
			parent = "root"
		}
		name = ""
		err := o.client.eachChild(ctx, token, parent, func(item objectaryNode) (bool, error) {
			if item.ID == node && item.Type == "dir" {
				name = item.Name
			}
			return name != "", nil
		})
		if err != nil {
			return folderView{}, err
		}
		if name == "" {
			return folderView{}, operationError{404, "The Objectary folder was not found in the selected parent."}
		}
		if !fileops.ObjectaryName(name) {
			return folderView{}, errObjectaryName
		}
	}
	tree, err := o.client.tree(ctx, token, node)
	if err != nil {
		return folderView{}, err
	}
	fid := newWorkspaceID()
	f := folder{ID: fid, NodeID: node, Name: name, Directory: folderSlug(name) + "-" + fid[:12], ConnectedAt: time.Now().UTC()}
	if err := o.folderJSON(ctx, pod, f, fileops.ObjectaryRequest{Action: "init"}, nil, nil); err != nil {
		return folderView{}, err
	}
	folders = append(folders, f)
	if err := o.runtime.setFolderMetadata(ctx, owner, id, folders); err != nil {
		return folderView{}, err
	}
	return o.refreshTree(ctx, owner, id, pod, folders, len(folders)-1, token, tree)
}

func folderIndex(folders []folder, fid string) int {
	return slices.IndexFunc(folders, func(f folder) bool { return f.ID == fid })
}

func (o *Objectary) refresh(ctx context.Context, source tokenSource, owner, id, fid string) (folderView, error) {
	folders, err := o.runtime.folderMetadata(ctx, owner, id)
	if err != nil {
		return folderView{}, err
	}
	index := folderIndex(folders, fid)
	if index < 0 {
		return folderView{}, errFolderMissing
	}
	pod, err := o.runtime.readyPod(ctx, owner, id)
	if err != nil {
		return folderView{}, err
	}
	token, err := o.client.token(ctx, source, objectaryRead)
	if err != nil {
		return folderView{}, err
	}
	tree, err := o.client.tree(ctx, token, folders[index].NodeID)
	if err != nil {
		return folderView{}, err
	}
	return o.refreshTree(ctx, owner, id, pod, folders, index, token, tree)
}

func (o *Objectary) refreshTree(ctx context.Context, owner, id string, pod *core.Pod, folders []folder, index int, token string, tree objectaryTree) (folderView, error) {
	view, err := o.sync(ctx, pod, folders[index], token, tree)
	if err != nil {
		return view, err
	}
	folders[index] = view.folder
	return view, o.runtime.setFolderMetadata(ctx, owner, id, folders)
}

func (o *Objectary) disconnect(ctx context.Context, owner, id, fid string, discard bool) error {
	folders, err := o.runtime.folderMetadata(ctx, owner, id)
	if err != nil {
		return err
	}
	index := folderIndex(folders, fid)
	if index < 0 {
		return errFolderMissing
	}
	pod, err := o.runtime.readyPod(ctx, owner, id)
	if err != nil {
		return err
	}
	f := folders[index]
	if !discard {
		state, err := o.inspect(ctx, pod, f)
		if err != nil {
			return err
		}
		if len(fileops.ObjectaryChanges(state)) != 0 {
			return errObjectaryLocal
		}
	}
	if err := o.folderJSON(ctx, pod, f, fileops.ObjectaryRequest{Action: "disconnect", Discard: discard}, nil, nil); err != nil {
		var failure operationError
		if !discard && errors.As(err, &failure) && failure.status == 409 {
			return errObjectaryLocal
		}
		return err
	}
	return o.runtime.setFolderMetadata(ctx, owner, id, slices.Delete(folders, index, index+1))
}

type savePlan struct {
	folder
	relative, parent, target, readToken string
	local                               fileops.ObjectaryLocal
	entry                               fileops.ObjectaryEntry
	replace                             bool
}

func (o *Objectary) planSave(ctx context.Context, source tokenSource, owner, id, fid, name string) (savePlan, *core.Pod, error) {
	if !fileops.ObjectaryPath(name) {
		return savePlan{}, nil, errToolArguments
	}
	folders, err := o.runtime.folderMetadata(ctx, owner, id)
	if err != nil {
		return savePlan{}, nil, err
	}
	index := slices.IndexFunc(folders, func(f folder) bool {
		return (fid == "" || fid == f.ID) && strings.HasPrefix(name, f.localPath()+"/")
	})
	if index < 0 {
		return savePlan{}, nil, errFolderMissing
	}
	f := folders[index]
	pod, err := o.runtime.readyPod(ctx, owner, id)
	if err != nil {
		return savePlan{}, nil, err
	}
	state, err := o.inspect(ctx, pod, f)
	if err != nil {
		return savePlan{}, nil, err
	}
	relative := strings.TrimPrefix(name, f.localPath()+"/")
	local := state.Local[relative]
	if local.Kind != "file" || local.Size > fileops.ObjectaryFileLimit {
		return savePlan{}, nil, operationError{422, "Choose a regular file up to 50 MiB inside a connected folder."}
	}
	token, err := o.client.token(ctx, source, objectaryRead)
	if err != nil {
		return savePlan{}, nil, err
	}
	parent := f.NodeID
	target := f.Name
	if dir := path.Dir(relative); dir != "." {
		for segment := range strings.SplitSeq(dir, "/") {
			var next string
			err := o.client.eachChild(ctx, token, parent, func(item objectaryNode) (bool, error) {
				if item.Name == segment && item.Type == "dir" && validObjectaryID(item.ID) {
					next = item.ID
				}
				return next != "", nil
			})
			if err != nil {
				return savePlan{}, nil, err
			}
			if next == "" {
				return savePlan{}, nil, operationError{409, "Create the destination subfolder in Objectary before saving this file."}
			}
			parent, target = next, target+"/"+segment
		}
	}
	entry, replace := state.Manifest.Files[relative]
	var existing objectaryNode
	err = o.client.eachChild(ctx, token, parent, func(item objectaryNode) (bool, error) {
		if item.Name == path.Base(relative) {
			existing = item
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return savePlan{}, nil, err
	}
	if replace {
		if existing.Type != "file" || existing.ID != entry.NodeID || existing.Key != entry.Key || !validObjectaryVersion(entry.Version) {
			return savePlan{}, nil, errObjectaryConflict
		}
	} else if existing.ID != "" {
		return savePlan{}, nil, errObjectaryConflict
	}
	return savePlan{f, relative, parent, target, token, local, entry, replace}, pod, nil
}

func (o *Objectary) save(ctx context.Context, source tokenSource, owner, id, fid, name string) (map[string]any, error) {
	select {
	case o.saves <- struct{}{}:
		defer func() { <-o.saves }()
	default:
		return nil, operationError{429, "Too many Objectary saves. Try again shortly."}
	}
	plan, pod, err := o.planSave(ctx, source, owner, id, fid, name)
	if err != nil {
		return nil, err
	}
	req := fileops.ObjectaryRequest{Action: "read", ID: plan.ID, Directory: plan.Directory, Path: plan.relative}
	output := boundedBuffer{limit: fileops.ObjectaryFileLimit + 2}
	if err := o.runtime.folderExec(ctx, pod, req, nil, &output); err != nil {
		return nil, err
	}
	data := output.Bytes()
	if len(data) == 0 || data[0] != 1 || int64(len(data)-1) != plan.local.Size {
		return nil, operationError{409, "The local file changed. Try saving it again."}
	}
	content := data[1:]
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	if plan.local.Hash != "" && hash != plan.local.Hash {
		return nil, operationError{409, "The local file changed. Try saving it again."}
	}
	token, err := o.client.token(ctx, source, objectaryWrite)
	if err != nil {
		return nil, err
	}
	entry := plan.entry
	if plan.replace {
		var replaced struct {
			Version json.Number `json:"versionId"`
		}
		err := o.client.upload(ctx, token, "/files/"+url.PathEscape(entry.Key)+"/replace", path.Base(name), entry.Version, content, &replaced)
		if err != nil {
			return nil, err
		}
		entry.Version = replaced.Version.String()
	} else {
		entry, err = o.saveNew(ctx, plan, token, content)
		if err != nil {
			return nil, err
		}
	}
	if !validObjectaryVersion(entry.Version) {
		return nil, operationError{502, "Objectary saved the file without returning a usable version. Check the destination before retrying."}
	}
	entry.Size, entry.Hash = int64(len(content)), hash
	if err := o.folderJSON(ctx, pod, plan.folder, fileops.ObjectaryRequest{Action: "record", Path: plan.relative, Entry: entry}, nil, nil); err != nil {
		return nil, operationError{502, "Objectary saved the file, but the workspace could not record its version."}
	}
	return map[string]any{"path": name, "version_id": entry.Version, "created": !plan.replace}, nil
}

func (o *Objectary) saveNew(ctx context.Context, plan savePlan, token string, content []byte) (fileops.ObjectaryEntry, error) {
	var uploaded struct {
		Key string `json:"key"`
	}
	if err := o.client.upload(ctx, token, "/files/upload", path.Base(plan.relative), "", content, &uploaded); err != nil {
		return fileops.ObjectaryEntry{}, err
	}
	var entry fileops.ObjectaryEntry
	var uploadedName string
	if uploaded.Key != "" {
		_ = o.client.eachChild(ctx, plan.readToken, "root", func(item objectaryNode) (bool, error) {
			if item.Type == "file" && item.Key == uploaded.Key && validObjectaryID(item.ID) {
				entry = fileops.ObjectaryEntry{NodeID: item.ID, Key: item.Key, Version: item.Version.String()}
				uploadedName = item.Name
				return true, nil
			}
			return false, nil
		})
	}
	if entry.NodeID == "" {
		return entry, operationError{502, "The upload completed, but its node was not found. Check the Objectary root before retrying."}
	}
	if uploadedName != path.Base(plan.relative) {
		return entry, operationError{409, "Objectary uploaded the file under a different name. Check the Objectary root before retrying."}
	}
	if plan.parent != "root" {
		body, _ := json.Marshal(map[string]string{"targetParentId": plan.parent, "conflict": "fail"})
		resp, err := o.client.request(ctx, token, http.MethodPatch, "/nodes/"+url.PathEscape(entry.NodeID)+"/move",
			bytes.NewReader(body), "application/json", "", 0)
		if err != nil {
			status := 502
			if errors.Is(err, errObjectaryConflict) {
				status = 409
			}
			return entry, operationError{status, "The file was uploaded to the Objectary root, but could not be moved to the target folder. Check the root before retrying."}
		}
		// Objectary gives a moved file a new ID.
		var moved struct {
			Item struct {
				ID string `json:"nodeId"`
			} `json:"item"`
		}
		if err := readObjectaryJSON(resp, &moved); err != nil || !validObjectaryID(moved.Item.ID) {
			return entry, operationError{502, "Objectary saved the file without returning its new location. Refresh the folder before saving again."}
		}
		entry.NodeID = moved.Item.ID
	}
	return entry, nil
}
