package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitlab-service/internal/config"
	"gitlab-service/internal/nats"
	"gitlab-service/internal/service"
)

type actionConsoleRunner interface {
	HandleCommand(_ any, _ *nats.WorkflowCommand) (*nats.ServiceResponse, error)
}

func testAuthConfig() config.AuthConfig {
	return config.AuthConfig{
		ViewerRoles:   []string{"viewer"},
		OperatorRoles: []string{"operator"},
		AdminRoles:    []string{"admin"},
	}
}

func TestActionConsoleOperationsRequiresProxyIdentity(t *testing.T) {
	api := newActionConsoleAPI(service.NewHandler(nil, nil), testAuthConfig(), nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/operations", nil)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestActionConsoleOperationsReturnsSchemasAndPermissions(t *testing.T) {
	api := newActionConsoleAPI(service.NewHandler(nil, nil), testAuthConfig(), nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/operations", nil)
	req.Header.Set("X-User-Id", "alice")
	req.Header.Set("X-User-Roles", "viewer")
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Operations []struct {
			Name     string `json:"name"`
			Requires string `json:"requires"`
			Allowed  bool   `json:"allowed"`
			Schema   struct {
				Input struct {
					Required   []string `json:"required"`
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
				} `json:"input"`
			} `json:"schema"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]int)
	for i, op := range body.Operations {
		byName[op.Name] = i
	}
	readIndex, ok := byName["get_project"]
	if !ok {
		t.Fatal("get_project missing")
	}
	if body.Operations[readIndex].Requires != "read" || !body.Operations[readIndex].Allowed {
		t.Fatalf("viewer get_project = %+v", body.Operations[readIndex])
	}
	writeIndex, ok := byName["create_group"]
	if !ok {
		t.Fatal("create_group missing")
	}
	if body.Operations[writeIndex].Requires != "write" || body.Operations[writeIndex].Allowed {
		t.Fatalf("viewer create_group = %+v", body.Operations[writeIndex])
	}
}

func TestActionConsoleRejectsWriteBeforeRunningOperation(t *testing.T) {
	api := newActionConsoleAPI(service.NewHandler(nil, nil), testAuthConfig(), nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/operations/create_group", strings.NewReader(`{"group_name":"demo","group_path":"demo"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "alice")
	req.Header.Set("X-User-Roles", "viewer")
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestActionConsoleMirrorRoutesExist(t *testing.T) {
	api := newActionConsoleAPI(service.NewHandler(nil, nil), testAuthConfig(), nil)
	for _, path := range []string{"/api/v1/mirrors/manual-activity", "/api/v1/projects/42/options/branches"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-User-Id", "alice")
		req.Header.Set("X-User-Roles", "viewer")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code == http.StatusNotFound {
			t.Fatalf("%s is not registered", path)
		}
	}
}
