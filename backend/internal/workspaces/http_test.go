package workspaces

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"docode/internal/workspaces/fileops"

	"k8s.io/client-go/rest"
)

func TestWorkspaceMutationsRequireSessionAndOrigin(t *testing.T) {
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	auth := &Auth{origin: "https://workspaces.test", issuer: "https://auth.test", cookies: key}
	server := Handler(auth, nil, t.TempDir())
	unauthenticated := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reply := httptest.NewRecorder()
	server.ServeHTTP(reply, unauthenticated)
	if reply.Code != http.StatusUnauthorized {
		t.Fatalf("expected authentication, got %d", reply.Code)
	}
	expires := time.Now().Add(time.Minute)
	login := httptest.NewRecorder()
	if err := auth.save(login, sessionCookie, Account{Subject: "test-user", Expires: expires}, expires); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path, upgrade string }{
		{method: "POST", path: "/api/workspaces"},
		{method: "GET", path: "/api/workspaces/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/terminal", upgrade: "websocket"},
	} {
		request := httptest.NewRequest(route.method, route.path, nil)
		request.AddCookie(login.Result().Cookies()[0])
		request.Header.Set("Origin", "https://another.test")
		request.Header.Set("Upgrade", route.upgrade)
		reply := httptest.NewRecorder()
		server.ServeHTTP(reply, request)
		if reply.Code != http.StatusForbidden {
			t.Errorf("foreign origin %s returned %d", route.path, reply.Code)
		}
	}
}

const workspaceFileBase = "/api/workspaces/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func workspaceFileSession(t *testing.T) (*Auth, *http.Cookie) {
	t.Helper()
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	auth := &Auth{origin: "https://workspaces.test", issuer: "https://auth.test", cookies: key}
	expires := time.Now().Add(time.Minute)
	login := httptest.NewRecorder()
	if err := auth.save(login, sessionCookie, Account{Subject: "test-user", Expires: expires}, expires); err != nil {
		t.Fatal(err)
	}
	return auth, login.Result().Cookies()[0]
}

type testFileRuntime struct {
	command func([]string) json.RawMessage
	upload  func(string, string, int64, io.Reader) fileops.Result
	stream  func() string
	closed  func()
}

func (f testFileRuntime) fileJSON(_ context.Context, _, _ string, _ io.Reader, args ...string) (json.RawMessage, error) {
	return f.command(args), nil
}

func (f testFileRuntime) uploadFile(_ context.Context, _, _, name, replace string, length int64, body io.ReadCloser) (fileops.Result, error) {
	return f.upload(name, replace, length, body), nil
}

func (f testFileRuntime) downloadFile(_ context.Context, _, _, _ string) (*bufio.Reader, func()) {
	return bufio.NewReader(strings.NewReader(f.stream())), f.closed
}

func serveFileRequest(handler http.Handler, request *http.Request, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
	if cookie != nil {
		request.AddCookie(cookie)
	}
	request.Header.Set("Origin", origin)
	reply := httptest.NewRecorder()
	handler.ServeHTTP(reply, request)
	return reply
}

func TestWorkspaceFileRoutes(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	routes := []struct{ method, suffix, body, command string }{
		{"POST", "/folder?path=src", "", "folder|src"},
		{"POST", "/move", `{"from":"old","to":"new"}`, "move|old|new"},
		{"DELETE", "/file?path=src", "", "delete|src"},
		{"GET", "/search?q=hello", "", "find-text|hello|."},
		{"GET", "/names?q=hello", "", "names|--query|hello"},
		{"GET", "/git", "", "git"},
		{"GET", "/git/diff?path=main.go", "", "git-diff|main.go"},
		{"GET", "/download?path=main.go", "", ""},
		{"PUT", "/upload?path=main.go&replace=1", "blob", ""},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.suffix, func(t *testing.T) {
			fake := testFileRuntime{
				command: func(args []string) json.RawMessage {
					if got := strings.Join(args, "|"); got != route.command {
						t.Fatalf("command = %q, want %q", got, route.command)
					}
					return json.RawMessage(`{}`)
				},
				upload: func(name, replace string, length int64, body io.Reader) fileops.Result {
					data, err := io.ReadAll(body)
					if err != nil || string(data) != "blob" || name != "main.go" || replace != "1" || length != 4 {
						t.Fatalf("upload name=%q replace=%q length=%d body=%q err=%v", name, replace, length, data, err)
					}
					return fileops.Result{}
				},
				stream: func() string { return "{\"name\":\"main.go\",\"size\":0}\n" },
				closed: func() {},
			}
			handler := handlerWithFiles(auth, nil, t.TempDir(), Products{}, nil, fake)
			request := func() *http.Request {
				return httptest.NewRequest(route.method, workspaceFileBase+route.suffix, strings.NewReader(route.body))
			}
			if reply := serveFileRequest(handler, request(), nil, auth.origin); reply.Code != 401 {
				t.Fatalf("signed-out status = %d", reply.Code)
			}
			if route.method != http.MethodGet {
				if reply := serveFileRequest(handler, request(), cookie, "https://foreign.test"); reply.Code != 403 {
					t.Fatalf("foreign Origin status = %d", reply.Code)
				}
			}
			if reply := serveFileRequest(handler, request(), cookie, auth.origin); reply.Code != 200 {
				t.Fatalf("status = %d, body = %s", reply.Code, reply.Body)
			}
		})
	}
}

func TestWorkspaceFileRoutesRejectOtherOwner(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	kube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/persistentvolumeclaims/dobox-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
			t.Errorf("unexpected Kubernetes request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		writeJSON(w, 200, map[string]any{
			"kind": "PersistentVolumeClaim", "apiVersion": "v1",
			"metadata": map[string]any{"labels": map[string]string{
				ownerLabel: "other-owner", idLabel: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			}},
		})
	}))
	defer kube.Close()
	runtime, err := NewRuntime(RuntimeConfig{Image: "sandbox", Namespace: "workspace", MaxPerUser: 2}, &rest.Config{Host: kube.URL})
	if err != nil {
		t.Fatal(err)
	}
	handler := Handler(auth, runtime, t.TempDir())
	for _, route := range []struct{ method, suffix, body string }{
		{"GET", "/files", ""},
		{"POST", "/folder?path=src", ""},
		{"POST", "/move", `{"from":"one","to":"two"}`},
		{"DELETE", "/file?path=src", ""},
		{"GET", "/download?path=src", ""},
		{"PUT", "/upload?path=file", "content"},
		{"GET", "/search?q=hello", ""},
		{"GET", "/names", ""},
		{"GET", "/git", ""},
		{"GET", "/git/diff?path=src", ""},
	} {
		request := httptest.NewRequest(route.method, workspaceFileBase+route.suffix, strings.NewReader(route.body))
		if reply := serveFileRequest(handler, request, cookie, auth.origin); reply.Code != 404 {
			t.Errorf("%s %s status = %d, body = %s", route.method, route.suffix, reply.Code, reply.Body)
		}
	}
}

func TestWorkspaceDownloadHeaders(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	const name = "中文 图.svg"
	closed := false
	handler := handlerWithFiles(auth, nil, t.TempDir(), Products{}, nil, testFileRuntime{
		stream: func() string { return "{\"name\":\"中文 图.svg\",\"size\":5,\"dir\":false}\n<svg>" },
		closed: func() { closed = true },
	})
	request := httptest.NewRequest("GET", workspaceFileBase+"/download?path="+url.QueryEscape(name), nil)
	reply := serveFileRequest(handler, request, cookie, auth.origin)
	header := reply.Result().Header
	disposition, params, err := mime.ParseMediaType(header.Get("Content-Disposition"))
	if reply.Code != 200 || !closed || err != nil || disposition != "attachment" || params["filename"] != name ||
		header.Get("Content-Type") != "image/svg+xml" || header.Get("Content-Length") != "5" ||
		header.Get("X-Content-Type-Options") != "nosniff" || reply.Body.String() != "<svg>" {
		t.Fatalf("status=%d, header=%v, body=%q, closed=%v", reply.Code, header, reply.Body, closed)
	}
	const csp = "sandbox; default-src 'none'; style-src 'unsafe-inline'"
	if values := header.Values("Content-Security-Policy"); len(values) != 1 || values[0] != csp {
		t.Fatalf("download CSP = %v", values)
	}
	for _, item := range []struct{ extension, contentType string }{
		{"png", "image/png"}, {"JPG", "image/jpeg"}, {"gif", "image/gif"},
		{"webp", "image/webp"}, {"ico", "image/x-icon"}, {"avif", "image/avif"},
		{"html", "application/octet-stream"}, {"zip", "application/octet-stream"},
	} {
		if got := downloadContentType(fileops.DownloadHeader{Name: "file." + item.extension}); got != item.contentType {
			t.Errorf("%s content type = %q", item.extension, got)
		}
	}
}

func TestWorkspaceFileErrors(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	handler := handlerWithFiles(auth, nil, t.TempDir(), Products{}, nil, testFileRuntime{
		command: func([]string) json.RawMessage { return json.RawMessage(`{"error":"Unknown file operation."}`) },
		upload: func(string, string, int64, io.Reader) fileops.Result {
			return fileops.Result{Error: "Unknown file operation."}
		},
		stream: func() string { return "{\"error\":\"Unknown file operation.\"}\n" },
		closed: func() {},
	})
	for _, tc := range []struct {
		method, suffix, body string
		length               int64
		want                 int
		restart              bool
	}{
		{"POST", "/folder?path=src", "", 0, 422, true},
		{"POST", "/move", "bad json", 8, 422, false},
		{"DELETE", "/file?path=.", "", 0, 422, false},
		{"GET", "/search?q=hello&path=.dobox", "", 0, 422, false},
		{"GET", "/names?q=hello", "", 0, 422, true},
		{"GET", "/names", "", 0, 422, true},
		{"GET", "/download?path=src", "", 0, 422, true},
		{"GET", "/download?path=.", "", 0, 422, true},
		{"PUT", "/upload?path=src", "x", -1, 411, false},
		{"PUT", "/upload?path=src", "x", fileops.MaxUploadSize + 1, 413, false},
		{"PUT", "/upload?path=src", "x", 1, 422, true},
	} {
		request := httptest.NewRequest(tc.method, workspaceFileBase+tc.suffix, strings.NewReader(tc.body))
		request.ContentLength = tc.length
		reply := serveFileRequest(handler, request, cookie, auth.origin)
		var body fileops.Result
		if reply.Code != tc.want || json.Unmarshal(reply.Body.Bytes(), &body) != nil || body.Error == "" ||
			tc.restart != (body.Error == "Restart this workspace to use this feature.") {
			t.Errorf("%s %s status=%d body=%s", tc.method, tc.suffix, reply.Code, reply.Body)
		}
	}
}

func TestWorkspaceTransferSlotsAreIndependent(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	enteredUpload := make(chan struct{}, 5)
	enteredDownload := make(chan struct{}, 5)
	release := make(chan struct{})
	defer close(release)
	handler := handlerWithFiles(auth, nil, t.TempDir(), Products{}, nil, testFileRuntime{
		upload: func(string, string, int64, io.Reader) fileops.Result {
			enteredUpload <- struct{}{}
			<-release
			return fileops.Result{}
		},
		stream: func() string {
			enteredDownload <- struct{}{}
			<-release
			return "{\"name\":\"file\",\"size\":0}\n"
		},
		closed: func() {},
	})
	for _, entry := range []struct {
		method, path string
		entered      chan struct{}
	}{
		{"PUT", "/upload?path=file", enteredUpload},
		{"GET", "/download?path=file", enteredDownload},
	} {
		request := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(entry.method, workspaceFileBase+entry.path, strings.NewReader("x"))
			return serveFileRequest(handler, req, cookie, auth.origin)
		}
		for range 4 {
			go request()
			select {
			case <-entry.entered:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s transfer did not start", entry.method)
			}
		}
		fifth := make(chan *httptest.ResponseRecorder, 1)
		go func() { fifth <- request() }()
		select {
		case reply := <-fifth:
			if reply.Code != http.StatusTooManyRequests {
				t.Fatalf("%s fifth transfer status = %d", entry.method, reply.Code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s accepted a fifth parallel transfer", entry.method)
		}
	}
}

func TestAppsMenu(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	handler := handlerWithFiles(auth, nil, t.TempDir(), Products{Apps: json.RawMessage(`[{"id":"office"}]`)}, nil, testFileRuntime{})
	signedIn := serveFileRequest(handler, httptest.NewRequest("GET", "/api/account", nil), cookie, auth.origin).Body.String()
	if !strings.Contains(signedIn, `"apps":[{"id":"office"}]`) {
		t.Errorf("signed in: %s", signedIn)
	}
	reply := httptest.NewRecorder()
	handler.ServeHTTP(reply, httptest.NewRequest("GET", "/api/account", nil))
	if body := reply.Body.String(); strings.Contains(body, "apps") {
		t.Errorf("signed out: %s", body)
	}
}

func TestOfficeOrigin(t *testing.T) {
	auth, cookie := workspaceFileSession(t)
	for _, tc := range []struct{ office, frames, account string }{
		{"", "frame-src 'none';", `"authenticated":true`},
		{"https://office.test", "frame-src https://office.test;", `"office":"https://office.test"`},
	} {
		handler := handlerWithFiles(auth, nil, t.TempDir(), Products{Office: tc.office}, nil, testFileRuntime{})
		reply := serveFileRequest(handler, httptest.NewRequest("GET", "/api/account", nil), cookie, auth.origin)
		if policy := reply.Header().Get("Content-Security-Policy"); !strings.Contains(policy, tc.frames) {
			t.Errorf("office %q: policy %q", tc.office, policy)
		}
		if body := reply.Body.String(); !strings.Contains(body, tc.account) || tc.office == "" && strings.Contains(body, "office") {
			t.Errorf("office %q: account %s", tc.office, body)
		}
	}
	for value, want := range map[string]bool{
		"https://office.test": true, "https://office.test:8443": true, "": false, "http://office.test": false,
		"https://office.test/": false, "https://office.test/x": false, "https://a@office.test": false,
		"https://office.test;script-src": false, "https://*.test": false, "https://office.test https://b.test": false,
	} {
		if ValidOrigin(value) != want {
			t.Errorf("ValidOrigin(%q) = %v", value, !want)
		}
	}
}
