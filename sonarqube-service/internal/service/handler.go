package service

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sonarqube-service/internal/nats"

	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var validNameRegex = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*[a-zA-Z0-9]$|^[a-zA-Z]$`)

type Handler struct {
	sonarqubeClient *SonarQubeClient
	logger          *zerolog.Logger
}

var handlerTracer = otel.Tracer("sonarqube-service/handler")

func NewHandler(sonarqubeClient *SonarQubeClient, logger *zerolog.Logger) *Handler {
	return &Handler{
		sonarqubeClient: sonarqubeClient,
		logger:          logger,
	}
}

func (h *Handler) HandleCommand(ctx context.Context, cmd *nats.WorkflowCommand) (*nats.ServiceResponse, error) {
	op := normalizeOperation(cmd.Operation)
	ctx, span := handlerTracer.Start(
		ctx,
		"workflow.handle_command",
		trace.WithAttributes(
			attribute.String("workflow.operation", op),
			attribute.String("workflow.command_id", strings.TrimSpace(cmd.CommandID)),
			attribute.String("workflow.instance_id", strings.TrimSpace(cmd.InstanceID)),
			attribute.String("workflow.node_id", strings.TrimSpace(cmd.NodeID)),
		),
	)
	defer span.End()

	resp := &nats.ServiceResponse{
		CommandID:   cmd.CommandID,
		InstanceID:  cmd.InstanceID,
		TokenID:     cmd.TokenID,
		NodeID:      cmd.NodeID,
		ProcessedAt: time.Now(),
	}

	if requiresSonarQubeClient(op) && h.sonarqubeClient == nil {
		resp.Status = nats.ResponseStatusError
		resp.ErrorCode = "sonarqube_client_unavailable"
		resp.ErrorMessage = "sonarqube client is not configured"
		annotateCommandSpan(span, op, resp, nil)
		return resp, nil
	}

	var (
		result *nats.ServiceResponse
		err    error
	)

	switch op {
	case "echo":
		result, err = h.handleEcho(ctx, cmd, resp)
	case "info":
		result, err = h.handleInfo(ctx, cmd, resp)
	case "init_team_environment":
		result, err = h.handleInitTeamEnvironment(ctx, cmd, resp)
	case "create_group":
		result, err = h.handleCreateGroup(ctx, cmd, resp)
	case "set_global_permissions":
		result, err = h.handleSetGlobalPermissions(ctx, cmd, resp)
	case "create_permission_template":
		result, err = h.handleCreatePermissionTemplate(ctx, cmd, resp)
	case "health_check":
		result, err = h.handleHealthCheck(ctx, cmd, resp)
	case "compensate":
		result, err = h.handleCompensate(ctx, cmd, resp)
	default:
		result, err = h.handleUnknownOperation(ctx, op, resp)
	}

	annotateCommandSpan(span, op, result, err)
	return result, err
}

func (h *Handler) handleInitTeamEnvironment(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	teamName, ok := inputString(cmd.InputVariables, "team_name", "teamName")
	if !ok {
		return invalidInput(resp, "team_name is required")
	}
	if err := validateName(teamName, "team_name"); err != nil {
		return invalidInput(resp, err.Error())
	}

	if err := h.sonarqubeClient.InitTeamEnvironment(ctx, teamName); err != nil {
		return sonarqubeAPIError(resp, "init team environment", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"team_name":   teamName,
		"initialized": true,
	}

	if h.logger != nil {
		h.logger.Info().
			Str("team_name", teamName).
			Msg("Initialized team environment")
	}
	return resp, nil
}

func (h *Handler) handleCreateGroup(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	name, ok := inputString(cmd.InputVariables, "name", "group_name", "groupName")
	if !ok {
		return invalidInput(resp, "name is required")
	}
	if err := validateName(name, "name"); err != nil {
		return invalidInput(resp, err.Error())
	}

	if err := h.sonarqubeClient.CreateGroup(ctx, name); err != nil {
		return sonarqubeAPIError(resp, "create group", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_name": name,
		"created":    true,
	}

	if h.logger != nil {
		h.logger.Info().
			Str("group_name", name).
			Msg("Created group")
	}
	return resp, nil
}

func (h *Handler) handleSetGlobalPermissions(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupName, ok := inputString(cmd.InputVariables, "group_name", "groupName")
	if !ok {
		return invalidInput(resp, "group_name is required")
	}
	if err := validateName(groupName, "group_name"); err != nil {
		return invalidInput(resp, err.Error())
	}

	permissions, ok := inputStringSlice(cmd.InputVariables, "permissions")
	if !ok {
		return invalidInput(resp, "permissions is required")
	}

	if err := h.sonarqubeClient.SetGlobalPermissions(ctx, groupName, permissions); err != nil {
		return sonarqubeAPIError(resp, "set global permissions", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_name":  groupName,
		"permissions": permissions,
		"applied":     true,
	}

	if h.logger != nil {
		h.logger.Info().
			Str("group_name", groupName).
			Strs("permissions", permissions).
			Msg("Set global permissions")
	}
	return resp, nil
}

func (h *Handler) handleCreatePermissionTemplate(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	name, ok := inputString(cmd.InputVariables, "name", "template_name", "templateName")
	if !ok {
		return invalidInput(resp, "name is required")
	}
	if err := validateName(name, "name"); err != nil {
		return invalidInput(resp, err.Error())
	}

	description, _ := inputString(cmd.InputVariables, "description")
	projectKeyPattern, _ := inputString(cmd.InputVariables, "project_key_pattern", "projectKeyPattern")

	tmpl, err := h.sonarqubeClient.CreatePermissionTemplate(ctx, name, description, projectKeyPattern)
	if err != nil {
		return sonarqubeAPIError(resp, "create permission template", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"template_id":         tmpl.ID,
		"template_name":       tmpl.Name,
		"description":         tmpl.Description,
		"project_key_pattern": tmpl.ProjectKeyPattern,
		"created":             true,
	}

	if h.logger != nil {
		h.logger.Info().
			Str("template_name", tmpl.Name).
			Str("template_id", tmpl.ID).
			Msg("Created permission template")
	}
	return resp, nil
}

func (h *Handler) handleHealthCheck(_ context.Context, _ *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	sqConnected := h.sonarqubeClient != nil && h.sonarqubeClient.IsConnected()

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"status":              "healthy",
		"service_name":        "sonarqube-service",
		"sonarqube_connected": sqConnected,
		"timestamp":           time.Now().Unix(),
	}

	return resp, nil
}

func (h *Handler) handleCompensate(_ context.Context, _ *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"compensated": true,
		"service":     "sonarqube-service",
	}
	return resp, nil
}

func (h *Handler) handleEcho(_ context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	message, _ := cmd.InputVariables["message"].(string)
	if message == "" {
		message = "echo from sonarqube-service"
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"echo":      message,
		"service":   "sonarqube-service",
		"timestamp": time.Now().Unix(),
	}

	if h.logger != nil {
		h.logger.Info().Str("echo", message).Msg("echo")
	}
	return resp, nil
}

func (h *Handler) handleInfo(_ context.Context, _ *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	sqConnected := h.sonarqubeClient != nil && h.sonarqubeClient.IsConnected()

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"service_name": "sonarqube-service",
		"version":      "1.0.0",
		"operations": []string{
			"echo", "info", "health_check", "compensate",
			"init_team_environment", "create_group",
			"set_global_permissions", "create_permission_template",
		},
		"sonarqube_connected": sqConnected,
		"timestamp":           time.Now().Unix(),
	}

	return resp, nil
}

func (h *Handler) handleUnknownOperation(_ context.Context, operation string, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusError
	resp.ErrorCode = "unknown_operation"
	resp.ErrorMessage = fmt.Sprintf("Unknown operation: %s", operation)
	return resp, nil
}

func invalidInput(resp *nats.ServiceResponse, message string) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusError
	resp.ErrorCode = "invalid_input"
	resp.ErrorMessage = message
	return resp, nil
}

func sonarqubeAPIError(resp *nats.ServiceResponse, action string, err error) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusError
	resp.ErrorCode = "sonarqube_api_error"
	resp.ErrorMessage = fmt.Sprintf("Failed to %s: %v", action, err)
	return resp, nil
}

func annotateCommandSpan(span trace.Span, operation string, resp *nats.ServiceResponse, err error) {
	if span == nil {
		return
	}

	span.SetAttributes(attribute.String("workflow.operation", operation))

	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return
	}

	if resp == nil {
		span.SetStatus(codes.Error, "nil response")
		return
	}

	status := string(resp.Status)
	if status == "" {
		status = "unknown"
	}
	span.SetAttributes(
		attribute.String("workflow.response_status", status),
		attribute.String("workflow.error_code", strings.TrimSpace(resp.ErrorCode)),
	)

	if resp.Status == nats.ResponseStatusError {
		description := strings.TrimSpace(resp.ErrorMessage)
		if description == "" {
			description = "handler returned error status"
		}
		span.SetStatus(codes.Error, description)
		return
	}

	span.SetStatus(codes.Ok, "command handled")
}

func inputString(input map[string]interface{}, keys ...string) (string, bool) {
	for _, key := range keys {
		raw, exists := input[key]
		if !exists || raw == nil {
			continue
		}

		switch v := raw.(type) {
		case string:
			if strings.TrimSpace(v) == "" {
				continue
			}
			return v, true
		case int:
			return strconv.Itoa(v), true
		case int8:
			return strconv.Itoa(int(v)), true
		case int16:
			return strconv.Itoa(int(v)), true
		case int32:
			return strconv.Itoa(int(v)), true
		case int64:
			return strconv.FormatInt(v, 10), true
		case float32:
			if math.Trunc(float64(v)) == float64(v) {
				return strconv.Itoa(int(v)), true
			}
		case float64:
			if math.Trunc(v) == v {
				return strconv.Itoa(int(v)), true
			}
		default:
			s := strings.TrimSpace(fmt.Sprintf("%v", v))
			if s != "" && s != "<nil>" {
				return s, true
			}
		}
	}

	return "", false
}

func inputStringSlice(input map[string]interface{}, keys ...string) ([]string, bool) {
	for _, key := range keys {
		raw, exists := input[key]
		if !exists || raw == nil {
			continue
		}

		switch v := raw.(type) {
		case []string:
			out := make([]string, 0, len(v))
			for _, item := range v {
				item = strings.TrimSpace(item)
				if item != "" {
					out = append(out, item)
				}
			}
			return out, len(out) > 0
		case []interface{}:
			out := make([]string, 0, len(v))
			for _, item := range v {
				value := strings.TrimSpace(fmt.Sprintf("%v", item))
				if value != "" && value != "<nil>" {
					out = append(out, value)
				}
			}
			return out, len(out) > 0
		case string:
			parts := strings.Split(v, ",")
			out := make([]string, 0, len(parts))
			for _, part := range parts {
				item := strings.TrimSpace(part)
				if item != "" {
					out = append(out, item)
				}
			}
			return out, len(out) > 0
		}
	}

	return nil, false
}

func normalizeOperation(operation string) string {
	normalized := strings.ToLower(strings.TrimSpace(operation))
	switch normalized {
	case "initteamenvironment", "initializeteamenvironment":
		return "init_team_environment"
	case "creategroup":
		return "create_group"
	case "setglobalpermissions":
		return "set_global_permissions"
	case "createpermissiontemplate":
		return "create_permission_template"
	case "healthcheck":
		return "health_check"
	default:
		return normalized
	}
}

func requiresSonarQubeClient(operation string) bool {
	switch operation {
	case "init_team_environment",
		"create_group",
		"set_global_permissions",
		"create_permission_template":
		return true
	default:
		return false
	}
}

func validateName(name, fieldName string) error {
	if !validNameRegex.MatchString(name) {
		return fmt.Errorf("%s must start and end with alphanumeric, contain only alphanumeric, underscore or hyphen", fieldName)
	}
	if len(name) > 128 {
		return fmt.Errorf("%s must not exceed 128 characters", fieldName)
	}
	return nil
}
