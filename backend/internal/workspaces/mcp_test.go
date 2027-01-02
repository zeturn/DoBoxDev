package workspaces

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type toolWorkspace struct {
	workspaceRuntime
	owner string
	state string
}

func (w toolWorkspace) Get(_ context.Context, owner, id string) (Project, error) {
	if owner != w.owner || id != testWorkspace {
		return Project{}, errNotFound
	}
	return Project{ID: id, Name: "My project", State: w.state}, nil
}
func (w toolWorkspace) Open(ctx context.Context, owner, id string) (Project, error) {
	return w.Get(ctx, owner, id)
}

func withAgent(t *testing.T, a *Auth, claims map[string]any) *atomic.Int32 {
	t.Helper()
	oldClient := a.client
	a.introspectionURL = "https://issuer.test/introspect"
	count := &atomic.Int32{}
	a.client = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/introspect" {
			resp, err := oldClient.Do(r)
			if err != nil {
				t.Error("unexpected exchange failure")
				w.WriteHeader(500)
				return
			}
			defer resp.Body.Close()
			w.WriteHeader(resp.StatusCode)
			var value any
			_ = json.NewDecoder(resp.Body).Decode(&value)
			_ = json.NewEncoder(w).Encode(value)
			return
		}
		count.Add(1)
		client, secret, ok := r.BasicAuth()
		if err := r.ParseForm(); err != nil || !ok || client != "client" || secret != "secret" || r.Form.Get("token") != userAccess {
			t.Error("incorrect introspection credentials or form")
			w.WriteHeader(400)
			return
		}
		writeJSON(w, 200, claims)
	})
	return count
}

func agentClaims() map[string]any {
	return map[string]any{"active": true, "aud": []string{"other", "client"}, "sub": "owner",
		"scope": "profile workspaces.agent", "exp": time.Now().Add(10 * time.Minute).Unix(), "subject_type": "user", "token_type": "access_token"}
}

func TestMCPIntrospection(t *testing.T) {
	for _, tt := range []struct {
		name, claim string
		value       any
	}{
		{"audience", "aud", []string{"other"}}, {"scope", "scope", "workspaces.agent-extra"}, {"expired", "exp", time.Now().Add(-time.Second).Unix()},
		{"refresh", "token_type", "refresh_token"}, {"service subject", "subject_type", "app"}, {"inactive", "active", false},
		{"no subject", "sub", ""}, {"no expiry", "exp", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _ := testDoCode(t)
			claims := agentClaims()
			claims[tt.claim] = tt.value
			count := withAgent(t, d.auth, claims)
			s := &server{auth: d.auth}
			for range 2 {
				response := callHandler(http.HandlerFunc(s.mcp), "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), nil, userAccess)
				if response.Code != 401 || response.Header().Get("WWW-Authenticate") != "Bearer" {
					t.Fatal(response.Code, response.Body.String())
				}
			}
			if count.Load() != 2 {
				t.Fatal("failed introspection was cached")
			}
		})
	}
	d, _, cookie := testDoCode(t)
	claims := agentClaims()
	claims["aud"], claims["subject_type"] = "client", ""
	claims["exp"] = time.Now().Add(5 * time.Second).Unix()
	count := withAgent(t, d.auth, claims)
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	account, ok := d.auth.Account(req)
	if !ok {
		t.Fatal("browser session rejected")
	}
	identity, ok := d.auth.mcpIdentity(context.Background(), userAccess)
	if !ok || identity.owner != d.auth.owner(account) || !identity.cacheExpiry.Equal(identity.tokenExpiry) {
		t.Fatal("MCP owner or expiration differs")
	}
	if _, ok := d.auth.mcpIdentity(context.Background(), userAccess); !ok || count.Load() != 1 {
		t.Fatal("successful introspection was not cached")
	}
}

type toolReply struct {
	Error bool            `json:"isError"`
	Body  json.RawMessage `json:"structuredContent"`
	Text  []struct {
		Type, Text string
	} `json:"content"`
}

func callMCP(t *testing.T, s *server, tool, arguments string) toolReply {
	t.Helper()
	request := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments + `}}`)
	response := callHandler(http.HandlerFunc(s.mcp), "POST", "/mcp", request, nil, userAccess)
	var reply struct{ Result toolReply }
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &reply) != nil || len(reply.Result.Text) != 1 {
		t.Fatal(response.Code, response.Body.String())
	}
	if !reply.Result.Error && strings.TrimSpace(string(reply.Result.Body)) != reply.Result.Text[0].Text {
		t.Fatal("structured content differs from text")
	}
	return reply.Result
}

func TestMCPProtocolAndPreview(t *testing.T) {
	d, sandbox, cookie := testDoCode(t)
	claims := agentClaims()
	withAgent(t, d.auth, claims)
	s := &server{auth: d.auth, runtime: toolWorkspace{owner: sandbox.owner}}
	for _, version := range mcpVersions {
		payload := `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"` + version + `"}}`
		response := callHandler(http.HandlerFunc(s.mcp), "POST", "/mcp", []byte(payload), nil, userAccess)
		if response.Code != 200 || !strings.Contains(response.Body.String(), version) {
			t.Fatal(response.Code, response.Body.String())
		}
	}
	response := callHandler(http.HandlerFunc(s.mcp), "POST", "/mcp", []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), nil, userAccess)
	if response.Code != 202 {
		t.Fatal(response.Code)
	}
	if code := callHandler(http.HandlerFunc(s.mcp), "GET", "/mcp", nil, nil, userAccess).Code; code != 405 {
		t.Fatal("GET", code)
	}
	if code := callHandler(http.HandlerFunc(s.mcp), "POST", "/mcp", nil, cookie, "").Code; code != 401 {
		t.Fatal("cookie accepted", code)
	}
	request := httptest.NewRequest("POST", "/mcp", nil)
	request.Header.Set("Origin", "https://another.test")
	recorder := httptest.NewRecorder()
	s.mcp(recorder, request)
	if recorder.Code != 403 {
		t.Fatal("cross-origin access", recorder.Code)
	}
	response = callHandler(http.HandlerFunc(s.mcp), "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), nil, userAccess)
	if response.Code != 200 || response.Body.Len() > 9000 || !strings.Contains(response.Body.String(), "save_to_objectary") {
		t.Fatal("invalid tools list", response.Code, response.Body.Len())
	}
	result := callMCP(t, s, "preview_action", `{"tool":"delete_workspace","arguments":{"id":"`+testWorkspace+`"}}`)
	if result.Error || !strings.Contains(string(result.Body), "My project") || !strings.Contains(string(result.Body), "永久删除") {
		t.Fatal(result)
	}
	for _, arguments := range []string{
		`{"tool":"delete_workspace","arguments":{"id":"` + testWorkspace + `","extra":true}}`,
		`{"tool":"delete_workspace","arguments":{"id":"` + strings.Repeat("f", 32) + `"}}`,
		`{"tool":"list_workspaces","arguments":{}}`,
	} {
		if result := callMCP(t, s, "preview_action", arguments); !result.Error {
			t.Fatal("invalid preview accepted", arguments)
		}
	}
}

func TestMCPTaskUsesBearerAndShortensRuntime(t *testing.T) {
	d, sandbox, _ := testDoCode(t)
	claims := agentClaims()
	withAgent(t, d.auth, claims)
	var created atomic.Bool
	var finished atomic.Bool
	var task taskInput
	var grant string
	d.serviceHTTP = testHTTP(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("owner") != sandbox.owner || r.URL.Query().Get("workspace_id") != testWorkspace {
			t.Error("unexpected DoCode owner or workspace")
			w.WriteHeader(404)
			return
		}
		if r.Method == "POST" {
			var input struct {
				taskInput
				Grant   string `json:"grant"`
				Seconds int    `json:"max_runtime_seconds"`
			}
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.Seconds < 465 || input.Seconds > 480 || input.Model != "selected" {
				t.Error("incorrect shortened duration or model")
			}
			task, grant = input.taskInput, input.Grant
			created.Store(true)
			writeJSON(w, 202, taskView{taskInput: task, Status: "queued"})
			return
		}
		if !created.Load() {
			w.WriteHeader(404)
			return
		}
		status := "running"
		if finished.Load() {
			status = "succeeded"
		}
		diff := strings.Repeat("界", 12001)
		details := taskDetail{Task: taskView{taskInput: task, Status: status, Diff: &diff}}
		for i := range 20 {
			details.Events = append(details.Events, taskEvent{Index: i})
		}
		writeJSON(w, 200, details)
	})
	s := &server{auth: d.auth, docode: d, runtime: toolWorkspace{owner: sandbox.owner, state: "running"}}
	args := `{"workspace_id":"` + testWorkspace + `","instruction":"Inspect this workspace"}`
	if result := callMCP(t, s, "start_task", args); result.Error || !created.Load() || !strings.Contains(string(result.Body), task.ID) {
		t.Fatal(result)
	}
	defer d.revoke(sandbox.owner, testWorkspace, task.ID)
	model := callHandler(d.InternalHandler(), "GET", "/internal/model/v1/models", nil, nil, grant)
	if model.Code != 200 {
		t.Fatal(model.Code, model.Body.String())
	}
	timer := time.AfterFunc(100*time.Millisecond, func() { finished.Store(true) })
	defer timer.Stop()
	result := callMCP(t, s, "get_task", `{"workspace_id":"`+testWorkspace+`","task_id":"`+task.ID+`","wait_seconds":20}`)
	var got taskDetail
	if result.Error || json.Unmarshal(result.Body, &got) != nil || got.Task.Status != "succeeded" ||
		got.Task.Diff == nil || *got.Task.Diff != strings.Repeat("界", 12000) || !got.Task.DiffTruncated || len(got.Events) != 10 || got.Events[0].Index != 10 {
		t.Fatal("unexpected task result")
	}
	short := bearerSource{accessToken{userAccess, time.Now().Add(6 * time.Minute)}}
	_, err := d.start(context.Background(), short, sandbox.owner, testWorkspace, taskInput{ID: testTask, Instruction: "Test"}, true)
	if err == nil || !strings.Contains(err.Error(), "five minutes") {
		t.Fatal("short token accepted", err)
	}
}

func TestMCPReadChatBudget(t *testing.T) {
	chat := strings.Repeat("a", 32)
	var tasks []taskView
	for i, created := range []string{"2026-01-01", "2026-01-02", "2026-01-03"} {
		diff := "private full diff"
		tasks = append(tasks, taskView{taskInput: taskInput{ChatID: chat, Instruction: created + strings.Repeat("界", 7600)},
			Created: created, Status: "succeeded", Diff: &diff, Files: nil})
		if i == 2 {
			summary := strings.Repeat("summary ", 500)
			tasks[i].Summary = &summary
		}
	}
	view, err := mcpChat(chat, tasks)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(view)
	if err != nil || len([]rune(string(data))) > 20000 || !strings.Contains(string(data), "2026-01-03") ||
		strings.Contains(string(data), "2026-01-01") || strings.Contains(string(data), "private full diff") {
		t.Fatal("chat did not preserve the latest turns within its budget")
	}
}
