package workspaces

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"docode/internal/workspaces/fileops"
)

type workspaceFileRuntime interface {
	fileJSON(context.Context, string, string, io.Reader, ...string) (json.RawMessage, error)
	uploadFile(context.Context, string, string, string, string, int64, io.ReadCloser) (fileops.Result, error)
	downloadFile(context.Context, string, string, string) (*bufio.Reader, func())
}

func (s *server) registerFileRoutes(mux *http.ServeMux) {
	for _, route := range []struct {
		pattern string
		args    func(*http.Request) []string
	}{
		{"POST /folder", pathArgs("folder")},
		{"DELETE /file", pathArgs("delete")},
		{"GET /git/diff", pathArgs("git-diff")},
		{"GET /git", func(*http.Request) []string { return []string{"git"} }},
		{"GET /names", func(r *http.Request) []string { return []string{"names", "--query", r.URL.Query().Get("q")} }},
		{"GET /search", func(r *http.Request) []string {
			query := r.URL.Query()
			start := query.Get("path")
			if start == "" {
				start = "."
			}
			return []string{"find-text", query.Get("q"), start}
		}},
	} {
		method, suffix, _ := strings.Cut(route.pattern, " ")
		mux.HandleFunc(method+" /api/workspaces/{id}"+suffix, s.protected(func(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
			s.fileOperation(w, r, owner, route.args(r)...)
		}))
	}
	mux.HandleFunc("POST /api/workspaces/{id}/move", s.protected(s.moveFile))
	mux.HandleFunc("PUT /api/workspaces/{id}/upload", s.protected(s.upload))
	mux.HandleFunc("GET /api/workspaces/{id}/download", s.protected(s.download))
}

func pathArgs(action string) func(*http.Request) []string {
	return func(r *http.Request) []string { return []string{action, r.URL.Query().Get("path")} }
}

func (s *server) moveFile(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	var move struct{ From, To string }
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&move); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, http.StatusUnprocessableEntity, "Enter the source and destination paths.")
		return
	}
	s.fileOperation(w, r, owner, "move", move.From, move.To)
}

func acquireFileSlot(w http.ResponseWriter, slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		writeError(w, http.StatusTooManyRequests, "The file service is busy. Try again in a moment.")
		return false
	}
}

func (s *server) fileOperation(w http.ResponseWriter, r *http.Request, owner string, args ...string) {
	if message := validateFileArgs(args); message != "" {
		writeError(w, http.StatusUnprocessableEntity, message)
		return
	}
	if !acquireFileSlot(w, s.fileStreams) {
		return
	}
	defer func() { <-s.fileStreams }()
	result, err := s.files.fileJSON(r.Context(), owner, r.PathValue("id"), nil, args...)
	var envelope fileops.Result
	if err == nil {
		err = json.Unmarshal(result, &envelope)
	}
	if err == nil && envelope.Error != "" {
		writeFileFeatureError(w, envelope.Error)
		return
	}
	s.reply(w, result, err, http.StatusOK)
}

func validateFileArgs(args []string) string {
	const invalidPath = "Enter a path inside the workspace."
	switch args[0] {
	case "folder", "delete", "git-diff":
		if !fileops.ValidPath(args[1]) || args[1] == "." {
			return invalidPath
		}
	case "move":
		if !fileops.ValidPath(args[1]) || !fileops.ValidPath(args[2]) || args[1] == "." || args[2] == "." {
			return invalidPath
		}
	case "find-text", "names":
		query := args[1]
		if args[0] == "names" {
			query = args[2]
		}
		if len(query) > 4096 || !utf8.ValidString(query) || strings.ContainsRune(query, 0) {
			return "Enter a valid search string."
		}
		if args[0] == "find-text" && (query == "" || !fileops.ValidPath(args[2])) {
			return "Enter a search string and a path inside the workspace."
		}
	}
	return ""
}

func writeFileFeatureError(w http.ResponseWriter, message string) {
	if message == "Unknown file operation." {
		message = "Restart this workspace to use this feature."
	}
	writeError(w, http.StatusUnprocessableEntity, message)
}

func (s *server) upload(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	if r.ContentLength < 0 || (r.ContentLength == 0 && r.Header.Get("Content-Length") == "") {
		writeError(w, http.StatusLengthRequired, "Include the upload size in Content-Length.")
		return
	}
	if r.ContentLength > fileops.MaxUploadSize {
		writeError(w, http.StatusRequestEntityTooLarge, "Upload a file up to 32 MB.")
		return
	}
	query := r.URL.Query()
	name := query.Get("path")
	if !fileops.ValidPath(name) || name == "." {
		writeError(w, http.StatusUnprocessableEntity, "Enter a path inside the workspace.")
		return
	}
	if !acquireFileSlot(w, s.uploads) {
		return
	}
	defer func() { <-s.uploads }()
	// Closing a server request body may wait for a network read to finish.
	// Use a read deadline as well as cancelling the pod stream.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(fileTransferTimeout))
	_ = controller.EnableFullDuplex()
	replace := ""
	if query.Get("replace") == "1" {
		replace = "1"
	}
	result, err := s.files.uploadFile(r.Context(), owner, r.PathValue("id"), name, replace, r.ContentLength, r.Body)
	if err == nil && result.Error != "" {
		writeFileFeatureError(w, result.Error)
		return
	}
	s.reply(w, result, err, http.StatusOK)
}

func (s *server) download(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	name := r.URL.Query().Get("path")
	if !fileops.ValidPath(name) {
		writeError(w, http.StatusUnprocessableEntity, "Enter a path inside the workspace.")
		return
	}
	if !acquireFileSlot(w, s.downloads) {
		return
	}
	defer func() { <-s.downloads }()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(fileTransferTimeout))
	reader, closeStream := s.files.downloadFile(r.Context(), owner, r.PathValue("id"), name)
	defer closeStream()
	line, err := reader.ReadSlice('\n')
	var header fileops.DownloadHeader
	if err == nil {
		err = json.Unmarshal(line, &header)
	}
	if err != nil {
		s.reply(w, nil, err, http.StatusOK)
		return
	}
	if header.Error != "" {
		writeFileFeatureError(w, header.Error)
		return
	}
	if header.Size > fileops.MaxDownloadSize {
		writeFileFeatureError(w, "Download a file or folder up to 200 MB.")
		return
	}
	if header.Name == "" || header.Size < 0 {
		s.reply(w, nil, errors.New("invalid workspace download header"), http.StatusOK)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": header.Name})
	if disposition == "" {
		s.reply(w, nil, errors.New("could not encode workspace download filename"), http.StatusOK)
		return
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Type", downloadContentType(header))
	w.Header().Set("Content-Length", strconv.FormatInt(header.Size, 10))
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, reader, header.Size)
}

func downloadContentType(header fileops.DownloadHeader) string {
	if !header.Dir {
		switch strings.ToLower(path.Ext(header.Name)) {
		case ".png":
			return "image/png"
		case ".jpg", ".jpeg":
			return "image/jpeg"
		case ".gif":
			return "image/gif"
		case ".webp":
			return "image/webp"
		case ".svg":
			return "image/svg+xml"
		case ".ico":
			return "image/x-icon"
		case ".avif":
			return "image/avif"
		}
	}
	return "application/octet-stream"
}
