package service

import (
	"context"
	"strings"
	"testing"

	"sonarqube-service/internal/nats"
)

func TestHandleCommand_HealthCheck(t *testing.T) {
	t.Parallel()

	h := NewHandler(nil, nil)
	cmd := &nats.WorkflowCommand{
		CommandID:      "cmd-health-1",
		InstanceID:     "inst-health-1",
		TokenID:        "tok-health-1",
		NodeID:         "node-health-1",
		Operation:      "health_check",
		InputVariables: map[string]interface{}{},
	}

	resp, err := h.HandleCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("HandleCommand returned error: %v", err)
	}
	if resp.Status != nats.ResponseStatusSuccess {
		t.Fatalf("expected success status, got %s", resp.Status)
	}
	if resp.OutputVariables["status"] != "healthy" {
		t.Fatalf("expected status=healthy, got %v", resp.OutputVariables["status"])
	}
	if resp.OutputVariables["service_name"] != "sonarqube-service" {
		t.Fatalf("expected service_name=sonarqube-service, got %v", resp.OutputVariables["service_name"])
	}
}

func TestHandleCommand_UnknownOperation(t *testing.T) {
	t.Parallel()

	h := NewHandler(nil, nil)
	cmd := &nats.WorkflowCommand{
		CommandID:      "cmd-unknown-1",
		InstanceID:     "inst-unknown-1",
		TokenID:        "tok-unknown-1",
		NodeID:         "node-unknown-1",
		Operation:      "nonexistent_operation",
		InputVariables: map[string]interface{}{},
	}

	resp, err := h.HandleCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("HandleCommand returned error: %v", err)
	}
	if resp.Status != nats.ResponseStatusError {
		t.Fatalf("expected error status, got %s", resp.Status)
	}
	if resp.ErrorCode != "unknown_operation" {
		t.Fatalf("expected unknown_operation error code, got %s", resp.ErrorCode)
	}
}

func TestHandleCommand_Compensate(t *testing.T) {
	t.Parallel()

	h := NewHandler(nil, nil)
	cmd := &nats.WorkflowCommand{
		CommandID:      "cmd-comp-1",
		InstanceID:     "inst-comp-1",
		TokenID:        "tok-comp-1",
		NodeID:         "node-comp-1",
		Operation:      "compensate",
		InputVariables: map[string]interface{}{},
	}

	resp, err := h.HandleCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("HandleCommand returned error: %v", err)
	}
	if resp.Status != nats.ResponseStatusSuccess {
		t.Fatalf("expected success status, got %s", resp.Status)
	}
	if resp.OutputVariables["compensated"] != true {
		t.Fatalf("expected compensated=true, got %v", resp.OutputVariables["compensated"])
	}
}

func TestInputString_Valid(t *testing.T) {
	t.Parallel()

	input := map[string]interface{}{
		"team_name": "my-team",
	}

	result, ok := inputString(input, "team_name")
	if !ok {
		t.Fatal("expected to find team_name")
	}
	if result != "my-team" {
		t.Fatalf("expected 'my-team', got %s", result)
	}
}

func TestInputString_ValidWithAliases(t *testing.T) {
	t.Parallel()

	input := map[string]interface{}{
		"teamName": "my-team",
	}

	result, ok := inputString(input, "team_name", "teamName")
	if !ok {
		t.Fatal("expected to find team_name or teamName")
	}
	if result != "my-team" {
		t.Fatalf("expected 'my-team', got %s", result)
	}
}

func TestInputString_Missing(t *testing.T) {
	t.Parallel()

	input := map[string]interface{}{}

	result, ok := inputString(input, "team_name")
	if ok {
		t.Fatal("expected not to find team_name")
	}
	if result != "" {
		t.Fatalf("expected empty string, got %s", result)
	}
}

func TestInputString_NilValue(t *testing.T) {
	t.Parallel()

	input := map[string]interface{}{
		"team_name": nil,
	}

	result, ok := inputString(input, "team_name")
	if ok {
		t.Fatal("expected not to find nil team_name")
	}
	if result != "" {
		t.Fatalf("expected empty string, got %s", result)
	}
}

func TestInputString_EmptyString(t *testing.T) {
	t.Parallel()

	input := map[string]interface{}{
		"team_name": "",
	}

	result, ok := inputString(input, "team_name")
	if ok {
		t.Fatal("expected not to find empty team_name")
	}
	if result != "" {
		t.Fatalf("expected empty string, got %s", result)
	}
}

func TestNormalizeOperation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input    string
		expected string
	}{
		{"initteamenvironment", "init_team_environment"},
		{"initializeteamenvironment", "init_team_environment"},
		{"creategroup", "create_group"},
		{"create_permission_template", "create_permission_template"},
		{"healthcheck", "health_check"},
		{"health_check", "health_check"},
		{"UNKNOWN", "unknown"},
		{"  spaces  ", "spaces"},
	}

	for _, tt := range tests {
		result := normalizeOperation(tt.input)
		if result != tt.expected {
			t.Errorf("normalizeOperation(%q) = %q, want %q", tt.input, result, tt.expected)
		}
	}
}

func TestInvalidInput(t *testing.T) {
	t.Parallel()

	resp := &nats.ServiceResponse{}
	result, _ := invalidInput(resp, "test error")

	if result.ErrorCode != "invalid_input" {
		t.Errorf("expected error_code=invalid_input, got %s", result.ErrorCode)
	}
	if result.ErrorMessage != "test error" {
		t.Errorf("expected error_message='test error', got %s", result.ErrorMessage)
	}
}

func TestSonarQubeAPIError(t *testing.T) {
	t.Parallel()

	resp := &nats.ServiceResponse{}
	result, _ := sonarqubeAPIError(resp, "test action", assertErr("test error"))

	if result.ErrorCode != "sonarqube_api_error" {
		t.Errorf("expected error_code=sonarqube_api_error, got %s", result.ErrorCode)
	}
}

func assertErr(msg string) error {
	return &sonarqubeError{message: msg}
}

func TestValidateName_Valid(t *testing.T) {
	t.Parallel()

	tests := []string{"my-team", "team1", "Team-1", "a", "ABCdef"}
	for _, name := range tests {
		if err := validateName(name, "test"); err != nil {
			t.Errorf("validateName(%q) failed: %v", name, err)
		}
	}
}

func TestValidateName_Invalid(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
	}{
		{"-invalid"}, {"_invalid"}, {"123invalid"}, {"invalid~name"}, {"in valid"},
		{strings.Repeat("a", 129)}, {""},
	}
	for _, tt := range tests {
		if err := validateName(tt.name, "test"); err == nil {
			t.Errorf("validateName(%q) should fail", tt.name)
		}
	}
}

type sonarqubeError struct {
	message string
}

func (e *sonarqubeError) Error() string {
	return e.message
}
