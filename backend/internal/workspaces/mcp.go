package workspaces

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
)

var mcpVersions = []string{"2025-03-26", "2025-06-18", "2025-11-25"}

func (s *server) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, 405, "Use POST for MCP.")
		return
	}
	if origins := r.Header.Values("Origin"); len(origins) != 0 && (len(origins) != 1 || origins[0] != s.auth.origin) {
		writeError(w, 403, "This origin is not allowed.")
		return
	}
	authorization := r.Header.Values("Authorization")
	var bearer string
	if len(authorization) == 1 {
		parts := strings.Fields(authorization[0])
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			bearer = parts[1]
		}
	}
	identity, ok := s.auth.mcpIdentity(r.Context(), bearer)
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, 401, "A valid Workspaces agent token is required.")
		return
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && !slices.Contains(mcpVersions, version) {
		writeError(w, 400, "Unsupported MCP protocol version.")
		return
	}

	var request struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		writeError(w, 413, "The MCP request exceeds 2 MiB.")
		return
	}
	if !json.Valid(body) {
		mcpError(w, nil, -32700, "Parse error.")
		return
	}
	if json.Unmarshal(body, &request) != nil || request.Version != "2.0" || request.Method == "" || !mcpRequestID(request.ID) {
		mcpError(w, nil, -32600, "Invalid request.")
		return
	}
	if request.ID == nil || request.Method == "notifications/initialized" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result := any(map[string]any{})
	switch request.Method {
	case "initialize":
		var params struct {
			Version string `json:"protocolVersion"`
		}
		if json.Unmarshal(request.Params, &params) != nil || params.Version == "" {
			mcpError(w, request.ID, -32602, "A protocol version is required.")
			return
		}
		if !slices.Contains(mcpVersions, params.Version) {
			params.Version = mcpVersions[len(mcpVersions)-1]
		}
		result = map[string]any{"protocolVersion": params.Version, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "DoBox Workspaces", "version": "1.0.0"}}
	case "ping":
	case "tools/list":
		result = map[string]any{"tools": mcpTools}
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(request.Params, &call) != nil || call.Name == "" {
			mcpError(w, request.ID, -32602, "A tool name is required.")
			return
		}
		ctx := r.Context()
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "en") {
			ctx = context.WithValue(ctx, englishPreview{}, true)
		}
		value, err := s.callTool(ctx, bearerSource{accessToken{bearer, identity.tokenExpiry}}, identity.owner, call.Name, call.Arguments)
		content := []map[string]string{{"type": "text"}}
		if err == nil {
			var payload []byte
			payload, err = json.Marshal(value)
			if err == nil {
				content[0]["text"] = string(payload)
				result = map[string]any{"content": content, "structuredContent": value}
			}
		}
		if err != nil {
			content[0]["text"] = mcpMessage(err)
			result = map[string]any{"content": content, "isError": true}
		}
	default:
		mcpError(w, request.ID, -32601, "Method not found.")
		return
	}
	writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func mcpRequestID(id json.RawMessage) bool {
	if id == nil {
		return true
	}
	switch id[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	}
	return false
}

func mcpError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}
