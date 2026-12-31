package workspaces

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"docode/internal/workspaces/fileops"

	core "k8s.io/api/core/v1"
)

type DoCodeConfig struct {
	URL, ServiceToken, ModelURL, ModelResource, ConnectURL string
	MaxActive, MaxSeconds                                  int
}

type taskSandbox interface {
	owned(context.Context, string, string) error
	readyPod(context.Context, string, string) (*core.Pod, error)
	taskExec(context.Context, *core.Pod, []string, io.Reader, bool) ([]byte, error)
}

type DoCode struct {
	config                 DoCodeConfig
	auth                   *Auth
	sandbox                taskSandbox
	serviceHTTP, modelHTTP *http.Client
	mu                     sync.Mutex
	active                 map[string]*activeTask
	stopping               map[string]int
	modelsByOwner          map[string]cachedModels
}

type activeTask struct {
	id, owner, workspace, model, session string
	uid                                  string
	hash                                 [sha256.Size]byte
	ctx                                  context.Context
	cancel                               context.CancelFunc
	dispatched                           chan struct{}
	tokenMu                              sync.Mutex
	token                                accessToken
	calls                                atomic.Int32
}

func NewDoCode(cfg DoCodeConfig, auth *Auth, runtime *Runtime) (*DoCode, error) {
	return newDoCode(cfg, auth, runtime)
}

func newDoCode(cfg DoCodeConfig, auth *Auth, sandbox taskSandbox) (*DoCode, error) {
	if cfg.URL == "" && cfg.ServiceToken == "" && cfg.ModelURL == "" && cfg.ModelResource == "" {
		return nil, nil
	}
	if cfg.URL == "" || cfg.ServiceToken == "" || cfg.ModelURL == "" || cfg.ModelResource == "" {
		return nil, errors.New("Configure WORKSPACES_DOCODE_URL, WORKSPACES_DOCODE_TOKEN, WORKSPACES_MODEL_URL and WORKSPACES_MODEL_RESOURCE together.")
	}
	for _, raw := range []string{cfg.URL, cfg.ModelURL} {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("DoCode and model service URLs must be HTTP endpoints.")
		}
	}
	if cfg.MaxActive == 0 {
		cfg.MaxActive = 3
	}
	if cfg.MaxSeconds == 0 {
		cfg.MaxSeconds = 1200
	}
	if cfg.MaxActive < 1 || cfg.MaxSeconds < 1 || cfg.MaxSeconds > 86400 {
		return nil, errors.New("Invalid DoCode task limits.")
	}
	cfg.URL, cfg.ModelURL = strings.TrimRight(cfg.URL, "/"), strings.TrimRight(cfg.ModelURL, "/")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := func(seconds int) *http.Client {
		return &http.Client{Transport: transport, Timeout: time.Duration(seconds) * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &DoCode{config: cfg, auth: auth, sandbox: sandbox, serviceHTTP: client(10), modelHTTP: client(150),
		active: make(map[string]*activeTask), stopping: make(map[string]int), modelsByOwner: make(map[string]cachedModels)}, nil
}

func (d *DoCode) lifetime() time.Duration {
	return time.Duration(d.config.MaxSeconds+120) * time.Second
}

func (d *DoCode) request(ctx context.Context, client *http.Client, method, endpoint, token string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return client.Do(req)
}

type taskInput struct {
	ID          string `json:"id"`
	ChatID      string `json:"chat_id,omitempty"`
	Instruction string `json:"instruction"`
	Model       string `json:"model"`
}

type taskView struct {
	taskInput
	Status        string                `json:"status"`
	Summary       *string               `json:"summary"`
	Error         *string               `json:"error"`
	Created       string                `json:"created_at"`
	Completed     *string               `json:"completed_at"`
	Files         []fileops.ChangedFile `json:"changed_files"`
	Diff          *string               `json:"diff,omitempty"`
	DiffTruncated bool                  `json:"diff_truncated"`
	Verified      bool                  `json:"verified"`
	Checks        *json.RawMessage      `json:"checks,omitempty"`
}

type chatView struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Turns   int    `json:"turns"`
	Status  string `json:"status"`
	Updated string `json:"updated_at"`
}

type taskEvent struct {
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	ExitCode *int   `json:"exit_code"`
	At       string `json:"at"`
}

type taskDetail struct {
	Task   taskView    `json:"task"`
	Events []taskEvent `json:"events"`
}

func (d *DoCode) service(ctx context.Context, method, path, owner, workspace, after string, payload any, result any) int {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	return d.serviceQuery(ctx, method, path, owner, workspace, query, payload, result)
}

func (d *DoCode) serviceQuery(ctx context.Context, method, path, owner, workspace string, query url.Values, payload any, result any) int {
	query.Set("owner", owner)
	query.Set("workspace_id", workspace)
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	resp, err := d.request(ctx, d.serviceHTTP, method, d.config.URL+path+"?"+query.Encode(), d.config.ServiceToken, body)
	if err != nil {
		return 503
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200, 202:
		if result != nil {
			data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			if err != nil || json.Unmarshal(data, result) != nil {
				return 503
			}
		}
		return resp.StatusCode
	case 404, 409, 429:
		return resp.StatusCode
	default:
		return 503
	}
}

func taskError(w http.ResponseWriter, status int) {
	switch status {
	case 404:
		writeError(w, status, "Task not found.")
	case 409:
		writeError(w, status, "A task is already running in this workspace.")
	case 429:
		writeError(w, status, "The AI task limit has been reached. Try again when a task finishes.")
	default:
		writeError(w, 503, "The AI task service is temporarily unavailable.")
	}
}

func (s *server) registerDoCode(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/docode", s.protected(func(w http.ResponseWriter, r *http.Request, account Account, owner string) {
		state := modelState{State: "disabled", Models: []modelChoice{}}
		if s.docode != nil {
			state = s.docode.models(r.Context(), account, owner)
		}
		writeJSON(w, 200, state)
	}))
	for _, route := range []string{"GET /api/workspaces/{id}/tasks", "POST /api/workspaces/{id}/tasks",
		"GET /api/workspaces/{id}/tasks/{task}", "POST /api/workspaces/{id}/tasks/{task}/cancel"} {
		mux.HandleFunc(route, s.protected(s.tasks))
	}
	mux.HandleFunc("GET /api/workspaces/{id}/chats", s.protected(s.chats))
}

func (s *server) chats(w http.ResponseWriter, r *http.Request, _ Account, owner string) {
	d, id := s.docode, r.PathValue("id")
	if d == nil {
		taskError(w, 404)
		return
	}
	if err := d.sandbox.owned(r.Context(), owner, id); err != nil {
		s.reply(w, nil, err, 200)
		return
	}
	chats := []chatView{}
	if status := d.service(r.Context(), "GET", "/chats", owner, id, "", nil, &chats); status != 200 {
		taskError(w, status)
		return
	}
	writeJSON(w, 200, chats)
}

func (s *server) tasks(w http.ResponseWriter, r *http.Request, account Account, owner string) {
	d := s.docode
	id, task := r.PathValue("id"), r.PathValue("task")
	if d == nil || (task != "" && !fileops.TaskID.MatchString(task)) {
		taskError(w, 404)
		return
	}
	if err := d.sandbox.owned(r.Context(), owner, id); err != nil {
		s.reply(w, nil, err, 200)
		return
	}
	if task == "" && r.Method == http.MethodPost {
		s.startTask(w, r, account, owner, id)
		return
	}
	if task == "" {
		tasks, query, limit := []taskView{}, url.Values{}, 20
		if chat := r.URL.Query().Get("chat"); chat != "" {
			if !fileops.TaskID.MatchString(chat) {
				taskError(w, 404)
				return
			}
			query.Set("chat_id", chat)
			limit = 50
		}
		status := d.serviceQuery(r.Context(), "GET", "/tasks", owner, id, query, nil, &tasks)
		if status != 200 {
			taskError(w, status)
			return
		}
		for _, row := range tasks {
			d.observe(owner, id, row)
		}
		writeJSON(w, 200, tasks[:min(limit, len(tasks))])
		return
	}
	var detail taskDetail
	endpoint := "/tasks/" + task
	if r.Method == http.MethodPost {
		release := d.blockWorkspace(id)
		defer release()
		d.mu.Lock()
		running := d.active[task]
		d.mu.Unlock()
		if running != nil && running.owner == owner && running.workspace == id {
			select {
			case <-running.dispatched:
			case <-r.Context().Done():
				return
			}
		}
		defer d.revoke(owner, id, task)
		endpoint += "/cancel"
	}
	status := d.service(r.Context(), r.Method, endpoint, owner, id, r.URL.Query().Get("after"), nil, &detail)
	if status != 200 {
		taskError(w, status)
		return
	}
	d.observe(owner, id, detail.Task)
	writeJSON(w, 200, detail)
}

func (s *server) startTask(w http.ResponseWriter, r *http.Request, account Account, owner, id string) {
	d := s.docode
	var input taskInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF || !fileops.TaskID.MatchString(input.ID) ||
		(input.ChatID != "" && !fileops.TaskID.MatchString(input.ChatID)) ||
		strings.TrimSpace(input.Instruction) == "" || utf8.RuneCountInString(input.Instruction) > 8000 {
		writeError(w, 400, "Enter a task ID and an instruction between 1 and 8,000 characters.")
		return
	}
	var previous taskDetail
	existing := d.service(r.Context(), "GET", "/tasks/"+input.ID, owner, id, "", nil, &previous)
	if existing == 200 {
		d.observe(owner, id, previous.Task)
		writeJSON(w, 202, previous.Task)
		return
	}
	if existing != 404 {
		taskError(w, existing)
		return
	}
	state := d.models(r.Context(), account, owner)
	allowed := false
	for _, model := range state.Models {
		allowed = allowed || model.ID == input.Model
	}
	if state.State != "ready" || !allowed {
		writeError(w, 409, "Choose an available AI model and check your sign-in.")
		return
	}
	d.mu.Lock()
	status := 0
	var duplicate *activeTask
	for _, running := range d.active {
		if running.id == input.ID && running.owner == owner && running.workspace == id {
			duplicate = running
			break
		}
		if running.workspace == id {
			status = 409
		} else if running.owner == owner && status == 0 {
			status = 429
		}
	}
	if duplicate != nil {
		d.mu.Unlock()
		select {
		case <-duplicate.dispatched:
			code := d.service(r.Context(), "GET", "/tasks/"+input.ID, owner, id, "", nil, &previous)
			if code == 200 {
				writeJSON(w, 202, previous.Task)
			} else {
				taskError(w, code)
			}
		case <-r.Context().Done():
		}
		return
	}
	if d.stopping[id] != 0 {
		status = 409
	}
	if status == 0 && len(d.active) >= d.config.MaxActive {
		status = 429
	}
	if status == 0 && d.active[input.ID] != nil {
		status = 404
	}
	if status != 0 {
		d.mu.Unlock()
		taskError(w, status)
		return
	}
	grant := rand.Text() + rand.Text()
	taskCtx, cancel := context.WithTimeout(context.Background(), d.lifetime())
	task := &activeTask{id: input.ID, owner: owner, workspace: id, model: input.Model, session: account.SessionID,
		hash: sha256.Sum256([]byte(grant)), ctx: taskCtx, cancel: cancel, dispatched: make(chan struct{})}
	d.active[task.id] = task
	d.mu.Unlock()
	defer close(task.dispatched)
	accepted := false
	defer func() {
		if !accepted {
			d.remove(task)
		}
	}()
	ctx, done := context.WithTimeout(taskCtx, 60*time.Second)
	defer done()
	switch status := d.service(ctx, "GET", "/tasks/"+input.ID, owner, id, "", nil, &previous); status {
	case 200:
		writeJSON(w, 202, previous.Task)
		return
	case 404:
	default:
		taskError(w, status)
		return
	}
	pod, err := d.sandbox.readyPod(ctx, owner, id)
	if err != nil {
		s.reply(w, nil, err, 200)
		return
	}
	data, err := d.sandbox.taskExec(ctx, pod, []string{"snapshot", input.ID}, nil, false)
	if err != nil {
		s.reply(w, nil, err, 200)
		return
	}
	var snapshot fileops.Result
	if json.Unmarshal(data, &snapshot) != nil {
		taskError(w, 503)
		return
	}
	if snapshot.Error != "" {
		writeError(w, 422, snapshot.Error)
		return
	}
	current, err := d.sandbox.readyPod(ctx, owner, id)
	if err != nil || string(current.UID) != string(pod.UID) || ctx.Err() != nil {
		writeError(w, 409, "The workspace was stopped or replaced.")
		return
	}
	d.mu.Lock()
	if d.stopping[id] != 0 || task.ctx.Err() != nil {
		d.mu.Unlock()
		writeError(w, 409, "The workspace was stopped or replaced.")
		return
	}
	task.uid = string(pod.UID)
	d.mu.Unlock()
	var created taskView
	status = d.service(ctx, "POST", "/tasks", owner, id, "", struct {
		taskInput
		Owner     string `json:"owner"`
		Workspace string `json:"workspace_id"`
		Grant     string `json:"grant"`
		Seconds   int    `json:"max_runtime_seconds"`
	}{input, owner, id, grant, d.config.MaxSeconds}, &created)
	if status != 202 {
		taskError(w, status)
		return
	}
	accepted = true
	d.observe(owner, id, created)
	go d.monitor(task)
	writeJSON(w, 202, created)
}

func (d *DoCode) remove(task *activeTask) {
	task.cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active[task.id] == task {
		delete(d.active, task.id)
	}
}

func (d *DoCode) revoke(owner, workspace, id string) {
	d.mu.Lock()
	task := d.active[id]
	d.mu.Unlock()
	if task != nil && task.owner == owner && task.workspace == workspace {
		d.remove(task)
	}
}

func (d *DoCode) observe(owner, workspace string, task taskView) {
	switch task.Status {
	case "succeeded", "failed", "stopped":
		d.revoke(owner, workspace, task.ID)
	}
}

func (d *DoCode) monitor(task *activeTask) {
	defer d.remove(task)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-task.ctx.Done():
			return
		case <-tick.C:
			var detail taskDetail
			status := d.service(task.ctx, "GET", "/tasks/"+task.id, task.owner, task.workspace, "2147483647", nil, &detail)
			if status == 404 {
				return
			}
			if status == 200 {
				d.observe(task.owner, task.workspace, detail.Task)
			}
		}
	}
}

func (d *DoCode) blockWorkspace(workspace string) func() {
	d.mu.Lock()
	d.stopping[workspace]++
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.stopping[workspace]--
		if d.stopping[workspace] == 0 {
			delete(d.stopping, workspace)
		}
	}
}

func (d *DoCode) stopWorkspace(ctx context.Context, owner, workspace string) func() {
	release := d.blockWorkspace(workspace)
	d.mu.Lock()
	var task *activeTask
	for _, running := range d.active {
		if running.owner == owner && running.workspace == workspace {
			task = running
			if task.uid == "" {
				task.cancel()
			}
			break
		}
	}
	d.mu.Unlock()
	payload := map[string]string{"reason": "workspace_stopped"}
	if task != nil {
		select {
		case <-task.dispatched:
		case <-ctx.Done():
		}
		d.service(ctx, "POST", "/tasks/"+task.id+"/cancel", owner, workspace, "", payload, nil)
		d.remove(task)
	} else {
		var tasks []taskView
		if d.service(ctx, "GET", "/tasks", owner, workspace, "", nil, &tasks) == 200 {
			for _, item := range tasks {
				if fileops.TaskID.MatchString(item.ID) && (item.Status == "queued" || item.Status == "running") {
					d.service(ctx, "POST", "/tasks/"+item.ID+"/cancel", owner, workspace, "", payload, nil)
				}
			}
		}
	}
	return release
}
