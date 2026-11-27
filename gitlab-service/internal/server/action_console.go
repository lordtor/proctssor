package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"gitlab-service/internal/config"
	"gitlab-service/internal/nats"
	"gitlab-service/internal/service"

	"github.com/lordtor/workflow-sdk/registry"
)

type actionConsoleAPI struct {
	handler      *service.Handler
	auth         config.AuthConfig
	descriptions map[string]string
	mux          *http.ServeMux
}

type actionConsoleOperation struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Requires    string       `json:"requires"`
	Allowed     bool         `json:"allowed"`
	Schema      actionSchema `json:"schema"`
}

type actionSchema struct {
	Input actionObjectSchema `json:"input"`
}

type actionObjectSchema struct {
	Required   []string                        `json:"required,omitempty"`
	Properties map[string]actionPropertySchema `json:"properties"`
}

type actionPropertySchema struct {
	Type        string                `json:"type,omitempty"`
	Description string                `json:"description,omitempty"`
	Enum        []string              `json:"enum,omitempty"`
	Default     any                   `json:"default,omitempty"`
	Items       *actionPropertySchema `json:"items,omitempty"`
}

type operationResult struct {
	Status       string         `json:"status"`
	Operation    string         `json:"operation"`
	Output       map[string]any `json:"output,omitempty"`
	ErrorCode    string         `json:"error_code,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
}

func NewActionConsole(handler *service.Handler, auth config.AuthConfig, descriptions map[string]string) http.Handler {
	return newActionConsoleAPI(handler, auth, descriptions)
}

func newActionConsoleAPI(handler *service.Handler, auth config.AuthConfig, descriptions ...map[string]string) http.Handler {
	desc := map[string]string{}
	if len(descriptions) > 0 && descriptions[0] != nil {
		desc = descriptions[0]
	}
	api := &actionConsoleAPI{handler: handler, auth: normalizeAuthConfig(auth), descriptions: desc, mux: http.NewServeMux()}
	api.mux.HandleFunc("/api/v1/operations", api.handleOperations)
	api.mux.HandleFunc("/api/v1/operations/", api.handleOperationRun)
	api.mux.HandleFunc("/api/v1/projects/", api.handleProjects)
	api.mux.HandleFunc("/api/v1/mirrors/manual-activity", api.handleManualMirrorActivity)
	api.mux.HandleFunc("/api/v1/mirrors/operations/", api.handleMirrorOperationRun)
	return api
}

func (a *actionConsoleAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mux.ServeHTTP(w, r)
}

func normalizeAuthConfig(auth config.AuthConfig) config.AuthConfig {
	if len(auth.ViewerRoles) == 0 {
		auth.ViewerRoles = []string{"ibdop-user", "ibdop-projects-user", "ibdop-admin", "ibdop-devops"}
	}
	if len(auth.OperatorRoles) == 0 {
		auth.OperatorRoles = []string{"ibdop-admin", "ibdop-devops"}
	}
	if len(auth.AdminRoles) == 0 {
		auth.AdminRoles = []string{"ibdop-admin", "ibdop-devops"}
	}
	return auth
}

func (a *actionConsoleAPI) handleOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	userID, roles, ok := a.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	_ = userID
	ops := make([]actionConsoleOperation, 0, len(config.ActionSchemas))
	for name, schema := range config.ActionSchemas {
		requires := requiredLevel(name)
		ops = append(ops, actionConsoleOperation{
			Name:        name,
			Description: a.descriptions[name],
			Requires:    requires,
			Allowed:     a.allowed(roles, requires),
			Schema:      convertSchema(schema),
		})
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].Name < ops[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{"operations": ops})
}

func (a *actionConsoleAPI) handleOperationRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	_, roles, ok := a.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/operations/")
	name = strings.Trim(name, "/")
	if name == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "operation not found"})
		return
	}
	if _, exists := config.ActionSchemas[name]; !exists {
		writeJSON(w, http.StatusNotFound, operationResult{Status: "error", Operation: name, ErrorCode: "operation_not_found", ErrorMessage: "operation not found"})
		return
	}
	requires := requiredLevel(name)
	if !a.allowed(roles, requires) {
		writeJSON(w, http.StatusForbidden, operationResult{Status: "error", Operation: name, ErrorCode: "forbidden", ErrorMessage: "insufficient role"})
		return
	}
	a.runOperation(w, r, name)
}

func (a *actionConsoleAPI) handleMirrorOperationRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	_, roles, ok := a.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/mirrors/operations/")
	name = strings.Trim(name, "/")
	if name == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "operation not found"})
		return
	}
	// Mirror operations reuse gitlab-service operations where available.
	if _, exists := config.ActionSchemas[name]; !exists {
		writeJSON(w, http.StatusNotFound, operationResult{Status: "error", Operation: name, ErrorCode: "operation_not_found", ErrorMessage: "operation not found"})
		return
	}
	requires := requiredLevel(name)
	if !a.allowed(roles, requires) {
		writeJSON(w, http.StatusForbidden, operationResult{Status: "error", Operation: name, ErrorCode: "forbidden", ErrorMessage: "insufficient role"})
		return
	}
	a.runOperation(w, r, name)
}

func (a *actionConsoleAPI) runOperation(w http.ResponseWriter, r *http.Request, name string) {
	input := map[string]any{}
	if r.Body != nil {
		defer r.Body.Close()
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&input); err != nil && err.Error() != "EOF" {
			writeJSON(w, http.StatusBadRequest, operationResult{Status: "error", Operation: name, ErrorCode: "invalid_json", ErrorMessage: err.Error()})
			return
		}
	}
	if a.handler == nil {
		writeJSON(w, http.StatusServiceUnavailable, operationResult{Status: "error", Operation: name, ErrorCode: "handler_unavailable", ErrorMessage: "service handler unavailable"})
		return
	}
	cmd := &nats.WorkflowCommand{
		CommandID:      "http-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		Operation:      name,
		InputVariables: input,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	resp, err := a.handler.HandleCommand(ctx, cmd)
	if err != nil {
		writeJSON(w, http.StatusOK, operationResult{Status: "error", Operation: name, ErrorCode: "handler_error", ErrorMessage: err.Error()})
		return
	}
	if resp == nil {
		writeJSON(w, http.StatusOK, operationResult{Status: "error", Operation: name, ErrorCode: "empty_response", ErrorMessage: "empty response"})
		return
	}
	status := strings.ToLower(string(resp.Status))
	if status == "" {
		status = "error"
	}
	out := operationResult{Status: status, Operation: name, Output: resp.OutputVariables, ErrorCode: resp.ErrorCode, ErrorMessage: resp.ErrorMessage}
	writeJSON(w, http.StatusOK, out)
}

func (a *actionConsoleAPI) handleManualMirrorActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if _, _, ok := a.authenticate(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	// gitlab-service has no durable mirror activity storage yet; return empty set
	// so Action Console/Mirror pages can load without 404.
	writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "partial": false})
}

func (a *actionConsoleAPI) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	_, roles, ok := a.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !a.allowed(roles, "read") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	// /api/v1/projects/:project/options/:kind
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/projects/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 3 && parts[1] == "options" {
		project := parts[0]
		kind := parts[2]
		a.handleProjectOptions(w, r, project, kind)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

func (a *actionConsoleAPI) handleProjectOptions(w http.ResponseWriter, r *http.Request, project, kind string) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	// Option lists are read-only conveniences. Empty pages keep manual input
	// available until GitLab lookup support is added.
	writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "page": page, "next_page": 0})
}

func (a *actionConsoleAPI) authenticate(r *http.Request) (string, []string, bool) {
	userID := strings.TrimSpace(r.Header.Get("X-User-Id"))
	if userID == "" {
		return "", nil, false
	}
	roles := splitRoles(r.Header.Get("X-User-Roles"))
	return userID, roles, true
}

func (a *actionConsoleAPI) allowed(roles []string, requires string) bool {
	switch requires {
	case "admin":
		return hasAnyRole(roles, a.auth.AdminRoles)
	case "write":
		return hasAnyRole(roles, a.auth.OperatorRoles) || hasAnyRole(roles, a.auth.AdminRoles)
	default: // read
		return hasAnyRole(roles, a.auth.ViewerRoles) || hasAnyRole(roles, a.auth.OperatorRoles) || hasAnyRole(roles, a.auth.AdminRoles)
	}
}

func requiredLevel(name string) string {
	switch {
	case strings.HasPrefix(name, "get_"), strings.HasPrefix(name, "list_"), name == "info", name == "health_check", name == "echo", name == "encode_base64", name == "decode_base64", name == "build_authenticated_url":
		return "read"
	case name == "delete_project_mirror", name == "delete_fork_relation", name == "share_project_with_group", name == "share_group_with_group", name == "assign_group_members_by_email", name == "init_environment", name == "create_group_access_token", name == "create_group_variable":
		return "admin"
	default:
		return "write"
	}
}

func splitRoles(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func hasAnyRole(userRoles []string, allowed []string) bool {
	if len(userRoles) == 0 || len(allowed) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(allowed))
	for _, r := range allowed {
		r = strings.ToLower(strings.TrimSpace(r))
		if r != "" {
			set[r] = struct{}{}
		}
	}
	for _, r := range userRoles {
		r = strings.ToLower(strings.TrimSpace(r))
		if _, ok := set[r]; ok {
			return true
		}
	}
	return false
}

func convertSchema(schema registry.ActionSchema) actionSchema {
	props := make(map[string]actionPropertySchema, len(schema.Input.Properties))
	for k, v := range schema.Input.Properties {
		props[k] = convertProperty(v)
	}
	return actionSchema{Input: actionObjectSchema{Required: append([]string(nil), schema.Input.Required...), Properties: props}}
}

func convertProperty(p registry.Property) actionPropertySchema {
	out := actionPropertySchema{Type: p.Type, Description: p.Description, Enum: append([]string(nil), p.Enum...)}
	if p.Items != nil {
		cp := convertProperty(*p.Items)
		out.Items = &cp
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
