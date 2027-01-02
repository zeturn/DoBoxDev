package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxModelBody = 4 << 20

type accessToken struct {
	value   string
	expires time.Time
}

var errConnect = errors.New("APICred authorization is required")

func (a *Auth) exchange(ctx context.Context, subject, scope, resource string) (accessToken, error) {
	form := url.Values{
		"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"subject_token":      {subject}, "scope": {scope}, "resource": {resource},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.oauth.Endpoint.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return accessToken{}, err
	}
	req.SetBasicAuth(a.oauth.ClientID, a.oauth.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.client.Do(req)
	if err != nil {
		return accessToken{}, err
	}
	defer resp.Body.Close()
	var body struct {
		Token       string `json:"access_token"`
		Expires     int    `json:"expires_in"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&body); err != nil {
		return accessToken{}, err
	}
	if resp.StatusCode != 200 || body.Token == "" || body.Expires <= 0 {
		if body.Description == "user_not_authorized_for_target_app" {
			return accessToken{}, errConnect
		}
		return accessToken{}, errors.New("token exchange failed")
	}
	return accessToken{body.Token, time.Now().Add(time.Duration(min(600, body.Expires)) * time.Second)}, nil
}

type modelChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type modelState struct {
	State      string        `json:"state"`
	Models     []modelChoice `json:"models"`
	ConnectURL string        `json:"connectUrl,omitempty"`
}

type cachedModels struct {
	session string
	expires time.Time
	state   modelState
}

func (d *DoCode) models(ctx context.Context, account Account, owner string) modelState {
	state := modelState{State: "sign_in", Models: []modelChoice{}}
	subject := d.auth.sessionToken(ctx, account.SessionID, d.lifetime())
	now := time.Now()
	if subject.value == "" || subject.expires.Before(now.Add(d.lifetime())) {
		return state
	}
	d.mu.Lock()
	for key, item := range d.modelsByOwner {
		if now.After(item.expires) {
			delete(d.modelsByOwner, key)
		}
	}
	cached, hit := d.modelsByOwner[owner]
	d.mu.Unlock()
	if hit && cached.session == account.SessionID {
		return cached.state
	}
	token, err := d.auth.exchange(ctx, subject.value, "llm", d.config.ModelResource)
	state.State = "unavailable"
	switch {
	case errors.Is(err, errConnect):
		state.State, state.ConnectURL = "connect", d.config.ConnectURL
	case err == nil:
		if choices, err := d.listModels(ctx, token.value); err == nil {
			state.Models, state.State = choices, "ready"
			if len(choices) == 0 {
				state.State = "no_models"
			}
		}
	}
	if ctx.Err() == nil {
		d.mu.Lock()
		d.modelsByOwner[owner] = cachedModels{account.SessionID, time.Now().Add(20 * time.Second), state}
		d.mu.Unlock()
	}
	return state
}

func (d *DoCode) agentModels(ctx context.Context, source tokenSource) modelState {
	state := modelState{State: "unavailable", Models: []modelChoice{}}
	subject := source.token(ctx, 0)
	if subject.value == "" {
		return state
	}
	token, err := d.auth.exchange(ctx, subject.value, "llm", d.config.ModelResource)
	if err == nil {
		if models, err := d.listModels(ctx, token.value); err == nil && len(models) != 0 {
			state.State, state.Models = "ready", models
		}
	}
	return state
}

func (d *DoCode) listModels(ctx context.Context, token string) ([]modelChoice, error) {
	resp, err := d.request(ctx, d.modelHTTP, http.MethodGet, d.config.ModelURL+"/models", token, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var entries []struct {
		Slug    string `json:"slug"`
		Display string `json:"display_name"`
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if resp.StatusCode != 200 {
		return nil, errors.New("model list unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelBody+1))
	if err != nil || len(data) > maxModelBody || json.Unmarshal(data, &entries) != nil || entries == nil {
		return nil, errors.New("invalid model list")
	}
	choices := []modelChoice{}
	seen := map[string]bool{}
	for _, entry := range entries {
		id := entry.Slug
		if id == "" {
			id = entry.Name
		}
		if id == "" || seen[id] || (entry.Enabled != nil && !*entry.Enabled) {
			continue
		}
		name := entry.Display
		if name == "" {
			name = entry.Name
		}
		if name == "" {
			name = id
		}
		seen[id] = true
		choices = append(choices, modelChoice{id, name})
	}
	return choices, nil
}

func (d *DoCode) proxyModel(w http.ResponseWriter, r *http.Request, task *activeTask, endpoint string) {
	ctx, cancel := context.WithTimeout(r.Context(), 150*time.Second)
	defer cancel()
	var body []byte
	if endpoint == "/chat/completions" {
		var err error
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxModelBody))
		if err != nil {
			writeError(w, 413, "The model request is too large.")
			return
		}
		var input map[string]json.RawMessage
		var model string
		var stream bool
		valid := json.Unmarshal(body, &input) == nil && json.Unmarshal(input["model"], &model) == nil
		if value, present := input["stream"]; present {
			valid = valid && json.Unmarshal(value, &stream) == nil
		}
		for key := range input {
			if (key != "model" && strings.EqualFold(key, "model")) || (key != "stream" && strings.EqualFold(key, "stream")) {
				valid = false
			}
		}
		if !valid || model != task.model || stream {
			writeError(w, 400, "Use the selected task model with streaming disabled.")
			return
		}
		input["stream"] = json.RawMessage("false")
		body, _ = json.Marshal(input)
		if len(body) > maxModelBody {
			writeError(w, 413, "The model request is too large.")
			return
		}
	}
	if task.calls.Add(1) > 200 {
		writeError(w, 429, "The task reached its model request limit.")
		return
	}
	token, err := task.modelToken(ctx, d)
	if err != nil {
		writeError(w, 503, "The model authorization is unavailable.")
		return
	}
	response, err := d.request(ctx, d.modelHTTP, r.Method, d.config.ModelURL+endpoint, token, body)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, 504, "The model request timed out.")
		} else {
			writeError(w, 503, "The model service is unavailable.")
		}
		return
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxModelBody+1))
	if err != nil || len(data) > maxModelBody {
		writeError(w, 502, "The model response could not be read.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(data)
}

func (t *activeTask) modelToken(ctx context.Context, d *DoCode) (string, error) {
	t.tokenMu.Lock()
	defer t.tokenMu.Unlock()
	subject := t.source.token(ctx, time.Minute)
	if subject.value == "" {
		return "", errors.New("sign-in expired")
	}
	if t.token.expires.Before(time.Now().Add(time.Minute)) {
		var err error
		t.token, err = d.auth.exchange(ctx, subject.value, "llm", d.config.ModelResource)
		if err != nil {
			return "", err
		}
	}
	return t.token.value, nil
}
