package workspaces

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"docode/internal/workspaces/fileops"

	core "k8s.io/api/core/v1"
)

type internalAction func(http.ResponseWriter, *http.Request, *activeTask, *core.Pod)

func (d *DoCode) InternalHandler() http.Handler {
	mux := http.NewServeMux()
	if d == nil {
		return mux
	}
	for _, route := range []struct{ method, action string }{
		{"POST", "exec"}, {"POST", "files/read"}, {"POST", "files/write"}, {"POST", "files/list"}, {"POST", "files/search"},
		{"GET", "git/status"}, {"GET", "git/diff"}, {"POST", "agent/sessions"},
	} {
		mux.HandleFunc(route.method+" /api/projects/{workspace}/"+route.action, d.granted(func(w http.ResponseWriter, r *http.Request, t *activeTask, p *core.Pod) {
			d.tool(w, r, t, p, route.action)
		}))
	}
	for _, route := range []struct{ method, endpoint string }{{"GET", "/models"}, {"POST", "/chat/completions"}} {
		mux.HandleFunc(route.method+" /internal/model/v1"+route.endpoint, d.granted(func(w http.ResponseWriter, r *http.Request, t *activeTask, _ *core.Pod) {
			d.proxyModel(w, r, t, route.endpoint)
		}))
	}
	mux.HandleFunc("POST /internal/task/finished", d.granted(func(w http.ResponseWriter, _ *http.Request, t *activeTask, _ *core.Pod) {
		d.remove(t)
		w.WriteHeader(204)
	}))
	return mux
}

func (d *DoCode) granted(handle internalAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var task *activeTask
		uid := ""
		hash := sha256.Sum256([]byte(bearer))
		d.mu.Lock()
		for _, candidate := range d.active {
			if subtle.ConstantTimeCompare(hash[:], candidate.hash[:]) == 1 {
				task, uid = candidate, candidate.uid
			}
		}
		d.mu.Unlock()
		if !ok || task == nil || task.ctx.Err() != nil || uid == "" {
			writeError(w, 401, "The task grant has expired or was revoked.")
			return
		}
		if id := r.PathValue("workspace"); id != "" && id != task.workspace {
			writeError(w, 404, "Workspace not found.")
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		unregister := context.AfterFunc(task.ctx, cancel)
		defer unregister()
		check, done := context.WithTimeout(ctx, 8*time.Second)
		pod, err := d.sandbox.readyPod(check, task.owner, task.workspace)
		done()
		if ctx.Err() != nil {
			writeError(w, 401, "The task grant has expired or was revoked.")
			return
		}
		if errors.Is(err, errNotFound) || errors.Is(err, errNotReady) || (err == nil && string(pod.UID) != uid) {
			if r.URL.Path == "/internal/task/finished" {
				d.remove(task)
			}
			writeError(w, 409, "The workspace was stopped or replaced.")
			return
		}
		if err != nil {
			writeError(w, 503, "The workspace is temporarily unavailable.")
			return
		}
		handle(w, r.WithContext(ctx), task, pod)
	}
}

func toolPath(value string) string {
	if value == "/workspace" || value == "" {
		return "."
	}
	value = strings.TrimPrefix(value, "/workspace/")
	if strings.HasPrefix(value, "/") {
		return value
	}
	return path.Clean(value)
}

func (d *DoCode) tool(w http.ResponseWriter, r *http.Request, task *activeTask, pod *core.Pod, action string) {
	var input struct {
		Path, Content, Query string
		Command              json.RawMessage
		Cwd                  string `json:"working_dir"`
		Timeout              int    `json:"timeout_sec"`
		Limit                int    `json:"output_limit"`
		MaxBytes             int    `json:"max_bytes"`
		MaxLines             int    `json:"max_lines"`
	}
	if r.Method == "POST" && json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&input) != nil {
		writeError(w, 400, "Enter a valid workspace tool request.")
		return
	}
	if action == "agent/sessions" {
		writeJSON(w, 200, map[string]int{"id": 1})
		return
	}
	name := toolPath(input.Path)
	var args []string
	var stdin io.Reader
	timeout := 13 * time.Second
	switch action {
	case "exec":
		command := fileops.Command{Cwd: toolPath(input.Cwd), Timeout: input.Timeout, Limit: input.Limit}
		if json.Unmarshal(input.Command, &command.Command) != nil {
			var shell string
			if json.Unmarshal(input.Command, &shell) != nil || shell == "" {
				writeError(w, 400, "Enter a command to run.")
				return
			}
			command.Command = []string{"bash", "-lc", shell}
		}
		if !fileops.ValidPath(command.Cwd) || len(command.Command) == 0 {
			writeError(w, 400, "Enter a command and a directory inside the workspace.")
			return
		}
		if command.Timeout <= 0 {
			command.Timeout = 120
		}
		command.Timeout = min(command.Timeout, 300)
		timeout = time.Duration(command.Timeout+5) * time.Second
		data, _ := json.Marshal(command)
		stdin = bytes.NewReader(append(data, '\n'))
		args = []string{"run"}
	case "files/list", "files/read", "files/write", "files/search":
		if !fileops.ValidPath(name) || (name == "." && (action == "files/write" || action == "files/read")) {
			writeError(w, 400, "Enter a path inside the workspace.")
			return
		}
		switch action {
		case "files/search":
			args = []string{"search", input.Query, name}
		case "files/write":
			args = []string{"upsert", name}
			stdin = strings.NewReader(input.Content)
		default:
			args = []string{strings.TrimPrefix(action, "files/"), name}
		}
	default:
		args = []string{"changes", task.id}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	data, err := d.sandbox.taskExec(ctx, pod, args, stdin, action == "exec")
	if err != nil {
		check, done := context.WithTimeout(r.Context(), 2*time.Second)
		current, podErr := d.sandbox.readyPod(check, task.owner, task.workspace)
		done()
		if errors.Is(podErr, errNotFound) || errors.Is(podErr, errNotReady) || (podErr == nil && current.UID != pod.UID) {
			writeError(w, 409, "The workspace was stopped or replaced.")
			return
		}
		writeError(w, 503, "The workspace tool is temporarily unavailable.")
		return
	}
	var result fileops.Result
	if json.Unmarshal(data, &result) != nil {
		writeError(w, 502, "The workspace tool returned an invalid response.")
		return
	}
	if result.Error != "" {
		writeError(w, 422, result.Error)
		return
	}
	switch action {
	case "files/list":
		var lines strings.Builder
		if result.Entries != nil {
			for _, entry := range *result.Entries {
				lines.WriteString(entry.Name)
				if entry.Dir {
					lines.WriteByte('/')
				}
				lines.WriteByte('\n')
			}
		}
		writeJSON(w, 200, fileops.CommandResult{Output: lines.String()})
	case "files/read":
		if result.Content == nil {
			writeError(w, 502, "The workspace did not return the file.")
			return
		}
		content := *result.Content
		if input.MaxLines > 0 {
			for i := 0; i < len(content); i++ {
				if content[i] == '\n' {
					input.MaxLines--
					if input.MaxLines == 0 {
						content = content[:i+1]
						break
					}
				}
			}
		}
		if input.MaxBytes > 0 && len(content) > input.MaxBytes {
			end := input.MaxBytes
			for end > 0 && !utf8.RuneStart(content[end]) {
				end--
			}
			content = content[:end]
		}
		writeJSON(w, 200, map[string]any{"content": content, "path": name, "file_name": path.Base(name), "bytes": len(content), "truncated": len(content) < len(*result.Content)})
	case "git/status":
		var changes fileops.ChangesResult
		if json.Unmarshal(data, &changes) != nil {
			writeError(w, 502, "The workspace returned an invalid snapshot.")
			return
		}
		var output strings.Builder
		for _, file := range changes.Files {
			prefix := " " + file.Status
			if file.Status == "A" {
				prefix = "??"
			}
			output.WriteString(prefix + " " + file.Path + "\n")
		}
		writeJSON(w, 200, map[string]any{"status": output.String(), "files": changes.Files})
	default:
		writeJSON(w, 200, json.RawMessage(data))
	}
}
