package workspaces

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"io"
	"k8s.io/client-go/tools/remotecommand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const testWorkspace = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const testTask = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const testGrant = "task-grant"
const userAccess = "private-user-access"
const modelAccess = "private-model-access"
const serviceAccess = "private-service-access"

type localTransport func(*http.Request) (*http.Response, error)

func (f localTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testHTTP(handler http.HandlerFunc) *http.Client {
	return &http.Client{Transport: localTransport(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler(recorder, r)
		return recorder.Result(), nil
	})}
}

type testSandbox struct {
	owner string
	uid   atomic.Value
	exec  func([]string, io.Reader, bool) []byte
}

func (s *testSandbox) owned(_ context.Context, owner, id string) error {
	if owner != s.owner || id != testWorkspace {
		return errNotFound
	}
	return nil
}

func (s *testSandbox) readyPod(ctx context.Context, owner, id string) (*core.Pod, error) {
	if err := s.owned(ctx, owner, id); err != nil {
		return nil, err
	}
	return &core.Pod{ObjectMeta: meta.ObjectMeta{UID: types.UID(s.uid.Load().(string))}}, nil
}

func (s *testSandbox) taskExec(_ context.Context, _ *core.Pod, args []string, in io.Reader, stay bool) ([]byte, error) {
	if s.exec != nil {
		return s.exec(args, in, stay), nil
	}
	return []byte("{}"), nil
}

func testDoCode(t *testing.T) (*DoCode, *testSandbox, *http.Cookie) {
	t.Helper()
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour)
	auth := &Auth{issuer: "https://issuer.test", origin: "https://workspaces.test", cookies: key,
		oauth:    oauth2.Config{ClientID: "client", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: "http://issuer.test/token"}},
		sessions: map[string]*session{"session": {token: accessToken{userAccess, expiry}, expires: expiry}}}
	account := Account{Subject: "owner", SessionID: "session", Expires: expiry}
	cookie := httptest.NewRecorder()
	if err := auth.save(cookie, sessionCookie, account, expiry); err != nil {
		t.Fatal(err)
	}
	sandbox := &testSandbox{owner: auth.owner(account)}
	sandbox.uid.Store("pod-uid")
	d, err := newDoCode(DoCodeConfig{URL: "http://docode.test", ServiceToken: serviceAccess, ModelURL: "http://model.test/v1",
		ModelResource: "APICred", ConnectURL: "https://connect.test"}, auth, sandbox)
	if err != nil {
		t.Fatal(err)
	}
	auth.client = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		client, secret, ok := r.BasicAuth()
		if err := r.ParseForm(); err != nil || !ok || client != "client" || secret != "secret" || r.Form.Get("subject_token") != userAccess ||
			r.Form.Get("scope") != "llm" || r.Form.Get("resource") != "APICred" ||
			r.Form.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:access_token" ||
			r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:token-exchange" {
			t.Errorf("invalid exchange request")
			w.WriteHeader(400)
			return
		}
		writeJSON(w, 200, map[string]any{"access_token": modelAccess, "expires_in": 600})
	})
	d.modelHTTP = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+modelAccess {
			t.Error("invalid upstream authorization")
		}
		w.Header().Set("Set-Cookie", "private")
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `[{"slug":"selected","display_name":"Selected","enabled":true},{"slug":"skip","enabled":false}]`)
		} else {
			w.WriteHeader(402)
			_, _ = io.WriteString(w, `{"error":"insufficient_balance"}`)
		}
	})
	return d, sandbox, cookie.Result().Cookies()[0]
}

func callHandler(handler http.Handler, method, path string, body []byte, cookie *http.Cookie, grant string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.Header.Set("Origin", "https://workspaces.test")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if grant != "" {
		r.Header.Set("Authorization", "Bearer "+grant)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func registerTestGrant(t *testing.T, d *DoCode, owner string, expiry time.Time) *activeTask {
	t.Helper()
	ctx, cancel := context.WithDeadline(context.Background(), expiry)
	t.Cleanup(cancel)
	task := &activeTask{id: testTask, owner: owner, workspace: testWorkspace, model: "selected", source: sessionSource{d.auth, "session"}, uid: "pod-uid",
		hash: sha256.Sum256([]byte(testGrant)), ctx: ctx, cancel: cancel}
	d.active[testTask] = task
	return task
}

func TestDoCodeGrantAndModelProxy(t *testing.T) {
	d, sandbox, cookie := testDoCode(t)
	task := registerTestGrant(t, d, sandbox.owner, time.Now().Add(time.Minute))
	handler := d.InternalHandler()
	chat := "/internal/model/v1/chat/completions"
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"model":"wrong"}`, 400},
		{`{"model":"selected","stream":true}`, 400},
		{`{"model":"selected","stream":false}`, 402},
	} {
		w := callHandler(handler, "POST", chat, []byte(tc.body), nil, testGrant)
		if w.Code != tc.code || w.Header().Get("Set-Cookie") != "" || (w.Code == 402 && w.Body.String() != `{"error":"insufficient_balance"}`) {
			t.Fatalf("model reply: %d %s", w.Code, w.Body.String())
		}
	}
	public := HandlerWithDoCode(d.auth, nil, t.TempDir(), Products{}, d)
	for _, endpoint := range []string{chat, "/api/projects/" + testWorkspace + "/exec", "/internal/task/finished"} {
		if w := callHandler(public, "POST", endpoint, nil, cookie, testGrant); w.Code != 404 {
			t.Fatalf("internal endpoint exposed: %s %d", endpoint, w.Code)
		}
	}
	sandbox.uid.Store("replacement")
	if w := callHandler(handler, "POST", chat, nil, nil, testGrant); w.Code != 409 {
		t.Fatalf("replacement: %d", w.Code)
	}
	sandbox.uid.Store("pod-uid")
	d.remove(task)
	if w := callHandler(handler, "POST", chat, nil, nil, testGrant); w.Code != 401 {
		t.Fatalf("revoked grant: %d", w.Code)
	}
	registerTestGrant(t, d, sandbox.owner, time.Now().Add(-time.Second))
	if w := callHandler(handler, "POST", chat, nil, nil, testGrant); w.Code != 401 {
		t.Fatalf("expired grant: %d", w.Code)
	}
}

func TestDoCodeModelStates(t *testing.T) {
	for _, tc := range []struct {
		state                string
		short                bool
		exchangeStatus       int
		exchangeBody, models string
	}{
		{state: "sign_in", short: true},
		{state: "connect", exchangeStatus: 403, exchangeBody: `{"error_description":"user_not_authorized_for_target_app"}`},
		{state: "unavailable", exchangeStatus: 500, exchangeBody: `{"error":"no"}`},
		{state: "no_models", models: `[{"slug":"hidden","enabled":false}]`},
		{state: "ready", models: `[{"id":"uuid","slug":"preferred","display_name":"Preferred"},{"name":"fallback"}]`},
	} {
		t.Run(tc.state, func(t *testing.T) {
			d, _, cookie := testDoCode(t)
			if tc.short {
				d.auth.sessions["session"].token.expires = time.Now().Add(time.Minute)
			}
			if tc.exchangeStatus != 0 {
				d.auth.client = testHTTP(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.exchangeStatus)
					_, _ = io.WriteString(w, tc.exchangeBody)
				})
			}
			d.modelHTTP = testHTTP(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.models) })
			w := callHandler(HandlerWithDoCode(d.auth, nil, t.TempDir(), Products{}, d), "GET", "/api/docode", nil, cookie, "")
			var state modelState
			if err := json.Unmarshal(w.Body.Bytes(), &state); w.Code != 200 || err != nil || state.State != tc.state {
				t.Fatalf("model state: %d %s", w.Code, w.Body.String())
			}
			if tc.state == "connect" && state.ConnectURL != d.config.ConnectURL {
				t.Fatal("missing connect URL")
			}
			if tc.state == "ready" && (len(state.Models) != 2 || state.Models[0].ID != "preferred" || state.Models[1].ID != "fallback") {
				t.Fatal(state.Models)
			}
			for _, secret := range []string{userAccess, modelAccess, serviceAccess, testGrant} {
				if strings.Contains(w.Body.String(), secret) || strings.Contains(cookie.Value, secret) {
					t.Fatal("credential exposed")
				}
			}
		})
	}
}

func TestDoCodeChats(t *testing.T) {
	d, sandbox, cookie := testDoCode(t)
	chat := strings.Repeat("c", 32)
	var chatID atomic.Value
	d.serviceHTTP = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("owner") != sandbox.owner || query.Get("workspace_id") != testWorkspace {
			t.Error("missing scope")
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/chats":
			writeJSON(w, 200, []map[string]any{{"id": chat, "title": "First question", "turns": 2, "status": "succeeded", "updated_at": "now", "owner": sandbox.owner}})
		case r.Method == "GET" && r.URL.Path == "/tasks":
			if query.Get("chat_id") != chat {
				t.Errorf("chat: %q", query.Get("chat_id"))
			}
			rows := make([]map[string]any, 30)
			for index := range rows {
				rows[index] = map[string]any{"id": testTask, "chat_id": chat, "status": "succeeded"}
			}
			writeJSON(w, 200, rows)
		case r.Method == "POST":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			chatID.Store(payload["chat_id"])
			payload["status"] = "queued"
			writeJSON(w, 202, payload)
		default:
			w.WriteHeader(404)
		}
	})
	handler := HandlerWithDoCode(d.auth, nil, t.TempDir(), Products{}, d)
	base := "/api/workspaces/" + testWorkspace
	w := callHandler(handler, "GET", base+"/chats", nil, cookie, "")
	var chats []chatView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &chats) != nil || len(chats) != 1 || chats[0].Turns != 2 || strings.Contains(w.Body.String(), "owner") {
		t.Fatalf("chats: %d %s", w.Code, w.Body)
	}
	w = callHandler(handler, "GET", base+"/tasks?chat="+chat, nil, cookie, "")
	var tasks []taskView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &tasks) != nil || len(tasks) != 30 || tasks[0].ChatID != chat {
		t.Fatalf("turns: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{base + "/tasks?chat=../x", "/api/workspaces/" + strings.Repeat("f", 32) + "/chats"} {
		if w := callHandler(handler, "GET", path, nil, cookie, ""); w.Code != 404 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	body, _ := json.Marshal(taskInput{ID: testTask, ChatID: "wrong", Model: "selected", Instruction: "Go on"})
	if w := callHandler(handler, "POST", base+"/tasks", body, cookie, ""); w.Code != 400 {
		t.Fatalf("invalid chat: %d", w.Code)
	}
	body, _ = json.Marshal(taskInput{ID: testTask, ChatID: chat, Model: "selected", Instruction: "Go on"})
	if w := callHandler(handler, "POST", base+"/tasks", body, cookie, ""); w.Code != 202 || chatID.Load() != chat {
		t.Fatalf("follow-up: %d, chat %v", w.Code, chatID.Load())
	}
}

func TestDoCodeTaskAdmissionAndOwnership(t *testing.T) {
	d, sandbox, cookie := testDoCode(t)
	var posts atomic.Int32
	d.serviceHTTP = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+serviceAccess || r.URL.Query().Get("owner") != sandbox.owner || r.URL.Query().Get("workspace_id") != testWorkspace {
			t.Error("missing task scope or service authorization")
		}
		if r.Method != "POST" {
			w.WriteHeader(404)
			return
		}
		posts.Add(1)
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["owner"] != sandbox.owner || payload["workspace_id"] != testWorkspace || payload["grant"] == "" {
			t.Error("missing scoped task request")
		}
		payload["status"] = "queued"
		writeJSON(w, 202, payload)
	})
	handler := HandlerWithDoCode(d.auth, nil, t.TempDir(), Products{}, d)
	for _, route := range []string{"/api/workspaces/" + strings.Repeat("f", 32) + "/tasks", "/api/workspaces/" + testWorkspace + "/tasks/" + testTask} {
		if w := callHandler(handler, "GET", route, nil, cookie, ""); w.Code != 404 {
			t.Fatalf("%s: %d", route, w.Code)
		}
	}
	path := "/api/workspaces/" + testWorkspace + "/tasks"
	codes := make(chan int, 2)
	var group sync.WaitGroup
	for _, id := range []string{testTask, strings.Repeat("c", 32)} {
		group.Go(func() {
			body, _ := json.Marshal(taskInput{ID: id, Model: "selected", Instruction: "Explain the project"})
			w := callHandler(handler, "POST", path, body, cookie, "")
			if strings.Contains(w.Body.String(), "grant") || strings.Contains(w.Body.String(), sandbox.owner) {
				t.Error("task credentials exposed")
			}
			codes <- w.Code
		})
	}
	group.Wait()
	first, second := <-codes, <-codes
	if posts.Load() != 1 || first+second != 202+409 {
		t.Fatalf("admission: %d POSTs, %d and %d", posts.Load(), first, second)
	}
}

func TestDoBoxClientRequestContract(t *testing.T) {
	dir := os.Getenv("DOCODE_SOURCE")
	if dir == "" {
		t.Skip("set DOCODE_SOURCE to a DoCode checkout")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	check := exec.Command(python, "-c", "import httpx")
	check.Dir = dir
	check.Env = append(os.Environ(), "PYTHONPATH=src"+string(os.PathListSeparator)+".pydeps", "PYTHONDONTWRITEBYTECODE=1")
	if err := check.Run(); err != nil {
		t.Skip("the local Python httpx dependency is unavailable")
	}
	script := `
import asyncio, json, httpx
from docode.dobox.client import DoBoxClient

async def main():
    cls = httpx.AsyncClient
    def capture(req):
        print(json.dumps([req.method, req.url.raw_path.decode(), req.content.decode()]))
        return httpx.Response(200, json={"id":1})
    httpx.AsyncClient = lambda **kw: cls(transport=httpx.MockTransport(capture), **kw)
    c = DoBoxClient("http://controller.test", "task-grant")
    w = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    s = (await c.create_agent_session(w, "docode")).session_id
    await c.run_command(w, ["sh", "-c", "pwd"], cwd="/workspace/sub", timeout_sec=550, output_limit=99, agent_session_id=s)
    await c.read_file(w, "/workspace/sub/item", agent_session_id=s)
    await c.write_file(w, "/workspace/sub/item", "hi", agent_session_id=s)
    await c.list_files(w, "sub", agent_session_id=s)
    await c.search(w, "needle", "sub", agent_session_id=s)
    await c.git_status(w, agent_session_id=s)
    await c.git_diff_result(w, agent_session_id=s)

asyncio.run(main())
`
	cmd := exec.Command(python, "-c", script)
	cmd.Dir, cmd.Env = dir, check.Env
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("DoBox client: %v: %s", err, data)
	}
	d, sandbox, _ := testDoCode(t)
	registerTestGrant(t, d, sandbox.owner, time.Now().Add(time.Minute))
	var operations []string
	sandbox.exec = func(args []string, input io.Reader, keep bool) []byte {
		operations = append(operations, strings.Join(args, " "))
		switch args[0] {
		case "run":
			var command struct {
				Command []string
				Cwd     string
				Timeout int `json:"timeout_sec"`
				Limit   int `json:"output_limit"`
			}
			if err := json.NewDecoder(input).Decode(&command); err != nil || !keep || command.Cwd != "sub" || command.Timeout != 300 || command.Limit != 99 || strings.Join(command.Command, " ") != "sh -c pwd" {
				t.Errorf("invalid command payload: %+v", command)
			}
			return []byte(`{"output":"pwd","exit_code":0}`)
		case "upsert":
			body, _ := io.ReadAll(input)
			if string(body) != "hi" || keep {
				t.Error("invalid file write")
			}
		case "read":
			return []byte(`{"content":"hi"}`)
		case "list":
			return []byte(`{"entries":[{"name":"item","dir":false}]}`)
		case "changes":
			return []byte(`{"files":[{"path":"sub/item","status":"A"}],"diff":"file patch","truncated":false}`)
		}
		return []byte("{}")
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var request [3]string
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		w := callHandler(d.InternalHandler(), request[0], request[1], []byte(request[2]), nil, testGrant)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", request[1], w.Code, w.Body.String())
		}
		if strings.Contains(request[1], "/git/status") && !strings.Contains(w.Body.String(), "?? sub/item") {
			t.Fatal(w.Body.String())
		}
	}
	expected := []string{"run", "read sub/item", "upsert sub/item", "list sub", "search needle sub", "changes " + testTask, "changes " + testTask}
	if strings.Join(operations, "\n") != strings.Join(expected, "\n") {
		t.Fatal(operations)
	}
}

func TestSessionTokenRenewal(t *testing.T) {
	d, _, _ := testDoCode(t)
	saved := d.auth.sessions["session"]
	saved.refresh, saved.expires = "refresh-1", time.Now().Add(8*time.Hour)
	saved.token.expires = time.Now().Add(10 * time.Minute)
	var calls atomic.Int32
	status := http.StatusOK
	d.auth.client = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-1" {
			t.Errorf("a refresh token was used twice: %s", r.Form.Get("refresh_token"))
		}
		calls.Add(1)
		if status != http.StatusOK {
			writeJSON(w, status, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, 200, map[string]any{"access_token": "renewed", "refresh_token": "refresh-2", "token_type": "Bearer", "expires_in": 3600})
	})
	d.auth.oauth.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	left, cancel := context.WithCancel(context.Background())
	cancel()
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if token := d.auth.sessionToken(left, "session", d.lifetime()); token.value != "renewed" {
				t.Errorf("token: %q", token.value)
			}
		})
	}
	group.Wait()
	if calls.Load() != 1 || saved.refresh != "refresh-2" {
		t.Fatalf("refreshed %d times", calls.Load())
	}
	for _, failure := range []struct {
		status int
		kept   string
	}{{503, "refresh-1"}, {400, ""}} {
		status, saved.refresh = failure.status, "refresh-1"
		saved.token.expires = time.Now().Add(10 * time.Minute)
		if token := d.auth.sessionToken(context.Background(), "session", d.lifetime()); token.value != "renewed" || saved.refresh != failure.kept {
			t.Fatalf("after %d: %q %q", failure.status, token.value, saved.refresh)
		}
	}
	saved.token.expires = time.Now().Add(-time.Second)
	if token := d.auth.sessionToken(context.Background(), "session", time.Minute); token.value != "" {
		t.Fatal("expired token returned")
	}
}

func TestDoCodeCancelKeepsGrantUntilRecorded(t *testing.T) {
	d, sandbox, cookie := testDoCode(t)
	task := registerTestGrant(t, d, sandbox.owner, time.Now().Add(time.Minute))
	task.dispatched = make(chan struct{})
	close(task.dispatched)
	d.serviceHTTP = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		if w := callHandler(d.InternalHandler(), "GET", "/api/projects/"+testWorkspace+"/git/diff", nil, nil, testGrant); w.Code != 200 {
			t.Errorf("changes during cancel: %d", w.Code)
		}
		writeJSON(w, 200, map[string]any{"task": map[string]any{"id": testTask, "status": "stopped", "changed_files": []map[string]string{{"path": "a", "status": "M"}}}, "events": []any{}})
	})
	w := callHandler(HandlerWithDoCode(d.auth, nil, t.TempDir(), Products{}, d), "POST", "/api/workspaces/"+testWorkspace+"/tasks/"+testTask+"/cancel", nil, cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"path":"a"`) {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	if w := callHandler(d.InternalHandler(), "GET", "/api/projects/"+testWorkspace+"/git/diff", nil, nil, testGrant); w.Code != 401 {
		t.Fatalf("grant after cancel: %d", w.Code)
	}
}

func TestBoundedBufferLimitsCopies(t *testing.T) {
	buffer := boundedBuffer{limit: 10}
	if _, err := io.Copy(&buffer, strings.NewReader(strings.Repeat("x", 100))); err == nil || len(buffer.Bytes()) > 10 {
		t.Fatalf("kept %d bytes, %v", len(buffer.Bytes()), err)
	}
}

// commandExecutor behaves like dobox-files run: it needs the request line at
// once and stops when stdin ends.
type commandExecutor struct{ remotecommand.Executor }

func (commandExecutor) StreamWithContext(ctx context.Context, options remotecommand.StreamOptions) error {
	stdin := bufio.NewReader(options.Stdin)
	line, err := stdin.ReadString('\n')
	if err != nil {
		return err
	}
	if line == "wait\n" {
		_, _ = io.Copy(io.Discard, stdin)
		line = "stopped"
	}
	_, err = io.WriteString(options.Stdout, line)
	return err
}

func TestTaskCommandReceivesRequestAndStop(t *testing.T) {
	for range 50 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		start := time.Now()
		out, err := streamTask(ctx, commandExecutor{}, strings.NewReader("run\n"), true)
		cancel()
		if err != nil || string(out) != "run\n" || time.Since(start) > 2*time.Second {
			t.Fatalf("request not delivered: %q %v after %s", out, err, time.Since(start))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if out, err := streamTask(ctx, commandExecutor{}, strings.NewReader("wait\n"), true); err != nil || string(out) != "stopped" {
		t.Fatalf("cancelled command did not stop cleanly: %q %v", out, err)
	}
}
