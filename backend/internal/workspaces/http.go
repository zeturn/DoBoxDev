package workspaces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"docode/internal/workspaces/fileops"

	"github.com/gorilla/websocket"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/remotecommand"
)

type workspaceRuntime interface {
	taskSandbox
	List(context.Context, string) ([]Project, error)
	Get(context.Context, string, string) (Project, error)
	Create(context.Context, string, string, string) (Project, error)
	Open(context.Context, string, string) (Project, error)
	Stop(context.Context, string, string, bool) error
	File(context.Context, string, string, string, string, io.Reader) (fileops.Result, error)
	executor(*core.Pod, []string, bool, bool) (remotecommand.Executor, error)
}

type server struct {
	auth        *Auth
	runtime     workspaceRuntime
	files       workspaceFileRuntime
	terminalMu  sync.Mutex
	terminals   map[string]int
	fileStreams chan struct{}
	uploads     chan struct{}
	downloads   chan struct{}
	docode      *DoCode
	folders     *Objectary
	products    Products
}

// Products are the other products that the interface works with.
type Products struct {
	// Office is the origin that edits Office files in a frame, or empty.
	Office string
	// Apps is the JSON list for the apps menu, or nil.
	Apps json.RawMessage
}

type accountHandler func(http.ResponseWriter, *http.Request, Account, string)

func Handler(auth *Auth, runtime *Runtime, dist string) http.Handler {
	return HandlerWithDoCode(auth, runtime, dist, Products{}, nil)
}

func HandlerWithDoCode(auth *Auth, runtime *Runtime, dist string, products Products, docode *DoCode) http.Handler {
	return HandlerWithObjectary(auth, runtime, dist, products, docode, nil)
}

func HandlerWithObjectary(auth *Auth, runtime *Runtime, dist string, products Products, docode *DoCode, folders *Objectary) http.Handler {
	if docode != nil {
		docode.folders = folders
	}
	return handlerWithFiles(auth, runtime, dist, products, docode, runtime, folders)
}

func handlerWithFiles(auth *Auth, runtime *Runtime, dist string, products Products, docode *DoCode, files workspaceFileRuntime, objectary ...*Objectary) http.Handler {
	s := &server{docode: docode, products: products, auth: auth, runtime: runtime, files: files, terminals: make(map[string]int), fileStreams: make(chan struct{}, 24),
		uploads: make(chan struct{}, 4), downloads: make(chan struct{}, 4)}
	if len(objectary) != 0 {
		s.folders = objectary[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /auth/login", s.auth.Login)
	mux.HandleFunc("GET /auth/callback", s.auth.Callback)
	mux.HandleFunc("GET /api/account", s.account)
	mux.HandleFunc("POST /api/logout", s.protected(func(w http.ResponseWriter, _ *http.Request, account Account, _ string) { s.auth.Logout(w, account) }))
	mux.HandleFunc("GET /api/workspaces", s.protected(s.list))
	mux.HandleFunc("POST /api/workspaces", s.protected(s.create))
	mux.HandleFunc("GET /api/workspaces/{id}", s.protected(s.get))
	mux.HandleFunc("POST /api/workspaces/{id}/open", s.protected(s.open))
	mux.HandleFunc("POST /api/workspaces/{id}/stop", s.protected(s.stop(false)))
	mux.HandleFunc("DELETE /api/workspaces/{id}", s.protected(s.stop(true)))
	mux.HandleFunc("GET /api/workspaces/{id}/files", s.protected(s.file("list")))
	mux.HandleFunc("GET /api/workspaces/{id}/file", s.protected(s.file("read")))
	mux.HandleFunc("PUT /api/workspaces/{id}/file", s.protected(s.file("write")))
	mux.HandleFunc("POST /api/workspaces/{id}/file", s.protected(s.file("create")))
	s.registerFileRoutes(mux)
	mux.HandleFunc("GET /api/workspaces/{id}/terminal", s.protected(s.terminal))
	s.registerDoCode(mux)
	s.registerObjectary(mux)
	mux.HandleFunc("/mcp", s.mcp)
	mux.Handle("GET /assets/", http.FileServer(http.Dir(dist)))
	serveUI := func(w http.ResponseWriter, r *http.Request) {
		if id := r.PathValue("id"); id != "" && !projectID.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dist, "index.html"))
	}
	mux.HandleFunc("GET /{$}", serveUI)
	mux.HandleFunc("GET /workspaces/{id}", serveUI)
	mux.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(dist, "favicon.svg"))
	})
	frames := "'none'"
	if products.Office != "" {
		frames = products.Office
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; base-uri 'none'; frame-ancestors 'none'; frame-src "+frames+"; object-src 'none'; connect-src 'self' "+strings.Replace(auth.origin, "https://", "wss://", 1))
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) protected(handler accountHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account, signedIn := s.auth.Account(r)
		if !signedIn {
			writeError(w, http.StatusUnauthorized, "Sign in with BasaltPass.")
			return
		}
		if (r.Method != http.MethodGet || strings.EqualFold(r.Header.Get("Upgrade"), "websocket")) && r.Header.Get("Origin") != s.auth.origin {
			writeError(w, http.StatusForbidden, "This request must come from HollowData Workspaces.")
			return
		}
		handler(w, r, account, s.auth.owner(account))
	}
}

func (s *server) account(w http.ResponseWriter, r *http.Request) {
	if account, ok := s.auth.Account(r); ok {
		reply := map[string]any{"authenticated": true, "name": account.Name}
		if s.folders != nil {
			reply["objectary"] = true
		}
		if s.products.Office != "" {
			reply["office"] = s.products.Office
		}
		if s.products.Apps != nil {
			reply["apps"] = s.products.Apps
		}
		writeJSON(w, http.StatusOK, reply)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (s *server) list(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	projects, err := s.runtime.List(ctx, owner)
	s.reply(w, projects, err, http.StatusOK)
}

func (s *server) get(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	project, err := s.runtime.Get(ctx, owner, r.PathValue("id"))
	s.reply(w, project, err, http.StatusOK)
}

func (s *server) create(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	var request struct{ ID, Name string }
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, http.StatusBadRequest, "Enter a valid workspace name.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	project, err := s.runtime.Create(ctx, owner, request.ID, request.Name)
	s.reply(w, project, err, http.StatusCreated)
}

func (s *server) open(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	project, err := s.runtime.Open(ctx, owner, r.PathValue("id"))
	s.reply(w, project, err, http.StatusOK)
}

func (s *server) stop(remove bool) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		id := r.PathValue("id")
		if err := s.stopProject(ctx, owner, id, remove); err != nil {
			s.reply(w, nil, err, http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) stopProject(ctx context.Context, owner, id string, remove bool) error {
	if s.docode != nil {
		if err := s.docode.sandbox.owned(ctx, owner, id); err != nil {
			return err
		}
		taskCtx, finish := context.WithTimeout(ctx, 6*time.Second)
		release := s.docode.stopWorkspace(taskCtx, owner, id)
		finish()
		defer release()
	}
	if s.folders != nil {
		release, err := s.folders.lock(ctx, id)
		if err != nil {
			return err
		}
		defer release()
	}
	return s.runtime.Stop(ctx, owner, id, remove)
}

func (s *server) file(action string) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
		if !acquireFileSlot(w, s.fileStreams) {
			return
		}
		defer func() { <-s.fileStreams }()
		var input io.Reader
		if action == "write" || action == "create" {
			payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, fileops.MaxFileSize))
			if err != nil {
				writeError(w, http.StatusRequestEntityTooLarge, "Save a text file up to 512 KB.")
				return
			}
			input = bytes.NewReader(payload)
		}
		path := r.URL.Query().Get("path")
		if action == "list" && path == "" {
			path = "."
		}
		result, err := s.runtime.File(r.Context(), owner, r.PathValue("id"), action, path, input)
		if err == nil && result.Error != "" {
			writeError(w, http.StatusUnprocessableEntity, result.Error)
			return
		}
		s.reply(w, result, err, http.StatusOK)
	}
}

// terminalCommand shows the current folder in the prompt and reports it to the
// browser with OSC 7, the usual sequence for this.
var terminalCommand = []string{"/usr/bin/env",
	`PS1=\[\e[1;34m\]$PWD\[\e[0m\] \$ `,
	`PROMPT_COMMAND=printf '\e]7;file://%s\a' "$PWD"`,
	"/bin/bash", "--noprofile", "--norc", "-i"}

func (s *server) terminal(w http.ResponseWriter, r *http.Request, account Account, owner string) {
	if r.Header.Get("Origin") != s.auth.origin || !websocket.IsWebSocketUpgrade(r) {
		writeError(w, http.StatusForbidden, "Open the terminal from your workspace.")
		return
	}
	check, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	pod, err := s.runtime.readyPod(check, owner, r.PathValue("id"))
	cancel()
	if err != nil {
		s.reply(w, nil, err, http.StatusOK)
		return
	}
	s.terminalMu.Lock()
	if s.terminals[owner] >= 3 {
		s.terminalMu.Unlock()
		writeError(w, http.StatusTooManyRequests, "Close another terminal before opening a new one.")
		return
	}
	s.terminals[owner]++
	s.terminalMu.Unlock()
	defer func() {
		s.terminalMu.Lock()
		s.terminals[owner]--
		if s.terminals[owner] == 0 {
			delete(s.terminals, owner)
		}
		s.terminalMu.Unlock()
	}()
	executor, err := s.runtime.executor(pod, terminalCommand, true, true)
	if err != nil {
		s.reply(w, nil, err, http.StatusOK)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == s.auth.origin }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ctx, closeTerminal := context.WithDeadline(r.Context(), account.Expires)
	defer closeTerminal()
	serveTerminal(ctx, conn, executor)
}

func (s *server) reply(w http.ResponseWriter, result any, err error, success int) {
	var failure operationError
	switch {
	case err == nil:
		writeJSON(w, success, result)
	case errors.As(err, &failure):
		writeError(w, failure.status, failure.message)
	case errors.Is(err, errNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errNotReady), errors.Is(err, errDeleting):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errName):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errQuota):
		writeError(w, http.StatusTooManyRequests, err.Error())
	case apierrors.IsForbidden(err):
		slog.Warn("workspace operation denied by Kubernetes")
		writeError(w, http.StatusServiceUnavailable, "Workspace capacity is unavailable. Try again in a moment.")
	default:
		slog.Warn("workspace request failed")
		writeError(w, http.StatusServiceUnavailable, "The workspace service is temporarily unavailable.")
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
