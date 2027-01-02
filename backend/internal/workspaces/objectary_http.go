package workspaces

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strconv"
	"time"

	"docode/internal/workspaces/fileops"
)

func (s *server) registerObjectary(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/workspaces/{id}/folders", s.protected(s.folderHTTP("list_folders")))
	mux.HandleFunc("POST /api/workspaces/{id}/folders", s.protected(s.folderHTTP("connect_folder")))
	mux.HandleFunc("POST /api/workspaces/{id}/folders/{fid}/refresh", s.protected(s.folderHTTP("refresh_folder")))
	mux.HandleFunc("POST /api/workspaces/{id}/folders/{fid}/save", s.protected(s.folderHTTP("save_to_objectary")))
	mux.HandleFunc("DELETE /api/workspaces/{id}/folders/{fid}", s.protected(s.folderHTTP("disconnect_folder")))
	mux.HandleFunc("GET /api/objectary/nodes/{id}/children", s.protected(s.objectaryChildren))
}

func (s *server) objectaryChildren(w http.ResponseWriter, r *http.Request, account Account, _ string) {
	if s.folders == nil {
		s.reply(w, nil, errObjectaryDisabled, 200)
		return
	}
	page := 1
	if value := r.URL.Query().Get("page"); value != "" {
		var err error
		page, err = strconv.Atoi(value)
		if err != nil || page < 1 {
			s.reply(w, nil, errToolArguments, 200)
			return
		}
	}
	id := r.PathValue("id")
	if !validObjectaryID(id) {
		s.reply(w, nil, errToolArguments, 200)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	token, err := s.folders.client.token(ctx, sessionSource{s.auth, account.SessionID}, objectaryRead)
	if err != nil {
		s.reply(w, nil, err, 200)
		return
	}
	result, err := s.folders.client.children(ctx, token, id, page)
	if err == nil {
		dirs := []objectaryNode{}
		for _, item := range result.Items {
			if item.Type == "dir" && !item.Trashed && validObjectaryID(item.ID) {
				dirs = append(dirs, objectaryNode{ID: item.ID, Parent: id, Type: "dir", Name: item.Name})
			}
		}
		result.Items = dirs
	}
	s.reply(w, result, err, 200)
}

func (s *server) folderHTTP(action string) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, account Account, owner string) {
		in := mcpInput{Workspace: r.PathValue("id"), Folder: r.PathValue("fid")}
		if action == "connect_folder" || action == "save_to_objectary" {
			var input struct {
				Node   string `json:"node_id"`
				Parent string `json:"parent_id"`
				Path   string `json:"path"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
				s.reply(w, nil, errToolArguments, 200)
				return
			}
			in.Node, in.Parent, in.Path = input.Node, input.Parent, input.Path
		}
		if action == "disconnect_folder" {
			in.Discard = r.URL.Query().Get("discard_changes") == "true"
			var input struct {
				Discard *bool `json:"discard_changes"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&input); err != io.EOF {
				if err != nil || decoder.Decode(&struct{}{}) != io.EOF || input.Discard == nil {
					s.reply(w, nil, errToolArguments, 200)
					return
				}
				in.Discard = *input.Discard
			}
		}
		response, err := s.folderAction(r.Context(), sessionSource{s.auth, account.SessionID}, owner, action, in)
		status := 200
		if action == "connect_folder" {
			status = 201
		} else if action == "disconnect_folder" && err == nil {
			w.WriteHeader(204)
			return
		}
		s.reply(w, response, err, status)
	}
}

func (s *server) folderAction(ctx context.Context, source tokenSource, owner, name string, in mcpInput) (any, error) {
	if s.folders == nil {
		return nil, errObjectaryDisabled
	}
	o := s.folders
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	release, err := o.lock(ctx, in.Workspace)
	if err != nil {
		return nil, err
	}
	defer release()
	if name == "list_folders" {
		folders, err := o.list(ctx, owner, in.Workspace)
		return map[string]any{"folders": folders}, err
	}
	if s.docode != nil {
		// Check ownership before evaluating whether this workspace is busy.
		if err := s.docode.sandbox.owned(ctx, owner, in.Workspace); err != nil {
			return nil, err
		}
		release, err := s.docode.reserveWorkspace(in.Workspace)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	switch name {
	case "connect_folder":
		return o.connect(ctx, source, owner, in.Workspace, in.Node, in.Parent)
	case "refresh_folder":
		return o.refresh(ctx, source, owner, in.Workspace, in.Folder)
	case "save_to_objectary":
		return o.save(ctx, source, owner, in.Workspace, in.Folder, in.Path)
	case "disconnect_folder":
		return map[string]bool{"ok": true}, o.disconnect(ctx, owner, in.Workspace, in.Folder, in.Discard)
	default:
		return nil, errToolArguments
	}
}

func (s *server) previewFolder(ctx context.Context, source tokenSource, owner, name string, in mcpInput) (actionPreview, error) {
	if s.folders == nil {
		return actionPreview{}, errObjectaryDisabled
	}
	o := s.folders
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	release, err := o.lock(ctx, in.Workspace)
	if err != nil {
		return actionPreview{}, err
	}
	defer release()
	if name == "save_to_objectary" {
		plan, _, err := o.planSave(ctx, source, owner, in.Workspace, "", in.Path)
		if err != nil {
			return actionPreview{}, err
		}
		action := previewText(ctx, "新建文件", "Create a new file")
		if plan.replace {
			action = previewText(ctx, "替换现有文件", "Replace the existing file")
		}
		return actionPreview{previewText(ctx, "保存到 Objectary", "Save to Objectary"), []previewDetail{
			{previewText(ctx, "文件夹", "Folder"), plan.target}, {previewText(ctx, "文件", "File"), path.Base(plan.relative)},
			{previewText(ctx, "大小", "Size"), previewSize(plan.local.Size)}, {previewText(ctx, "操作", "Action"), action},
		}}, nil
	}
	folders, err := o.runtime.folderMetadata(ctx, owner, in.Workspace)
	if err != nil {
		return actionPreview{}, err
	}
	index := folderIndex(folders, in.Folder)
	if index < 0 {
		return actionPreview{}, errFolderMissing
	}
	f := folders[index]
	pod, err := o.runtime.readyPod(ctx, owner, in.Workspace)
	if err != nil {
		return actionPreview{}, err
	}
	state, err := o.inspect(ctx, pod, f)
	if err != nil {
		return actionPreview{}, err
	}
	changes := fileops.ObjectaryChanges(state)
	if !in.Discard && len(changes) != 0 {
		return actionPreview{}, errObjectaryLocal
	}
	var files int
	var size int64
	for _, item := range state.Local {
		if item.Kind != "dir" {
			files++
			size += item.Size
		}
	}
	return actionPreview{previewText(ctx, "断开 Objectary 文件夹", "Disconnect the Objectary folder"), []previewDetail{
		{previewText(ctx, "文件夹", "Folder"), f.Name},
		{previewText(ctx, "本地文件", "Local files"), strconv.Itoa(files) + " (" + previewSize(size) + ")"},
		{previewText(ctx, "未写回的改动", "Changes not saved back"), strconv.Itoa(len(changes))},
		{previewText(ctx, "影响", "Effect"), previewText(ctx, "删除工作区里的副本，Objectary 里的原文件保留。", "Deletes the copy in the workspace and keeps the originals in Objectary.")},
	}}, nil
}
