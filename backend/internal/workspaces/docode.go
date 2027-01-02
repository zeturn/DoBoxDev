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
	folders                *Objectary
	serviceHTTP, modelHTTP *http.Client
	mu                     sync.Mutex
	active                 map[string]*activeTask
	stopping               map[string]int
	modelsByOwner          map[string]cachedModels
}

type activeTask struct {
	id, owner, workspace, model string
	source                      tokenSource
	uid                         string
	hash                        [sha256.Size]byte
	ctx                         context.Context
	cancel                      context.CancelFunc
	dispatched                  chan struct{}
	tokenMu                     sync.Mutex
	token                       accessToken
	calls                       atomic.Int32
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
	return time.Duration(d.config.MaxSeconds)*time.Second + taskTokenMargin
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
	FoldersNotice string                `json:"folders_notice,omitempty"`
	FolderChanges []fileops.ChangedFile `json:"folders_changed_files,omitempty"`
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
			switch value := result.(type) {
			case *taskView:
				value.Instruction = d.auth.originalTaskInstruction(value.ID, value.Instruction)
			case *taskDetail:
				value.Task.Instruction = d.auth.originalTaskInstruction(value.Task.ID, value.Task.Instruction)
			case *[]taskView:
				for i := range *value {
					task := &(*value)[i]
					task.Instruction = d.auth.originalTaskInstruction(task.ID, task.Instruction)
				}
			}
		}
		return resp.StatusCode
	case 404, 409, 429:
		return resp.StatusCode
	default:
		return 503
	}
}

type operationError struct {
	status  int
	message string
}

func (e operationError) Error() string { return e.message }

func taskFailure(status int) operationError {
	switch status {
	case 404:
		return operationError{status, "Task not found."}
	case 409:
		return operationError{status, "A task is already running in this workspace."}
	case 429:
		return operationError{status, "The AI task limit has been reached. Try again when a task finishes."}
	default:
		return operationError{503, "The AI task service is temporarily unavailable."}
	}
}

func taskError(w http.ResponseWriter, status int) {
	failure := taskFailure(status)
	writeError(w, failure.status, failure.message)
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
	chats, err := d.listChats(r.Context(), owner, id)
	s.reply(w, chats, err, 200)
}

func (d *DoCode) listChats(ctx context.Context, owner, id string) ([]chatView, error) {
	chats := []chatView{}
	if status := d.service(ctx, "GET", "/chats", owner, id, "", nil, &chats); status != 200 {
		return nil, taskFailure(status)
	}
	return chats, nil
}

func (d *DoCode) listTasks(ctx context.Context, owner, id, chat string) ([]taskView, error) {
	tasks, query := []taskView{}, url.Values{}
	if chat != "" {
		if !fileops.TaskID.MatchString(chat) {
			return nil, taskFailure(404)
		}
		query.Set("chat_id", chat)
	}
	if status := d.serviceQuery(ctx, "GET", "/tasks", owner, id, query, nil, &tasks); status != 200 {
		return nil, taskFailure(status)
	}
	for _, row := range tasks {
		d.observe(owner, id, row)
	}
	return tasks, nil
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
		chat, limit := r.URL.Query().Get("chat"), 20
		if chat != "" {
			limit = 50
		}
		tasks, err := d.listTasks(r.Context(), owner, id, chat)
		s.reply(w, tasks[:min(limit, len(tasks))], err, 200)
		return
	}
	detail, err := d.taskDetail(r.Context(), owner, id, task, r.URL.Query().Get("after"), r.Method == http.MethodPost)
	s.reply(w, detail, err, 200)
}

func (d *DoCode) taskDetail(ctx context.Context, owner, id, task, after string, cancel bool) (taskDetail, error) {
	var detail taskDetail
	if !fileops.TaskID.MatchString(task) {
		return detail, taskFailure(404)
	}
	endpoint, method := "/tasks/"+task, http.MethodGet
	if cancel {
		release := d.blockWorkspace(id)
		defer release()
		d.mu.Lock()
		running := d.active[task]
		d.mu.Unlock()
		if running != nil && running.owner == owner && running.workspace == id {
			select {
			case <-running.dispatched:
			case <-ctx.Done():
				return detail, taskFailure(503)
			}
		}
		defer d.revoke(owner, id, task)
		endpoint, method = endpoint+"/cancel", http.MethodPost
	}
	status := d.service(ctx, method, endpoint, owner, id, after, nil, &detail)
	if status != 200 {
		return detail, taskFailure(status)
	}
	d.observe(owner, id, detail.Task)
	return detail, nil
}

func (s *server) startTask(w http.ResponseWriter, r *http.Request, account Account, owner, id string) {
	var input taskInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "Enter a task ID and an instruction between 1 and 8,000 characters.")
		return
	}
	task, err := s.docode.start(r.Context(), sessionSource{s.auth, account.SessionID}, owner, id, input, false)
	s.reply(w, task, err, 202)
}

func validTaskInput(input taskInput) bool {
	return fileops.TaskID.MatchString(input.ID) && (input.ChatID == "" || fileops.TaskID.MatchString(input.ChatID)) &&
		strings.TrimSpace(input.Instruction) != "" && utf8.RuneCountInString(input.Instruction) <= 8000
}

func (d *DoCode) start(requestCtx context.Context, source tokenSource, owner, id string, input taskInput, defaultModel bool) (taskView, error) {
	if !validTaskInput(input) {
		return taskView{}, operationError{400, "Enter a task ID and an instruction between 1 and 8,000 characters."}
	}
	configured := d.lifetime() - taskTokenMargin
	maxRuntime := source.taskRuntime(configured)
	if maxRuntime <= 0 || (maxRuntime < configured && maxRuntime < 5*time.Minute) {
		return taskView{}, operationError{409, "The agent token has less than five minutes left for a task after the two-minute token margin."}
	}
	var previous taskDetail
	existing := d.service(requestCtx, "GET", "/tasks/"+input.ID, owner, id, "", nil, &previous)
	if existing == 200 {
		d.observe(owner, id, previous.Task)
		return previous.Task, nil
	}
	if existing != 404 {
		return taskView{}, taskFailure(existing)
	}
	var state modelState
	if session, ok := source.(sessionSource); ok {
		state = d.models(requestCtx, Account{SessionID: session.id}, owner)
	} else {
		state = d.agentModels(requestCtx, source)
	}
	if defaultModel && input.Model == "" && len(state.Models) > 0 {
		input.Model = state.Models[0].ID
	}
	allowed := false
	for _, model := range state.Models {
		allowed = allowed || model.ID == input.Model
	}
	if state.State != "ready" || !allowed {
		return taskView{}, operationError{409, "Choose an available AI model and check your sign-in."}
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
			code := d.service(requestCtx, "GET", "/tasks/"+input.ID, owner, id, "", nil, &previous)
			if code == 200 {
				return previous.Task, nil
			}
			return taskView{}, taskFailure(code)
		case <-requestCtx.Done():
			return taskView{}, taskFailure(503)
		}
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
		return taskView{}, taskFailure(status)
	}
	maxRuntime = source.taskRuntime(configured)
	if maxRuntime <= 0 || (maxRuntime < configured && maxRuntime < 5*time.Minute) {
		d.mu.Unlock()
		return taskView{}, operationError{409, "The agent token has less than five minutes left for a task after the two-minute token margin."}
	}
	grant := rand.Text() + rand.Text()
	taskCtx, cancel := context.WithTimeout(context.Background(), maxRuntime+taskTokenMargin)
	task := &activeTask{id: input.ID, owner: owner, workspace: id, model: input.Model, source: source,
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
		return previous.Task, nil
	case 404:
	default:
		return taskView{}, taskFailure(status)
	}
	pod, err := d.sandbox.readyPod(ctx, owner, id)
	if err != nil {
		return taskView{}, err
	}
	dispatchInput := input
	var foldersNotice string
	var folderChanges []fileops.ChangedFile
	if d.folders != nil {
		var directories []string
		directories, folderChanges, foldersNotice = d.folders.beforeTask(ctx, source, owner, id, pod)
		dispatchInput.Instruction = d.auth.withFolderInstructions(input.ID, input.Instruction, directories, foldersNotice != "")
		if utf8.RuneCountInString(dispatchInput.Instruction) > 8000 {
			return taskView{}, operationError{400, "Shorten the instruction to make room for the Objectary folder context within 8,000 characters."}
		}
	}
	data, err := d.sandbox.taskExec(ctx, pod, []string{"snapshot", input.ID}, nil, false)
	if err != nil {
		return taskView{}, err
	}
	var snapshot fileops.Result
	if json.Unmarshal(data, &snapshot) != nil {
		return taskView{}, taskFailure(503)
	}
	if snapshot.Error != "" {
		if defaultModel {
			return taskView{}, operationError{422, "The workspace snapshot could not be created."}
		}
		return taskView{}, operationError{422, snapshot.Error}
	}
	current, err := d.sandbox.readyPod(ctx, owner, id)
	if err != nil || string(current.UID) != string(pod.UID) || ctx.Err() != nil {
		return taskView{}, operationError{409, "The workspace was stopped or replaced."}
	}
	d.mu.Lock()
	if d.stopping[id] != 0 || task.ctx.Err() != nil {
		d.mu.Unlock()
		return taskView{}, operationError{409, "The workspace was stopped or replaced."}
	}
	task.uid = string(pod.UID)
	d.mu.Unlock()
	maxRuntime = source.taskRuntime(configured)
	if maxRuntime <= 0 || (maxRuntime < configured && maxRuntime < 5*time.Minute) {
		return taskView{}, operationError{409, "The agent token has less than five minutes left for a task after the two-minute token margin."}
	}
	var created taskView
	status = d.service(ctx, "POST", "/tasks", owner, id, "", struct {
		taskInput
		Owner     string `json:"owner"`
		Workspace string `json:"workspace_id"`
		Grant     string `json:"grant"`
		Seconds   int    `json:"max_runtime_seconds"`
	}{dispatchInput, owner, id, grant, int(maxRuntime / time.Second)}, &created)
	if status != 202 {
		return taskView{}, taskFailure(status)
	}
	accepted = true
	created.Instruction = input.Instruction
	created.FoldersNotice, created.FolderChanges = foldersNotice, folderChanges
	d.observe(owner, id, created)
	go d.monitor(task)
	return created, nil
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
	defer d.mu.Unlock()
	return d.blockWorkspaceLocked(workspace)
}

func (d *DoCode) blockWorkspaceLocked(workspace string) func() {
	d.stopping[workspace]++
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
