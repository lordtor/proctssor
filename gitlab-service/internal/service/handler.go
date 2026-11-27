package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitlab-service/internal/nats"

	"github.com/rs/zerolog"
	"github.com/xanzy/go-gitlab"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Handler handles GitLab service commands.
type Handler struct {
	gitlabClient *GitLabClient
	logger       *zerolog.Logger
}

var handlerTracer = otel.Tracer("gitlab-service/handler")

const (
	defaultValuesProjectPath  = "values"
	defaultValuesTemplateType = "template-service"
	defaultValuesDomain       = "svc.kubetest.local"
)

type valuesBootstrapConfig struct {
	GroupID            int
	GroupPath          string
	ProjectPath        string
	ProjectName        string
	ProjectDescription string
	ProjectVisibility  string
	RootNamespace      string
	Domain             string
	TemplateType       string
}

type ensuredValuesProject struct {
	Project          *gitlab.Project
	Created          bool
	BootstrapApplied bool
	BootstrapBranch  string
	TemplateType     string
	Domain           string
	RootNamespace    string
}

// NewHandler creates a new GitLab service handler.
func NewHandler(gitlabClient *GitLabClient, logger *zerolog.Logger) *Handler {
	return &Handler{
		gitlabClient: gitlabClient,
		logger:       logger,
	}
}

// GitLabClient returns the configured GitLab client.
func (h *Handler) GitLabClient() *GitLabClient { return h.gitlabClient }

// HandleCommand processes a workflow command and returns a response.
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

	if requiresGitLabClient(op) && h.gitlabClient == nil {
		resp.Status = nats.ResponseStatusError
		resp.ErrorCode = "gitlab_client_unavailable"
		resp.ErrorMessage = "gitlab client is not configured"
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
	case "create_mr":
		result, err = h.handleCreateMR(ctx, cmd, resp)
	case "get_project":
		result, err = h.handleGetProject(ctx, cmd, resp)
	case "create_issue":
		result, err = h.handleCreateIssue(ctx, cmd, resp)
	case "get_issue":
		result, err = h.handleGetIssue(ctx, cmd, resp)
	case "add_comment":
		result, err = h.handleAddComment(ctx, cmd, resp)
	case "create_pipeline":
		result, err = h.handleCreatePipeline(ctx, cmd, resp)
	case "get_commit_status":
		result, err = h.handleGetCommitStatus(ctx, cmd, resp)
	case "get_merge_request":
		result, err = h.handleGetMergeRequest(ctx, cmd, resp)
	case "approve_merge_request":
		result, err = h.handleApproveMR(ctx, cmd, resp)
	case "create_group":
		result, err = h.handleCreateGroup(ctx, cmd, resp)
	case "ensure_group":
		result, err = h.handleEnsureGroup(ctx, cmd, resp)
	case "ensure_values_project_from_template":
		result, err = h.handleEnsureValuesProjectFromTemplate(ctx, cmd, resp)
	case "ensure_values_project":
		result, err = h.handleEnsureValuesProjectFromTemplate(ctx, cmd, resp)
	case "assign_group_members_by_email":
		result, err = h.handleAssignGroupMembersByEmail(ctx, cmd, resp)
	case "init_environment":
		result, err = h.handleInitEnvironment(ctx, cmd, resp)
	case "add_member_to_group":
		result, err = h.handleAddMemberToGroup(ctx, cmd, resp)
	case "fork_project":
		result, err = h.handleForkProject(ctx, cmd, resp)
	case "delete_fork_relation":
		result, err = h.handleDeleteForkRelation(ctx, cmd, resp)
	case "get_group_id_by_name":
		result, err = h.handleGetGroupIDByName(ctx, cmd, resp)
	case "get_user_id_by_email":
		result, err = h.handleGetUserIDByEmail(ctx, cmd, resp)
	case "create_group_access_token":
		result, err = h.handleCreateGroupAccessToken(ctx, cmd, resp)
	case "pull_mirror_project":
		result, err = h.handlePullMirrorProject(ctx, cmd, resp)
	case "share_project_with_group":
		result, err = h.handleShareProjectWithGroup(ctx, cmd, resp)
	case "share_group_with_group":
		result, err = h.handleShareGroupWithGroup(ctx, cmd, resp)
	case "create_group_variable":
		result, err = h.handleCreateGroupVariable(ctx, cmd, resp)
	case "upsert_repository_files":
		result, err = h.handleUpsertRepositoryFiles(ctx, cmd, resp)
	case "generate_and_push_values_template":
		result, err = h.handleGenerateAndPushValuesTemplate(ctx, cmd, resp)
	case "create_project":
		result, err = h.handleCreateProject(ctx, cmd, resp)
	case "create_project_from_template":
		result, err = h.handleCreateProjectFromTemplate(ctx, cmd, resp)
	case "create_project_mirror":
		result, err = h.handleCreateProjectMirror(ctx, cmd, resp)
	case "update_project_mirror":
		result, err = h.handleUpdateProjectMirror(ctx, cmd, resp)
	case "list_project_mirrors":
		result, err = h.handleListProjectMirrors(ctx, cmd, resp)
	case "delete_project_mirror":
		result, err = h.handleDeleteProjectMirror(ctx, cmd, resp)
	case "build_authenticated_url":
		result, err = h.handleBuildAuthenticatedURL(ctx, cmd, resp)
	case "health_check":
		result, err = h.handleHealthCheck(ctx, cmd, resp)
	case "encode_base64":
		result, err = h.handleEncodeBase64(ctx, cmd, resp)
	case "decode_base64":
		result, err = h.handleDecodeBase64(ctx, cmd, resp)
	case "compensate":
		result, err = h.handleCompensate(ctx, cmd, resp)
	default:
		result, err = h.handleUnknownOperation(ctx, op, resp)
	}

	annotateCommandSpan(span, op, result, err)
	return result, err
}

func (h *Handler) handleCompensate(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"compensated": true,
		"service":     "gitlab-service",
	}
	return resp, nil
}

func (h *Handler) handleEcho(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	message, _ := cmd.InputVariables["message"].(string)
	if message == "" {
		message = "echo from gitlab-service"
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"echo":      message,
		"service":   "gitlab-service",
		"timestamp": time.Now().Unix(),
	}

	if h.logger != nil {
		h.logger.Debug().Str("echo", message).Msg("echo")
	}
	return resp, nil
}

func (h *Handler) handleInfo(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"service_name": "gitlab-service",
		"version":      "1.0.0",
		"operations": []string{
			"echo", "info", "health_check", "compensate", "encode_base64", "decode_base64",
			"ensure_group", "ensure_values_project_from_template", "create_group",
			"create_project", "create_project_from_template", "fork_project",
			"create_mr", "get_merge_request", "approve_merge_request",
			"create_group_access_token", "create_group_variable",
			"assign_group_members_by_email", "add_member_to_group",
			"create_pipeline", "build_authenticated_url",
			"create_project_mirror", "update_project_mirror",
		},
		"timestamp": time.Now().Unix(),
	}

	return resp, nil
}

func (h *Handler) handleCreateMR(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	sourceBranch, ok := inputString(cmd.InputVariables, "source_branch", "sourceBranch")
	if !ok {
		return invalidInput(resp, "source_branch is required")
	}

	targetBranch, ok := inputString(cmd.InputVariables, "target_branch", "targetBranch")
	if !ok {
		targetBranch = "main"
	}

	title, ok := inputString(cmd.InputVariables, "title")
	if !ok {
		title = fmt.Sprintf("Merge request from %s", sourceBranch)
	}

	description, _ := inputString(cmd.InputVariables, "description")

	mr, err := h.gitlabClient.CreateMergeRequest(ctx, projectID, sourceBranch, targetBranch, title, description)
	if err != nil {
		return gitlabAPIError(resp, "create merge request", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"merge_request_iid": mr.IID,
		"merge_request_id":  mr.ID,
		"merge_request_url": mr.WebURL,
		"state":             mr.State,
	}

	if h.logger != nil {
		h.logger.Info().
			Int("mr_iid", mr.IID).
			Str("project_id", projectID).
			Msg("Created merge request")
	}
	return resp, nil
}

func (h *Handler) handleGetProject(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	project, err := h.gitlabClient.GetProject(ctx, projectID)
	if err != nil {
		return gitlabAPIError(resp, "get project", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":                  project.ID,
		"project_name":                project.Name,
		"project_path":                project.Path,
		"project_path_with_namespace": project.PathWithNamespace,
		"project_web_url":             project.WebURL,
		"default_branch":              project.DefaultBranch,
	}

	return resp, nil
}

func (h *Handler) handleCreateIssue(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	title, ok := inputString(cmd.InputVariables, "title")
	if !ok {
		return invalidInput(resp, "title is required")
	}

	description, _ := inputString(cmd.InputVariables, "description")
	labels, _ := inputString(cmd.InputVariables, "labels")

	// Повтор команды не должен заводить вторую задачу с тем же заголовком:
	// движок ретраит доставку, а заведённую задачу не отозвать. Ищем перед
	// созданием — та же семантика, что у ensure_*-действий. Ошибку поиска не
	// считаем отказом: лучше дубликат, чем несработавшее действие.
	if existing, err := h.gitlabClient.FindIssueByTitle(ctx, projectID, title); err == nil && existing != nil {
		resp.Status = nats.ResponseStatusSuccess
		resp.OutputVariables = map[string]interface{}{
			"issue_id":         existing.ID,
			"issue_iid":        existing.IID,
			"issue_url":        existing.WebURL,
			"issue_state":      existing.State,
			"issue_title":      existing.Title,
			"issue_created":    false,
			"issue_preexisted": true,
		}
		return resp, nil
	}

	issue, err := h.gitlabClient.CreateIssue(ctx, projectID, title, description, labels)
	if err != nil {
		return gitlabAPIError(resp, "create issue", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"issue_id":         issue.ID,
		"issue_iid":        issue.IID,
		"issue_url":        issue.WebURL,
		"issue_state":      issue.State,
		"issue_title":      issue.Title,
		"issue_created":    true,
		"issue_preexisted": false,
	}

	return resp, nil
}

func (h *Handler) handleGetIssue(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	issueIID, ok := inputInt(cmd.InputVariables, "issue_iid", "issueId")
	if !ok {
		return invalidInput(resp, "issue_iid is required")
	}

	issue, err := h.gitlabClient.GetIssue(ctx, projectID, issueIID)
	if err != nil {
		return gitlabAPIError(resp, "get issue", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"issue_id":    issue.ID,
		"issue_iid":   issue.IID,
		"issue_url":   issue.WebURL,
		"issue_state": issue.State,
		"issue_title": issue.Title,
		"issue_desc":  issue.Description,
	}

	return resp, nil
}

func (h *Handler) handleAddComment(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	body, ok := inputString(cmd.InputVariables, "body")
	if !ok {
		return invalidInput(resp, "body is required")
	}

	issueIID, hasIssue := inputInt(cmd.InputVariables, "issue_iid", "issueId")
	mrIID, hasMR := inputInt(cmd.InputVariables, "mr_iid", "merge_request_iid", "mrId")

	if !hasIssue && !hasMR {
		return invalidInput(resp, "either issue_iid or mr_iid is required")
	}

	// Повтор команды не должен оставить второй такой же комментарий: движок
	// ретраит доставку, а удалить лишний комментарий нельзя. Помечаем тело
	// невидимым маркером с идентификатором команды и ищем его перед отправкой.
	// Без идентификатора маркера нет — работаем как раньше.
	marker := commandMarker(cmd.CommandID)
	if marker != "" {
		var (
			existing *gitlab.Note
			err      error
		)
		if hasIssue {
			existing, err = h.gitlabClient.FindIssueCommentByMarker(ctx, projectID, issueIID, marker)
		} else {
			existing, err = h.gitlabClient.FindMRCommentByMarker(ctx, projectID, mrIID, marker)
		}
		if err == nil && existing != nil {
			resp.Status = nats.ResponseStatusSuccess
			resp.OutputVariables = map[string]interface{}{
				"comment_added":      true,
				"comment_id":         existing.ID,
				"comment_preexisted": true,
			}
			return resp, nil
		}
		body += "\n\n" + marker
	}

	var (
		note *gitlab.Note
		err  error
	)
	if hasIssue {
		note, err = h.gitlabClient.AddIssueComment(ctx, projectID, issueIID, body)
	} else {
		note, err = h.gitlabClient.AddMRComment(ctx, projectID, mrIID, body)
	}

	if err != nil {
		return gitlabAPIError(resp, "add comment", err)
	}

	output := map[string]interface{}{
		"comment_added":      true,
		"comment_preexisted": false,
	}
	if note != nil {
		output["comment_id"] = note.ID
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = output

	return resp, nil
}

// commandMarker собирает невидимый в отрендеренном markdown маркер с
// идентификатором команды. Пустой идентификатор отслеживать нельзя: маркер
// сошёлся бы у всех таких команд, и второй комментарий не появился бы вовсе.
func commandMarker(commandID string) string {
	commandID = strings.TrimSpace(commandID)
	if commandID == "" {
		return ""
	}
	return "<!-- wf-command:" + commandID + " -->"
}

func (h *Handler) handleCreatePipeline(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	ref, ok := inputString(cmd.InputVariables, "ref")
	if !ok {
		ref = "main"
	}

	variables := make(map[string]string)
	if vars, ok := cmd.InputVariables["variables"].(map[string]interface{}); ok {
		for k, v := range vars {
			if s, ok := v.(string); ok {
				variables[k] = s
			}
		}
	}
	if vars, ok := cmd.InputVariables["variables"].(map[string]string); ok {
		for k, v := range vars {
			variables[k] = v
		}
	}

	pipeline, err := h.gitlabClient.CreatePipeline(ctx, projectID, ref, variables)
	if err != nil {
		return gitlabAPIError(resp, "create pipeline", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"pipeline_id":      pipeline.ID,
		"pipeline_status":  pipeline.Status,
		"pipeline_web_url": pipeline.WebURL,
	}

	return resp, nil
}

func (h *Handler) handleGetCommitStatus(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	sha, ok := inputString(cmd.InputVariables, "sha")
	if !ok {
		return invalidInput(resp, "sha is required")
	}

	statuses, err := h.gitlabClient.GetCommitStatuses(ctx, projectID, sha)
	if err != nil {
		return gitlabAPIError(resp, "get commit status", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"commit_sha":      sha,
		"commit_statuses": statuses,
	}

	return resp, nil
}

func (h *Handler) handleGetMergeRequest(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	mrIID, ok := inputInt(cmd.InputVariables, "mr_iid", "merge_request_iid", "mrId")
	if !ok {
		return invalidInput(resp, "mr_iid is required")
	}

	mr, err := h.gitlabClient.GetMergeRequest(ctx, projectID, mrIID)
	if err != nil {
		return gitlabAPIError(resp, "get merge request", err)
	}

	mergedBy := ""
	if mr.MergedBy != nil {
		mergedBy = mr.MergedBy.Username
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"mr_id":            mr.ID,
		"mr_iid":           mr.IID,
		"mr_title":         mr.Title,
		"mr_state":         mr.State,
		"mr_web_url":       mr.WebURL,
		"mr_source_branch": mr.SourceBranch,
		"mr_target_branch": mr.TargetBranch,
		"mr_merged_by":     mergedBy,
		"mr_merged_at":     mr.MergedAt,
		"mr_has_conflicts": mr.HasConflicts,
	}

	return resp, nil
}

func (h *Handler) handleApproveMR(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputString(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	mrIID, ok := inputInt(cmd.InputVariables, "mr_iid", "merge_request_iid", "mrId")
	if !ok {
		return invalidInput(resp, "mr_iid is required")
	}

	err := h.gitlabClient.ApproveMergeRequest(ctx, projectID, mrIID)
	if err != nil {
		return gitlabAPIError(resp, "approve merge request", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"mr_approved": true,
	}

	return resp, nil
}

func (h *Handler) handleCreateGroup(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupName, ok := inputString(cmd.InputVariables, "group_name", "groupName")
	if !ok {
		return invalidInput(resp, "group_name is required")
	}

	groupPath, ok := inputString(cmd.InputVariables, "group_path", "groupPath")
	if !ok {
		groupPath = toGroupPath(groupName)
	}

	group, err := h.gitlabClient.CreateGroup(ctx, groupName, groupPath)
	if err != nil {
		return gitlabAPIError(resp, "create group", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":         group.ID,
		"group_name":       group.Name,
		"group_path":       group.Path,
		"group_full_path":  group.FullPath,
		"group_visibility": group.Visibility,
		"group_web_url":    group.WebURL,
	}

	return resp, nil
}

func (h *Handler) handleEnsureGroup(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupName, ok := inputString(cmd.InputVariables, "group_name", "groupName")
	if !ok {
		return invalidInput(resp, "group_name is required")
	}

	groupPath, ok := inputString(cmd.InputVariables, "group_path", "groupPath")
	if !ok {
		groupPath = toGroupPath(groupName)
	}

	groupID, err := h.gitlabClient.GetGroupIDByName(ctx, groupName)
	if err == nil {
		resp.Status = nats.ResponseStatusSuccess
		resp.OutputVariables = map[string]interface{}{
			"group_id":         groupID,
			"group_name":       groupName,
			"group_path":       groupPath,
			"group_created":    false,
			"group_preexisted": true,
		}
		return resp, nil
	}

	if !isGroupNotFoundError(err) {
		return gitlabAPIError(resp, "ensure group", err)
	}

	group, err := h.gitlabClient.CreateGroup(ctx, groupName, groupPath)
	if err != nil {
		return gitlabAPIError(resp, "ensure group", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":         group.ID,
		"group_name":       group.Name,
		"group_path":       group.Path,
		"group_full_path":  group.FullPath,
		"group_visibility": group.Visibility,
		"group_web_url":    group.WebURL,
		"group_created":    true,
		"group_preexisted": false,
	}

	return resp, nil
}

func (h *Handler) handleAddMemberToGroup(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	userID, ok := inputInt(cmd.InputVariables, "user_id", "userId")
	if !ok {
		return invalidInput(resp, "user_id is required")
	}

	permissionLevel, ok := inputInt(cmd.InputVariables, "permission_level", "permission")
	if !ok {
		permissionLevel = 30
	}

	member, err := h.gitlabClient.UpsertMemberInGroup(ctx, groupID, userID, permissionLevel)
	if err != nil {
		return gitlabAPIError(resp, "add member to group", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":         groupID,
		"user_id":          member.ID,
		"username":         member.Username,
		"name":             member.Name,
		"state":            member.State,
		"email":            member.Email,
		"assigned_access":  member.AccessLevel,
		"permission_level": permissionLevel,
	}

	return resp, nil
}

func (h *Handler) handleInitEnvironment(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	if h.logger != nil {
		h.logger.Info().
			Str("operation", "init_environment").
			Msg("Processing command")
	}

	groupName, ok := inputString(cmd.InputVariables, "group_name", "groupName", "team_name", "teamName")
	if !ok {
		return invalidInput(resp, "group_name is required")
	}
	groupName = strings.TrimSpace(groupName)

	if h.logger != nil {
		h.logger.Debug().Str("group_name", groupName).Msg("Initializing environment")
	}

	groupPath, ok := inputString(cmd.InputVariables, "group_path", "groupPath")
	if !ok {
		groupPath = toGroupPath(groupName)
	}

	var (
		group        *gitlab.Group
		groupID      int
		groupCreated bool
	)

	if existing, err := h.gitlabClient.GetGroupByPath(ctx, groupPath); err == nil && existing != nil {
		group = existing
		groupID = existing.ID
	} else if err != nil && !isGitLabNotFoundError(err) {
		return gitlabAPIError(resp, "resolve group by path", err)
	} else {
		group, err = h.gitlabClient.CreateGroup(ctx, groupName, groupPath)
		if err != nil {
			return gitlabAPIError(resp, "create group", err)
		}
		groupID = group.ID
		groupCreated = true
	}

	if group != nil && strings.TrimSpace(group.Path) != "" {
		groupPath = group.Path
	}

	valuesCfg, invalidMessage := parseValuesBootstrapConfig(cmd.InputVariables, groupID, groupPath)
	if invalidMessage != "" {
		return invalidInput(resp, invalidMessage)
	}
	valuesProjectState, err := h.ensureValuesProject(ctx, valuesCfg)
	if err != nil {
		return gitlabAPIError(resp, "ensure values project", err)
	}

	maintainerEmails := parseEmailInput(cmd.InputVariables, "maintainer_emails", "maintainerEmails")
	developerEmails := parseEmailInput(cmd.InputVariables, "developer_emails", "developerEmails")

	maintainersAdded := make([]string, 0, len(maintainerEmails))
	developersAdded := make([]string, 0, len(developerEmails))
	skippedEmails := make([]string, 0)
	seenSkipped := map[string]struct{}{}
	maintainerSet := make(map[string]struct{}, len(maintainerEmails))

	for _, email := range maintainerEmails {
		maintainerSet[email] = struct{}{}

		userID, err := h.gitlabClient.GetUserIDByEmail(ctx, email)
		if err != nil {
			if isGitLabNotFoundError(err) {
				if _, exists := seenSkipped[email]; !exists {
					skippedEmails = append(skippedEmails, email)
					seenSkipped[email] = struct{}{}
				}
				continue
			}
			return gitlabAPIError(resp, "resolve maintainer by email", err)
		}

		if _, err := h.gitlabClient.UpsertMemberInGroup(ctx, groupID, userID, int(gitlab.MaintainerPermissions)); err != nil {
			return gitlabAPIError(resp, "upsert maintainer membership", err)
		}

		maintainersAdded = append(maintainersAdded, email)
	}

	for _, email := range developerEmails {
		if _, isMaintainer := maintainerSet[email]; isMaintainer {
			continue
		}

		userID, err := h.gitlabClient.GetUserIDByEmail(ctx, email)
		if err != nil {
			if isGitLabNotFoundError(err) {
				if _, exists := seenSkipped[email]; !exists {
					skippedEmails = append(skippedEmails, email)
					seenSkipped[email] = struct{}{}
				}
				continue
			}
			return gitlabAPIError(resp, "resolve developer by email", err)
		}

		if _, err := h.gitlabClient.UpsertMemberInGroup(ctx, groupID, userID, int(gitlab.DeveloperPermissions)); err != nil {
			return gitlabAPIError(resp, "upsert developer membership", err)
		}

		developersAdded = append(developersAdded, email)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":                           groupID,
		"group_name":                         groupName,
		"group_path":                         groupPath,
		"group_full_path":                    groupPath,
		"group_created":                      groupCreated,
		"group_preexisted":                   !groupCreated,
		"values_project_id":                  valuesProjectState.Project.ID,
		"values_project_name":                valuesProjectState.Project.Name,
		"values_project_path":                valuesProjectState.Project.Path,
		"values_project_path_with_namespace": valuesProjectState.Project.PathWithNamespace,
		"values_project_web_url":             valuesProjectState.Project.WebURL,
		"values_project_created":             valuesProjectState.Created,
		"values_project_preexisted":          !valuesProjectState.Created,
		"values_project_bootstrapped":        valuesProjectState.BootstrapApplied,
		"values_bootstrap_branch":            valuesProjectState.BootstrapBranch,
		"values_template_type":               valuesProjectState.TemplateType,
		"values_domain":                      valuesProjectState.Domain,
		"values_root_namespace":              valuesProjectState.RootNamespace,
		"developers_added":                   developersAdded,
		"maintainers_added":                  maintainersAdded,
		"members_skipped_not_found":          skippedEmails,
		"members_requested_developers":       developerEmails,
		"members_requested_maintainers":      maintainerEmails,
	}

	if group != nil {
		resp.OutputVariables["group_web_url"] = group.WebURL
		resp.OutputVariables["group_visibility"] = group.Visibility
		resp.OutputVariables["group_full_path"] = group.FullPath
	}

	return resp, nil
}

func (h *Handler) handleEnsureValuesProjectFromTemplate(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId", "namespace_id", "namespaceId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	groupPath, ok := inputString(cmd.InputVariables, "group_path", "groupPath")
	if !ok {
		groupName, hasGroupName := inputString(cmd.InputVariables, "group_name", "groupName", "team_name", "teamName")
		if !hasGroupName {
			return invalidInput(resp, "group_path is required when group_name is not provided")
		}
		groupPath = toGroupPath(groupName)
	}

	valuesCfg, invalidMessage := parseValuesBootstrapConfig(cmd.InputVariables, groupID, groupPath)
	if invalidMessage != "" {
		return invalidInput(resp, invalidMessage)
	}
	valuesProjectState, err := h.ensureValuesProject(ctx, valuesCfg)
	if err != nil {
		return gitlabAPIError(resp, "ensure values project", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":                           groupID,
		"group_path":                         groupPath,
		"values_project_id":                  valuesProjectState.Project.ID,
		"values_project_name":                valuesProjectState.Project.Name,
		"values_project_path":                valuesProjectState.Project.Path,
		"values_project_path_with_namespace": valuesProjectState.Project.PathWithNamespace,
		"values_project_web_url":             valuesProjectState.Project.WebURL,
		"values_project_created":             valuesProjectState.Created,
		"values_project_preexisted":          !valuesProjectState.Created,
		"values_project_bootstrapped":        valuesProjectState.BootstrapApplied,
		"values_bootstrap_branch":            valuesProjectState.BootstrapBranch,
		"values_template_type":               valuesProjectState.TemplateType,
		"values_domain":                      valuesProjectState.Domain,
		"values_root_namespace":              valuesProjectState.RootNamespace,
	}

	return resp, nil
}

func parseValuesBootstrapConfig(input map[string]interface{}, groupID int, groupPath string) (*valuesBootstrapConfig, string) {
	valuesProjectPath, ok := inputString(input, "values_project_path", "valuesProjectPath")
	if !ok {
		valuesProjectPath = defaultValuesProjectPath
	}
	valuesProjectPath = toGroupPath(valuesProjectPath)

	valuesProjectName, ok := inputString(input, "values_project_name", "valuesProjectName")
	if !ok {
		valuesProjectName = valuesProjectPath
	}

	valuesDescription, _ := inputString(input, "values_description", "valuesDescription")

	valuesVisibility, _ := inputString(input, "values_visibility", "valuesVisibility", "visibility")
	valuesVisibility, visibilityOK := normalizeVisibility(valuesVisibility)
	if !visibilityOK {
		return nil, "values_visibility must be one of: private, internal, public"
	}

	rootNamespace, ok := inputString(
		input,
		"root_namespace",
		"rootNamespace",
		"team_name",
		"teamName",
		"group_name",
		"groupName",
		"group_path",
		"groupPath",
	)
	if !ok {
		rootNamespace = groupPath
	}
	rootNamespace = toGroupPath(rootNamespace)
	if rootNamespace == "" {
		return nil, "root_namespace is required"
	}

	domain, ok := inputString(input, "domain", "values_domain", "valuesDomain", "cluster_domain", "clusterDomain")
	if !ok {
		domain = defaultValuesDomain
	}
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return nil, "domain must not be empty"
	}

	templateType, ok := inputString(input, "values_template_type", "valuesTemplateType", "template_type", "templateType")
	if !ok {
		templateType, _ = inputString(input, "values_template_name", "valuesTemplateName")
	}
	templateType = normalizeValuesTemplateType(templateType)
	if templateType == "" {
		return nil, "values_template_type must be one of: template-service"
	}

	return &valuesBootstrapConfig{
		GroupID:            groupID,
		GroupPath:          groupPath,
		ProjectPath:        valuesProjectPath,
		ProjectName:        valuesProjectName,
		ProjectDescription: valuesDescription,
		ProjectVisibility:  valuesVisibility,
		RootNamespace:      rootNamespace,
		Domain:             domain,
		TemplateType:       templateType,
	}, ""
}

func (h *Handler) ensureValuesProject(ctx context.Context, cfg *valuesBootstrapConfig) (*ensuredValuesProject, error) {
	if cfg == nil {
		return nil, fmt.Errorf("values bootstrap config is required")
	}

	projectPathWithNamespace := fmt.Sprintf("%s/%s", cfg.GroupPath, cfg.ProjectPath)
	valuesProject, err := h.gitlabClient.GetProject(ctx, projectPathWithNamespace)
	valuesProjectCreated := false
	if err != nil {
		if !isGitLabNotFoundError(err) {
			return nil, fmt.Errorf("check values project: %w", err)
		}

		valuesProject, err = h.gitlabClient.CreateProject(
			ctx,
			cfg.GroupID,
			cfg.ProjectName,
			cfg.ProjectPath,
			cfg.ProjectDescription,
			cfg.ProjectVisibility,
			true,
			nil,
		)
		if err != nil {
			return nil, fmt.Errorf("create values project: %w", err)
		}
		valuesProjectCreated = true
	}

	branch := strings.TrimSpace(valuesProject.DefaultBranch)
	if branch == "" {
		branch, err = h.gitlabClient.ProjectDefaultBranch(ctx, valuesProject.ID)
		if err != nil {
			return nil, fmt.Errorf("resolve default branch: %w", err)
		}
	}

	files, err := buildValuesTemplateFiles(cfg.TemplateType, cfg.RootNamespace, cfg.Domain)
	if err != nil {
		return nil, err
	}

	deletePaths := []string{"argocd/.gitkeep"}
	if valuesProjectCreated {
		deletePaths = append(deletePaths, "README.md")
	}

	bootstrapApplied, err := h.gitlabClient.UpsertRepositoryFiles(
		ctx,
		valuesProject.ID,
		branch,
		fmt.Sprintf("chore: bootstrap values structure for %s", cfg.RootNamespace),
		files,
		deletePaths,
	)
	if err != nil {
		return nil, fmt.Errorf("bootstrap values repository: %w", err)
	}

	return &ensuredValuesProject{
		Project:          valuesProject,
		Created:          valuesProjectCreated,
		BootstrapApplied: bootstrapApplied,
		BootstrapBranch:  branch,
		TemplateType:     cfg.TemplateType,
		Domain:           cfg.Domain,
		RootNamespace:    cfg.RootNamespace,
	}, nil
}

func buildValuesTemplateFiles(templateType, rootNamespace, domain string) (map[string]string, error) {
	switch templateType {
	case "template-service":
		return map[string]string{
			fmt.Sprintf("argocd/%s/.gitkeep", rootNamespace): "",
			"values/banksoyuz/cldx/_ns/values.yaml": fmt.Sprintf(`---
reloader:
  enabled: false
clusterName: &clusterName devzone
clusterDomain: &clusterDomain svc.kubetest.local
_global:
  repo:
    host: "repo.%s"
  keycloak:
    url: "https://auth.%s"
  vault:
    url: "https://vault.%s"
  minio:
    url: "https://minio.%s"
  argocd:
    url: "https://argocd.%s"
env: {}
team:
  enabled: false
ingressClass: nginx
ingress:
  enabled: false
environment: &environment dev
vaultAddress: "https://vault.%s"
vault:
  address: "https://vault.%s"
  vaultKubernetesMountPath: *clusterName
  csi:
    filesToEnv: false
    valuesToEnv: true
    mountPath: /mnt/secrets-files
    filesDecodeImage: "docker-infra.repo.%s/infra/docker/infra-rocky8:1.0.3"
ChartMsMetrics:
  enabled: true
commonAnnotations: &commonAnnotations
  vault.security.banzaicloud.io/vault-addr: "https://vault.%s"
  vault.security.banzaicloud.io/vault-path: *clusterName
commonLabels: &commonLabels
  app.kubernetes.io/cluster: *clusterName
`, domain, domain, domain, domain, domain, domain, domain, domain, domain),
			fmt.Sprintf("values/banksoyuz/cldx/_ns/%s-dev/values.yaml", rootNamespace): fmt.Sprintf(`---
forceRedeploy: false
team:
  enabled: true
  name: &commandName %s
environment: &environment dev
nodeAffinity:
  enabled: true
  matchExpressionsKey: "ingobank.ru/team-%s"
  matchExpressionsValues: "enabled"
ingressClass: nginx
ingress:
  enabled: false
commonAnnotations: &commonAnnotations
  vault.security.banzaicloud.io/vault-skip-verify: "true"
  vault.security.banzaicloud.io/vault-agent: "false"
  vault.security.banzaicloud.io/vault-auth-method: "kubernetes"
  vault.security.banzaicloud.io/enable-json-log: "true"
  vault.security.banzaicloud.io/vault-agent: "true"
  vault.security.banzaicloud.io/vault-role: "%s.%s-dev"
podAnnotations: *commonAnnotations
primary:
  podAnnotations: *commonAnnotations
server:
  podAnnotations: *commonAnnotations
  secretAnnotations: *commonAnnotations
  frontend:
    podAnnotations: *commonAnnotations
  history:
    podAnnotations: *commonAnnotations
  matching:
    podAnnotations: *commonAnnotations
  worker:
    podAnnotations: *commonAnnotations
admintools:
  podAnnotations: *commonAnnotations
web:
  podAnnotations: *commonAnnotations
commonLabels: &commonLabels
  app.kubernetes.io/environment: *environment
  app.kubernetes.io/command: *commandName
secretAnnotations: *commonAnnotations
serviceAccount:
  annotations: *commonAnnotations
labels: *commonLabels
app:
  labels: *commonLabels
  annotations: *commonAnnotations
annotations: *commonAnnotations
csi:
  pod:
    extraLabels: *commonLabels
`, rootNamespace, rootNamespace, rootNamespace, rootNamespace),
			fmt.Sprintf("values/banksoyuz/cldx/_projects/%s/template-service/%s-dev/values.yaml", rootNamespace, rootNamespace): `---
fullnameOverride: template-service
priorityClassName: medium-priority
ports:
  - name: http
    port: 8080
    protocol: TCP
resources:
  limits:
    cpu: 500m
    memory: 512Mi
  requests:
    cpu: 200m
    memory: 128Mi
securityContext:
  runAsNonRoot: false
startupProbe:
  httpGet:
    path: /healthz
    port: http
  failureThreshold: 60
  periodSeconds: 20
readinessProbe:
  httpGet:
    path: /healthz
    port: http
  periodSeconds: 10
  failureThreshold: 2
livenessProbe:
  httpGet:
    path: /healthz
    port: http
  periodSeconds: 10
  failureThreshold: 2
`,
			fmt.Sprintf("values/banksoyuz/cldx/_projects/%s/template-service/%s-dev/values-ingress.yaml", rootNamespace, rootNamespace): fmt.Sprintf(`---
ingress:
  enabled: true
  servicePort: 8080
  backend:
    enabled: true
    hosts:
      - template-service-%s-dev.%s
    paths:
      - /
  annotations:
    nginx.ingress.kubernetes.io/enable-opentelemetry: "true"
    nginx.ingress.kubernetes.io/opentracing-trust-incoming-span: "true"
env:
  APP: artifactory-api
  LOG_LEVEL: debug
vault:
  csi:
    enabled: true
    values:
      - ARTIFACTORY_DEV_KEY
      - ARTIFACTORY_PROD_KEY
`, rootNamespace, domain),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported values template type: %s", templateType)
	}
}

func normalizeValuesTemplateType(templateType string) string {
	normalized := strings.ToLower(strings.TrimSpace(templateType))
	switch normalized {
	case "", "values", "template-service", "template_service", "template-service-v1", "template_service_v1":
		return defaultValuesTemplateType
	default:
		return ""
	}
}

func (h *Handler) handleAssignGroupMembersByEmail(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	maintainerEmails := parseEmailInput(cmd.InputVariables, "maintainer_emails", "maintainerEmails")
	developerEmails := parseEmailInput(cmd.InputVariables, "developer_emails", "developerEmails")

	maintainersAdded := make([]string, 0, len(maintainerEmails))
	developersAdded := make([]string, 0, len(developerEmails))
	skippedEmails := make([]string, 0)
	seenSkipped := map[string]struct{}{}
	maintainerSet := make(map[string]struct{}, len(maintainerEmails))

	for _, email := range maintainerEmails {
		maintainerSet[email] = struct{}{}

		userID, err := h.gitlabClient.GetUserIDByEmail(ctx, email)
		if err != nil {
			if isGitLabNotFoundError(err) {
				if _, exists := seenSkipped[email]; !exists {
					skippedEmails = append(skippedEmails, email)
					seenSkipped[email] = struct{}{}
				}
				continue
			}
			return gitlabAPIError(resp, "resolve maintainer by email", err)
		}

		if _, err := h.gitlabClient.UpsertMemberInGroup(ctx, groupID, userID, int(gitlab.MaintainerPermissions)); err != nil {
			return gitlabAPIError(resp, "upsert maintainer membership", err)
		}

		maintainersAdded = append(maintainersAdded, email)
	}

	for _, email := range developerEmails {
		if _, isMaintainer := maintainerSet[email]; isMaintainer {
			continue
		}

		userID, err := h.gitlabClient.GetUserIDByEmail(ctx, email)
		if err != nil {
			if isGitLabNotFoundError(err) {
				if _, exists := seenSkipped[email]; !exists {
					skippedEmails = append(skippedEmails, email)
					seenSkipped[email] = struct{}{}
				}
				continue
			}
			return gitlabAPIError(resp, "resolve developer by email", err)
		}

		if _, err := h.gitlabClient.UpsertMemberInGroup(ctx, groupID, userID, int(gitlab.DeveloperPermissions)); err != nil {
			return gitlabAPIError(resp, "upsert developer membership", err)
		}

		developersAdded = append(developersAdded, email)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":                      groupID,
		"developers_added":              developersAdded,
		"maintainers_added":             maintainersAdded,
		"members_skipped_not_found":     skippedEmails,
		"members_requested_developers":  developerEmails,
		"members_requested_maintainers": maintainerEmails,
	}

	return resp, nil
}

func (h *Handler) handleForkProject(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	namespaceID, ok := inputInt(cmd.InputVariables, "namespace_id", "namespaceId")
	if !ok {
		return invalidInput(resp, "namespace_id is required")
	}

	newProjectName, ok := inputString(cmd.InputVariables, "new_project_name", "newProjectName")
	if !ok {
		return invalidInput(resp, "new_project_name is required")
	}

	// Повтор команды не должен падать с «уже занято»: форк, сделанный первой
	// попыткой, никуда не делся, и движку нужен его идентификатор, а не ошибка.
	// Ошибку поиска не считаем отказом — пойдём форкать, как и раньше.
	if existing, err := h.gitlabClient.FindProjectInNamespace(ctx, namespaceID, newProjectName); err == nil && existing != nil {
		resp.Status = nats.ResponseStatusSuccess
		resp.OutputVariables = forkedProjectOutput(existing, false)
		return resp, nil
	}

	project, err := h.gitlabClient.ForkProject(ctx, projectID, namespaceID, newProjectName)
	if err != nil {
		return gitlabAPIError(resp, "fork project", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = forkedProjectOutput(project, true)

	return resp, nil
}

func forkedProjectOutput(project *gitlab.Project, created bool) map[string]interface{} {
	return map[string]interface{}{
		"project_id":                  project.ID,
		"project_name":                project.Name,
		"project_path":                project.Path,
		"project_path_with_namespace": project.PathWithNamespace,
		"project_web_url":             project.WebURL,
		"default_branch":              project.DefaultBranch,
		"project_created":             created,
		"project_preexisted":          !created,
	}
}

func (h *Handler) handleDeleteForkRelation(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	if err := h.gitlabClient.DeleteForkRelation(ctx, projectID); err != nil {
		return gitlabAPIError(resp, "delete fork relation", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":        projectID,
		"relation_deleted":  true,
		"fork_relation_set": false,
	}

	return resp, nil
}

func (h *Handler) handleGetGroupIDByName(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupName, ok := inputString(cmd.InputVariables, "group_name", "groupName")
	if !ok {
		return invalidInput(resp, "group_name is required")
	}

	groupID, err := h.gitlabClient.GetGroupIDByName(ctx, groupName)
	if err != nil {
		return gitlabAPIError(resp, "get group id by name", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_name": groupName,
		"group_id":   groupID,
	}

	return resp, nil
}

func (h *Handler) handleGetUserIDByEmail(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	email, ok := inputString(cmd.InputVariables, "email")
	if !ok {
		return invalidInput(resp, "email is required")
	}

	userID, err := h.gitlabClient.GetUserIDByEmail(ctx, email)
	if err != nil {
		return gitlabAPIError(resp, "get user id by email", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"email":   email,
		"user_id": userID,
	}

	return resp, nil
}

func (h *Handler) handleCreateGroupAccessToken(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	tokenName, ok := inputString(cmd.InputVariables, "token_name", "name")
	if !ok {
		tokenName = "workflow-token"
	}

	permissionLevel, ok := inputInt(cmd.InputVariables, "permission_level", "permission")
	if !ok {
		permissionLevel = 40
	}

	expiresAt, _ := inputString(cmd.InputVariables, "expires_at", "expiresAt")
	scopes, _ := inputStringSlice(cmd.InputVariables, "scopes")

	// Повтор команды не должен заводить второй живой токен группы: движок
	// ретраит доставку, а лишний доступ никто не отслеживает и не отзывает.
	// Секрет обработчик не возвращает в любом случае (ниже "***REDACTED***"),
	// поэтому отдать метаданные уже существующего токена ничего не теряет.
	if existing, err := h.gitlabClient.FindActiveGroupAccessToken(ctx, groupID, tokenName); err == nil && existing != nil {
		resp.Status = nats.ResponseStatusSuccess
		resp.OutputVariables = groupAccessTokenOutput(groupID, existing, false)
		return resp, nil
	}

	token, err := h.gitlabClient.CreateGroupAccessToken(ctx, groupID, tokenName, permissionLevel, scopes, expiresAt)
	if err != nil {
		return gitlabAPIError(resp, "create group access token", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = groupAccessTokenOutput(groupID, token, true)

	return resp, nil
}

// groupAccessTokenOutput собирает ответ действия. Секрет не отдаётся ни при
// создании, ни для найденного токена: GitLab возвращает его только один раз,
// и в контракте действия его нет.
func groupAccessTokenOutput(groupID int, token *gitlab.GroupAccessToken, created bool) map[string]interface{} {
	return map[string]interface{}{
		"group_id":           groupID,
		"token_id":           token.ID,
		"token_name":         token.Name,
		"token":              "***REDACTED***",
		"token_scopes":       token.Scopes,
		"token_active":       token.Active,
		"token_revoked":      token.Revoked,
		"token_expires_at":   token.ExpiresAt,
		"permission_level":   token.AccessLevel,
		"token_last_used_at": token.LastUsedAt,
		"token_created":      created,
		"token_preexisted":   !created,
	}
}

func (h *Handler) handlePullMirrorProject(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	importURL, ok := inputString(cmd.InputVariables, "import_url", "url")
	if !ok {
		return invalidInput(resp, "import_url is required")
	}

	namespaceID, ok := inputInt(cmd.InputVariables, "namespace_id", "namespaceId")
	if !ok {
		return invalidInput(resp, "namespace_id is required")
	}

	newProjectName, ok := inputString(cmd.InputVariables, "new_project_name", "newProjectName")
	if !ok {
		return invalidInput(resp, "new_project_name is required")
	}

	project, err := h.gitlabClient.PullMirrorProject(ctx, namespaceID, newProjectName, importURL)
	if err != nil {
		return gitlabAPIError(resp, "pull mirror project", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":                  project.ID,
		"project_name":                project.Name,
		"project_path_with_namespace": project.PathWithNamespace,
		"project_web_url":             project.WebURL,
		"import_url":                  redactURLCredentials(project.ImportURL),
		"import_status":               project.ImportStatus,
		"import_error":                project.ImportError,
		"mirror_enabled":              project.Mirror,
	}

	return resp, nil
}

func (h *Handler) handleShareProjectWithGroup(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	permissionLevel, ok := inputInt(cmd.InputVariables, "permission_level", "permission")
	if !ok {
		permissionLevel = 30
	}

	if err := h.gitlabClient.ShareProjectWithGroup(ctx, projectID, groupID, permissionLevel); err != nil {
		return gitlabAPIError(resp, "share project with group", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":       projectID,
		"group_id":         groupID,
		"permission_level": permissionLevel,
		"project_shared":   true,
		"share_created":    true,
	}

	return resp, nil
}

func (h *Handler) handleShareGroupWithGroup(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	sharedGroupID, ok := inputInt(cmd.InputVariables, "shared_group_id", "sharedGroupId", "target_group_id", "targetGroupId")
	if !ok {
		return invalidInput(resp, "shared_group_id is required")
	}

	permissionLevel, ok := inputInt(cmd.InputVariables, "permission_level", "permission", "access_level")
	if !ok {
		permissionLevel = 30 // Developer by default
	}

	expiresAt, _ := inputString(cmd.InputVariables, "expires_at", "expiresAt")

	if err := h.gitlabClient.ShareGroupWithGroup(ctx, groupID, sharedGroupID, permissionLevel, expiresAt); err != nil {
		return gitlabAPIError(resp, "share group with group", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":         groupID,
		"shared_group_id":  sharedGroupID,
		"permission_level": permissionLevel,
		"group_shared":     true,
		"share_created":    true,
	}

	return resp, nil
}

func (h *Handler) handleCreateGroupVariable(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	groupID, ok := inputInt(cmd.InputVariables, "group_id", "groupId")
	if !ok {
		return invalidInput(resp, "group_id is required")
	}

	key, ok := inputString(cmd.InputVariables, "key", "variable_key", "variable_name")
	if !ok {
		return invalidInput(resp, "key is required")
	}

	value, ok := inputString(cmd.InputVariables, "value", "variable_value")
	if !ok {
		return invalidInput(resp, "value is required")
	}

	environmentScope, _ := inputString(cmd.InputVariables, "environment_scope", "environmentScope", "environment")

	protected, ok := inputBool(cmd.InputVariables, "protected", "is_protected")
	if !ok {
		protected = false
	}

	masked, ok := inputBool(cmd.InputVariables, "masked", "is_masked")
	if !ok {
		masked = false
	}

	// expandable: whether the variable is expandable (default true)
	expandable, ok := inputBool(cmd.InputVariables, "expandable", "is_expandable", "raw")
	if !ok {
		expandable = true
	}

	variable, err := h.gitlabClient.CreateGroupVariable(ctx, groupID, key, value, environmentScope, protected, masked, expandable)
	if err != nil {
		return gitlabAPIError(resp, "create group variable", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"group_id":          groupID,
		"variable_key":      variable.Key,
		"variable_value":    value, // Return input value as API may mask it
		"environment_scope": variable.EnvironmentScope,
		"protected":         variable.Protected,
		"masked":            variable.Masked,
		"variable_created":  true,
	}

	return resp, nil
}

func (h *Handler) handleUpsertRepositoryFiles(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	branch, ok := inputString(cmd.InputVariables, "branch", "ref")
	if !ok {
		branch = "main"
	}

	commitMessage, ok := inputString(cmd.InputVariables, "commit_message", "commitMessage")
	if !ok {
		commitMessage = "Update files via workflow"
	}

	// Parse files map
	files := make(map[string]string)
	if filesMap, ok := cmd.InputVariables["files"].(map[string]interface{}); ok {
		for k, v := range filesMap {
			if strVal, ok := v.(string); ok {
				files[k] = strVal
			}
		}
	} else if filesMap, ok := cmd.InputVariables["files"].(map[string]string); ok {
		files = filesMap
	}

	if len(files) == 0 {
		return invalidInput(resp, "files map is required")
	}

	// Optional delete paths
	var deletePaths []string
	if paths, ok := inputStringSlice(cmd.InputVariables, "delete_paths", "deletePaths"); ok {
		deletePaths = paths
	}

	changed, err := h.gitlabClient.UpsertRepositoryFiles(ctx, projectID, branch, commitMessage, files, deletePaths)
	if err != nil {
		return gitlabAPIError(resp, "upsert repository files", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":     projectID,
		"branch":         branch,
		"files_count":    len(files),
		"files_changed":  changed,
		"commit_message": commitMessage,
	}

	return resp, nil
}

func (h *Handler) handleGenerateAndPushValuesTemplate(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	branch, ok := inputString(cmd.InputVariables, "branch", "ref")
	if !ok {
		branch = "main"
	}

	commitMessage, ok := inputString(cmd.InputVariables, "commit_message", "commitMessage")
	if !ok {
		commitMessage = "Initialize team values template"
	}

	// Required template data
	teamName, ok := inputString(cmd.InputVariables, "team_name", "teamName")
	if !ok {
		return invalidInput(resp, "team_name is required")
	}

	env, ok := inputString(cmd.InputVariables, "env", "environment")
	if !ok {
		return invalidInput(resp, "env is required")
	}

	clusterName, ok := inputString(cmd.InputVariables, "cluster_name", "clusterName")
	if !ok {
		return invalidInput(resp, "cluster_name is required")
	}

	serviceName, _ := inputString(cmd.InputVariables, "service_name", "serviceName")
	if serviceName == "" {
		serviceName = "demo"
	}

	// Build template data with defaults
	data := ValuesTemplateData{
		TeamName:          teamName,
		Env:               env,
		ClusterName:       clusterName,
		ServiceName:       serviceName,
		FullClusterName:   fmt.Sprintf("%s-%s", env, clusterName),
		Namespace:         fmt.Sprintf("%s-%s", teamName, env),
		ClusterDomain:     getStringOrDefault(cmd.InputVariables, "cluster_domain", fmt.Sprintf("%s%s.%s.svc.kubetest.local", env, clusterName, teamName)),
		RepoURL:           getStringOrDefault(cmd.InputVariables, "repo_url", fmt.Sprintf("repo.%s%s.svc.kubetest.local", env, clusterName)),
		KeycloakURL:       getStringOrDefault(cmd.InputVariables, "keycloak_url", fmt.Sprintf("https://auth.%s%s.svc.kubetest.local", env, clusterName)),
		VaultURL:          getStringOrDefault(cmd.InputVariables, "vault_url", fmt.Sprintf("https://vault.%s%s.svc.kubetest.local", env, clusterName)),
		MinioURL:          getStringOrDefault(cmd.InputVariables, "minio_url", fmt.Sprintf("https://minio.%s%s.svc.kubetest.local", env, clusterName)),
		ArgocdURL:         getStringOrDefault(cmd.InputVariables, "argocd_url", fmt.Sprintf("https://argocd.%s%s.svc.kubetest.local", env, clusterName)),
		IngressClass:      getStringOrDefault(cmd.InputVariables, "ingress_class", "nginx"),
		NodeAffinityKey:   getStringOrDefault(cmd.InputVariables, "node_affinity_key", fmt.Sprintf("ingobank.ru/team-%s", teamName)),
		NodeAffinityValue: getStringOrDefault(cmd.InputVariables, "node_affinity_value", "enabled"),
	}

	// Override with cluster_configs if provided
	if clusterConfig, ok := cmd.InputVariables["cluster_config"].(map[string]interface{}); ok {
		if v, ok := clusterConfig["clusterDomain"].(string); ok && v != "" {
			data.ClusterDomain = v
		}
		if v, ok := clusterConfig["repoUrl"].(string); ok && v != "" {
			data.RepoURL = v
		}
		if v, ok := clusterConfig["keycloakUrl"].(string); ok && v != "" {
			data.KeycloakURL = v
		}
		if v, ok := clusterConfig["vaultUrl"].(string); ok && v != "" {
			data.VaultURL = v
		}
		if v, ok := clusterConfig["minioUrl"].(string); ok && v != "" {
			data.MinioURL = v
		}
		if v, ok := clusterConfig["argocdUrl"].(string); ok && v != "" {
			data.ArgocdURL = v
		}
		if v, ok := clusterConfig["ingressClass"].(string); ok && v != "" {
			data.IngressClass = v
		}
	}

	changed, err := h.gitlabClient.GenerateAndPushValuesTemplate(ctx, projectID, branch, commitMessage, data)
	if err != nil {
		return gitlabAPIError(resp, "generate and push values template", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":        projectID,
		"branch":            branch,
		"team_name":         teamName,
		"env":               env,
		"cluster_name":      clusterName,
		"service_name":      serviceName,
		"full_cluster_name": data.FullClusterName,
		"namespace":         data.Namespace,
		"files_changed":     changed,
		"template_applied":  true,
	}

	return resp, nil
}

func getStringOrDefault(input map[string]interface{}, key, defaultValue string) string {
	if v, ok := input[key].(string); ok && v != "" {
		return v
	}
	return defaultValue
}

func (h *Handler) handleCreateProject(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	name, ok := inputString(cmd.InputVariables, "name", "project_name")
	if !ok {
		return invalidInput(resp, "name is required")
	}

	path, ok := inputString(cmd.InputVariables, "path", "project_path")
	if !ok {
		path = toGroupPath(name)
	}

	namespaceID, _ := inputInt(cmd.InputVariables, "namespace_id", "namespaceId")
	description, _ := inputString(cmd.InputVariables, "description")

	visibility, _ := inputString(cmd.InputVariables, "visibility")
	visibility, validVisibility := normalizeVisibility(visibility)
	if !validVisibility {
		return invalidInput(resp, "visibility must be one of: private, internal, public")
	}

	initializeWithReadme, ok := inputBool(cmd.InputVariables, "initialize_with_readme", "initializeWithReadme")
	if !ok {
		initializeWithReadme = false
	}

	topics, _ := inputStringSlice(cmd.InputVariables, "topics")

	project, err := h.gitlabClient.CreateProject(ctx, namespaceID, name, path, description, visibility, initializeWithReadme, topics)
	if err != nil {
		return gitlabAPIError(resp, "create project", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":                  project.ID,
		"project_name":                project.Name,
		"project_path":                project.Path,
		"project_path_with_namespace": project.PathWithNamespace,
		"project_web_url":             project.WebURL,
		"default_branch":              project.DefaultBranch,
		"visibility":                  project.Visibility,
		"created_from_template":       false,
	}

	return resp, nil
}

func (h *Handler) handleCreateProjectFromTemplate(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	if h.logger != nil {
		h.logger.Info().
			Str("operation", "create_project_from_template").
			Msg("Processing command")
	}

	name, ok := inputString(cmd.InputVariables, "name", "project_name")
	if !ok {
		return invalidInput(resp, "name is required")
	}

	path, ok := inputString(cmd.InputVariables, "path", "project_path")
	if !ok {
		path = toGroupPath(name)
	}

	namespaceID, _ := inputInt(cmd.InputVariables, "namespace_id", "namespaceId")
	description, _ := inputString(cmd.InputVariables, "description")

	visibility, _ := inputString(cmd.InputVariables, "visibility")
	visibility, validVisibility := normalizeVisibility(visibility)
	if !validVisibility {
		return invalidInput(resp, "visibility must be one of: private, internal, public")
	}

	templateName, _ := inputString(cmd.InputVariables, "template_name", "templateName")
	templateProjectID, _ := inputInt(cmd.InputVariables, "template_project_id", "templateProjectId")
	useCustomTemplate, ok := inputBool(cmd.InputVariables, "use_custom_template", "useCustomTemplate")
	if !ok {
		useCustomTemplate = templateProjectID > 0
	}
	if templateProjectID > 0 {
		// Prefer project template id when both fields are passed by a form.
		templateName = ""
		useCustomTemplate = true
	}
	if templateName == "" && templateProjectID <= 0 {
		return invalidInput(resp, "either template_name or template_project_id is required")
	}

	if h.logger != nil {
		h.logger.Debug().
			Str("name", name).
			Str("path", path).
			Int("namespace_id", namespaceID).
			Str("template_name", templateName).
			Int("template_project_id", templateProjectID).
			Bool("use_custom_template", useCustomTemplate).
			Msg("Creating project from template")
	}

	project, err := h.gitlabClient.CreateProjectFromTemplate(
		ctx,
		namespaceID,
		name,
		path,
		description,
		visibility,
		templateName,
		templateProjectID,
		useCustomTemplate,
	)
	if err != nil {
		if h.logger != nil {
			h.logger.Error().Err(err).Msg("Failed to create project from template")
		}
		return gitlabAPIError(resp, "create project from template", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":                  project.ID,
		"project_name":                project.Name,
		"project_path":                project.Path,
		"project_path_with_namespace": project.PathWithNamespace,
		"project_web_url":             project.WebURL,
		"default_branch":              project.DefaultBranch,
		"visibility":                  project.Visibility,
		"created_from_template":       true,
		"template_name":               templateName,
		"template_project_id":         templateProjectID,
	}

	if h.logger != nil {
		h.logger.Info().
			Int("project_id", project.ID).
			Str("project_name", project.Name).
			Str("project_web_url", project.WebURL).
			Msg("Project created from template successfully")
	}

	return resp, nil
}

func (h *Handler) handleCreateProjectMirror(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	mirrorURL, ok := inputString(cmd.InputVariables, "mirror_url", "url")
	if !ok {
		return invalidInput(resp, "mirror_url is required")
	}
	if !isValidMirrorURL(mirrorURL) {
		return invalidInput(resp, "mirror_url must be http:// or https://")
	}

	enabled, ok := inputBool(cmd.InputVariables, "enabled")
	if !ok {
		enabled = true
	}
	keepDivergentRefs, ok := inputBool(cmd.InputVariables, "keep_divergent_refs", "keepDivergentRefs")
	if !ok {
		keepDivergentRefs = false
	}
	onlyProtectedBranches, ok := inputBool(cmd.InputVariables, "only_protected_branches", "onlyProtectedBranches")
	if !ok {
		onlyProtectedBranches = false
	}
	mirrorBranchRegex, _ := inputString(cmd.InputVariables, "mirror_branch_regex", "mirrorBranchRegex")

	mirror, err := h.gitlabClient.CreateProjectMirror(
		ctx,
		projectID,
		mirrorURL,
		enabled,
		keepDivergentRefs,
		onlyProtectedBranches,
		mirrorBranchRegex,
	)
	if err != nil {
		return gitlabAPIError(resp, "create project mirror", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":                 projectID,
		"mirror_id":                  mirror.ID,
		"mirror_url":                 redactURLCredentials(mirror.URL),
		"mirror_enabled":             mirror.Enabled,
		"mirror_update_status":       mirror.UpdateStatus,
		"mirror_last_error":          mirror.LastError,
		"only_protected_branches":    mirror.OnlyProtectedBranches,
		"keep_divergent_refs":        mirror.KeepDivergentRefs,
		"mirror_branch_regex":        mirror.MirrorBranchRegex,
		"mirror_last_update_at":      mirror.LastUpdateAt,
		"mirror_last_successful_at":  mirror.LastSuccessfulUpdateAt,
		"mirror_last_update_started": mirror.LastUpdateStartedAt,
	}

	return resp, nil
}

func (h *Handler) handleUpdateProjectMirror(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	mirrorID, hasMirrorID := inputInt(cmd.InputVariables, "mirror_id", "mirrorId")
	mirrorURL, hasMirrorURL := inputString(cmd.InputVariables, "mirror_url", "url")
	if hasMirrorURL && !isValidMirrorURL(mirrorURL) {
		return invalidInput(resp, "mirror_url must be http:// or https://")
	}

	enabledPtr, _ := inputBoolPtr(cmd.InputVariables, "enabled")
	keepDivergentRefsPtr, _ := inputBoolPtr(cmd.InputVariables, "keep_divergent_refs", "keepDivergentRefs")
	onlyProtectedBranchesPtr, _ := inputBoolPtr(cmd.InputVariables, "only_protected_branches", "onlyProtectedBranches")
	mirrorBranchRegexPtr, hasMirrorBranchRegex := inputStringPtr(cmd.InputVariables, "mirror_branch_regex", "mirrorBranchRegex")
	if !hasMirrorBranchRegex {
		mirrorBranchRegexPtr = nil
	}

	mirrors, err := h.gitlabClient.ListProjectMirrors(ctx, projectID)
	if err != nil {
		return gitlabAPIError(resp, "list project mirrors", err)
	}

	if !hasMirrorID {
		if len(mirrors) > 0 {
			mirrorID = mirrors[0].ID
			hasMirrorID = true
		}
	}

	if !hasMirrorID {
		if !hasMirrorURL {
			return invalidInput(resp, "mirror_id is required when project has no mirror (or provide mirror_url to create one)")
		}
		enabled := true
		if enabledPtr != nil {
			enabled = *enabledPtr
		}
		keepDivergentRefs := false
		if keepDivergentRefsPtr != nil {
			keepDivergentRefs = *keepDivergentRefsPtr
		}
		onlyProtectedBranches := false
		if onlyProtectedBranchesPtr != nil {
			onlyProtectedBranches = *onlyProtectedBranchesPtr
		}
		mirrorBranchRegex := ""
		if mirrorBranchRegexPtr != nil {
			mirrorBranchRegex = *mirrorBranchRegexPtr
		}

		mirror, err := h.gitlabClient.CreateProjectMirror(
			ctx,
			projectID,
			mirrorURL,
			enabled,
			keepDivergentRefs,
			onlyProtectedBranches,
			mirrorBranchRegex,
		)
		if err != nil {
			return gitlabAPIError(resp, "create project mirror", err)
		}

		resp.Status = nats.ResponseStatusSuccess
		resp.OutputVariables = map[string]interface{}{
			"project_id":           projectID,
			"mirror_id":            mirror.ID,
			"mirror_url":           redactURLCredentials(mirror.URL),
			"mirror_enabled":       mirror.Enabled,
			"mirror_update_status": mirror.UpdateStatus,
			"update_mode":          "created",
		}
		return resp, nil
	}

	var targetMirror *gitlab.ProjectMirror
	for _, mirror := range mirrors {
		if mirror.ID == mirrorID {
			targetMirror = mirror
			break
		}
	}
	if targetMirror == nil && hasMirrorURL {
		return invalidInput(resp, "mirror_id not found for project")
	}

	if hasMirrorURL {
		enabled := true
		if targetMirror != nil {
			enabled = targetMirror.Enabled
		}
		if enabledPtr != nil {
			enabled = *enabledPtr
		}

		keepDivergentRefs := false
		if targetMirror != nil {
			keepDivergentRefs = targetMirror.KeepDivergentRefs
		}
		if keepDivergentRefsPtr != nil {
			keepDivergentRefs = *keepDivergentRefsPtr
		}

		onlyProtectedBranches := false
		if targetMirror != nil {
			onlyProtectedBranches = targetMirror.OnlyProtectedBranches
		}
		if onlyProtectedBranchesPtr != nil {
			onlyProtectedBranches = *onlyProtectedBranchesPtr
		}

		mirrorBranchRegex := ""
		if targetMirror != nil {
			mirrorBranchRegex = targetMirror.MirrorBranchRegex
		}
		if mirrorBranchRegexPtr != nil {
			mirrorBranchRegex = *mirrorBranchRegexPtr
		}

		if err := h.gitlabClient.DeleteProjectMirror(ctx, projectID, mirrorID); err != nil {
			return gitlabAPIError(resp, "delete project mirror before url replace", err)
		}

		mirror, err := h.gitlabClient.CreateProjectMirror(
			ctx,
			projectID,
			mirrorURL,
			enabled,
			keepDivergentRefs,
			onlyProtectedBranches,
			mirrorBranchRegex,
		)
		if err != nil {
			return gitlabAPIError(resp, "recreate project mirror with new url", err)
		}

		resp.Status = nats.ResponseStatusSuccess
		resp.OutputVariables = map[string]interface{}{
			"project_id":           projectID,
			"mirror_id":            mirror.ID,
			"mirror_url":           redactURLCredentials(mirror.URL),
			"mirror_enabled":       mirror.Enabled,
			"mirror_update_status": mirror.UpdateStatus,
			"update_mode":          "recreated_with_new_url",
		}
		return resp, nil
	}

	if enabledPtr == nil && keepDivergentRefsPtr == nil && onlyProtectedBranchesPtr == nil && mirrorBranchRegexPtr == nil {
		return invalidInput(resp, "no mirror fields provided to update")
	}

	mirror, err := h.gitlabClient.UpdateProjectMirror(ctx, projectID, mirrorID, enabledPtr, keepDivergentRefsPtr, onlyProtectedBranchesPtr, mirrorBranchRegexPtr)
	if err != nil {
		return gitlabAPIError(resp, "update project mirror", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":           projectID,
		"mirror_id":            mirror.ID,
		"mirror_url":           redactURLCredentials(mirror.URL),
		"mirror_enabled":       mirror.Enabled,
		"mirror_update_status": mirror.UpdateStatus,
		"mirror_last_error":    mirror.LastError,
		"update_mode":          "updated",
	}

	return resp, nil
}

func (h *Handler) handleListProjectMirrors(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	mirrors, err := h.gitlabClient.ListProjectMirrors(ctx, projectID)
	if err != nil {
		return gitlabAPIError(resp, "list project mirrors", err)
	}

	items := make([]map[string]interface{}, 0, len(mirrors))
	for _, mirror := range mirrors {
		items = append(items, mirrorToMap(mirror))
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":   projectID,
		"mirrors":      items,
		"mirror_count": len(items),
	}

	return resp, nil
}

func (h *Handler) handleDeleteProjectMirror(ctx context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	projectID, ok := inputInt(cmd.InputVariables, "project_id", "projectId")
	if !ok {
		return invalidInput(resp, "project_id is required")
	}

	mirrorID, hasMirrorID := inputInt(cmd.InputVariables, "mirror_id", "mirrorId")
	if !hasMirrorID {
		mirrors, err := h.gitlabClient.ListProjectMirrors(ctx, projectID)
		if err != nil {
			return gitlabAPIError(resp, "list project mirrors", err)
		}
		if len(mirrors) == 0 {
			return invalidInput(resp, "mirror_id is required when project has no mirrors")
		}
		mirrorID = mirrors[0].ID
	}

	if err := h.gitlabClient.DeleteProjectMirror(ctx, projectID, mirrorID); err != nil {
		return gitlabAPIError(resp, "delete project mirror", err)
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"project_id":     projectID,
		"mirror_id":      mirrorID,
		"mirror_deleted": true,
	}

	return resp, nil
}

func (h *Handler) handleBuildAuthenticatedURL(_ context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	rawURL, ok := inputString(cmd.InputVariables, "mirror_url", "url")
	if !ok {
		return invalidInput(resp, "mirror_url is required")
	}
	if !isValidMirrorURL(rawURL) {
		return invalidInput(resp, "mirror_url must be http:// or https://")
	}

	username, _ := inputString(cmd.InputVariables, "mirror_username", "username", "user")
	password, _ := inputString(cmd.InputVariables, "mirror_password", "password", "pass")

	if strings.TrimSpace(username) == "" && strings.TrimSpace(password) != "" {
		return invalidInput(resp, "mirror_username is required when mirror_password is provided")
	}

	parsed, err := url.Parse(rawURL)
	if err != nil || parsed == nil {
		return invalidInput(resp, "mirror_url must be a valid URL")
	}

	credentialsApplied := false
	if strings.TrimSpace(username) != "" {
		if password != "" {
			parsed.User = url.UserPassword(username, password)
		} else {
			parsed.User = url.User(username)
		}
		credentialsApplied = true
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"mirror_url_raw":      redactURLCredentials(rawURL),
		"mirror_url":          redactURLCredentials(parsed.String()),
		"credentials_applied": credentialsApplied,
		"has_username":        strings.TrimSpace(username) != "",
		"has_password":        strings.TrimSpace(password) != "",
	}

	return resp, nil
}

func (h *Handler) handleHealthCheck(_ context.Context, _ *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	gitlabConnected := h.gitlabClient != nil && h.gitlabClient.IsConnected()

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"status":           "healthy",
		"service_name":     "gitlab-service",
		"gitlab_connected": gitlabConnected,
		"timestamp":        time.Now().Unix(),
	}

	return resp, nil
}

func (h *Handler) handleEncodeBase64(_ context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	value, ok := inputString(cmd.InputVariables, "value", "data")
	if !ok {
		return invalidInput(resp, "value is required")
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"encoded": encoded,
	}

	return resp, nil
}

func (h *Handler) handleDecodeBase64(_ context.Context, cmd *nats.WorkflowCommand, resp *nats.ServiceResponse) (*nats.ServiceResponse, error) {
	value, ok := inputString(cmd.InputVariables, "value", "encoded", "data")
	if !ok {
		return invalidInput(resp, "value is required")
	}

	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		resp.Status = nats.ResponseStatusError
		resp.ErrorCode = "invalid_input"
		resp.ErrorMessage = fmt.Sprintf("failed to decode base64: %v", err)
		return resp, nil
	}

	resp.Status = nats.ResponseStatusSuccess
	resp.OutputVariables = map[string]interface{}{
		"decoded": string(decoded),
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

func gitlabAPIError(resp *nats.ServiceResponse, action string, err error) (*nats.ServiceResponse, error) {
	resp.Status = nats.ResponseStatusError
	resp.ErrorCode = "gitlab_api_error"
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

func mirrorToMap(mirror *gitlab.ProjectMirror) map[string]interface{} {
	if mirror == nil {
		return map[string]interface{}{}
	}

	return map[string]interface{}{
		"id":                        mirror.ID,
		"url":                       redactURLCredentials(mirror.URL),
		"enabled":                   mirror.Enabled,
		"update_status":             mirror.UpdateStatus,
		"last_error":                mirror.LastError,
		"only_protected_branches":   mirror.OnlyProtectedBranches,
		"keep_divergent_refs":       mirror.KeepDivergentRefs,
		"mirror_branch_regex":       mirror.MirrorBranchRegex,
		"last_update_at":            mirror.LastUpdateAt,
		"last_successful_update_at": mirror.LastSuccessfulUpdateAt,
		"last_update_started_at":    mirror.LastUpdateStartedAt,
	}
}

func inputInt(input map[string]interface{}, keys ...string) (int, bool) {
	for _, key := range keys {
		raw, exists := input[key]
		if !exists || raw == nil {
			continue
		}

		switch v := raw.(type) {
		case int:
			return v, true
		case int8:
			return int(v), true
		case int16:
			return int(v), true
		case int32:
			return int(v), true
		case int64:
			return int(v), true
		case uint:
			return int(v), true
		case uint8:
			return int(v), true
		case uint16:
			return int(v), true
		case uint32:
			return int(v), true
		case uint64:
			return int(v), true
		case float32:
			if math.Trunc(float64(v)) == float64(v) {
				return int(v), true
			}
		case float64:
			if math.Trunc(v) == v {
				return int(v), true
			}
		case string:
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err == nil {
				return n, true
			}
		}
	}

	return 0, false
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

func inputStringPtr(input map[string]interface{}, keys ...string) (*string, bool) {
	for _, key := range keys {
		raw, exists := input[key]
		if !exists {
			continue
		}
		if raw == nil {
			empty := ""
			return &empty, true
		}

		switch v := raw.(type) {
		case string:
			return &v, true
		default:
			s := fmt.Sprintf("%v", v)
			return &s, true
		}
	}

	return nil, false
}

func inputBool(input map[string]interface{}, keys ...string) (bool, bool) {
	for _, key := range keys {
		raw, exists := input[key]
		if !exists || raw == nil {
			continue
		}

		switch v := raw.(type) {
		case bool:
			return v, true
		case int:
			return v != 0, true
		case int8:
			return v != 0, true
		case int16:
			return v != 0, true
		case int32:
			return v != 0, true
		case int64:
			return v != 0, true
		case float32:
			return v != 0, true
		case float64:
			return v != 0, true
		case string:
			parsed, err := strconv.ParseBool(strings.TrimSpace(v))
			if err == nil {
				return parsed, true
			}
		}
	}

	return false, false
}

func inputBoolPtr(input map[string]interface{}, keys ...string) (*bool, bool) {
	v, ok := inputBool(input, keys...)
	if !ok {
		return nil, false
	}
	return &v, true
}

func toGroupPath(groupName string) string {
	path := strings.ToLower(strings.TrimSpace(groupName))
	path = strings.ReplaceAll(path, " ", "-")

	filtered := strings.Builder{}
	for _, r := range path {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			filtered.WriteRune(r)
		}
	}

	result := strings.Trim(filtered.String(), "-_")
	if result == "" {
		return "group"
	}
	return result
}

func normalizeVisibility(visibility string) (string, bool) {
	if visibility == "" {
		return "", true
	}

	v := strings.ToLower(strings.TrimSpace(visibility))
	switch v {
	case "private", "internal", "public":
		return v, true
	default:
		return "", false
	}
}

func isGroupNotFoundError(err error) bool {
	if err == nil {
		return false
	}

	message := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(message, "group not found") || isGitLabNotFoundError(err)
}

func isGitLabNotFoundError(err error) bool {
	if err == nil {
		return false
	}

	if err == gitlab.ErrNotFound {
		return true
	}

	message := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(message, " 404 ") || strings.Contains(message, "not found")
}

func parseEmailInput(input map[string]interface{}, keys ...string) []string {
	collected := make([]string, 0)
	for _, key := range keys {
		raw, exists := input[key]
		if !exists || raw == nil {
			continue
		}

		switch value := raw.(type) {
		case []string:
			collected = append(collected, value...)
		case []interface{}:
			for _, item := range value {
				if item == nil {
					continue
				}
				collected = append(collected, fmt.Sprintf("%v", item))
			}
		case string:
			collected = append(collected, splitEmailCandidates(value)...)
		default:
			collected = append(collected, splitEmailCandidates(fmt.Sprintf("%v", value))...)
		}
	}

	seen := make(map[string]struct{}, len(collected))
	result := make([]string, 0, len(collected))
	for _, rawEmail := range collected {
		email := normalizeEmailToken(rawEmail)
		if email == "" {
			continue
		}
		if _, exists := seen[email]; exists {
			continue
		}
		seen[email] = struct{}{}
		result = append(result, email)
	}

	return result
}

func splitEmailCandidates(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ',', ';', '\n', '\r', '\t', ' ':
			return true
		default:
			return false
		}
	})

	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func normalizeEmailToken(raw string) string {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" {
		return ""
	}

	// Trim wrappers occasionally copied from chat/email clients.
	email = strings.Trim(email, "<>()[]\"'")
	if strings.Count(email, "@") != 1 {
		return ""
	}

	return email
}

func redactURLCredentials(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed == nil {
		return rawURL
	}
	if parsed.User != nil {
		parsed.User = url.UserPassword(parsed.User.Username(), "***REDACTED***")
	}
	return parsed.String()
}

func isValidMirrorURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed == nil {
		return false
	}

	scheme := strings.ToLower(parsed.Scheme)
	return (scheme == "http" || scheme == "https") && parsed.Host != ""
}

func normalizeOperation(operation string) string {
	normalized := strings.ToLower(strings.TrimSpace(operation))
	switch normalized {
	case "initenvironment", "initializeenvironment":
		return "init_environment"
	case "ensurevaluesprojectfromtemplate":
		return "ensure_values_project_from_template"
	case "ensurevaluesproject":
		return "ensure_values_project"
	case "assigngroupmembersbyemail":
		return "assign_group_members_by_email"
	case "creategroup":
		return "create_group"
	case "addmembertogroup":
		return "add_member_to_group"
	case "forkproject":
		return "fork_project"
	case "deleteforkrelation":
		return "delete_fork_relation"
	case "getgroupidbyname":
		return "get_group_id_by_name"
	case "getuseridbyemail":
		return "get_user_id_by_email"
	case "creategroupaccesstoken":
		return "create_group_access_token"
	case "pullmirrorproject":
		return "pull_mirror_project"
	case "shareprojectwithgroup":
		return "share_project_with_group"
	case "sharegroupwithgroup":
		return "share_group_with_group"
	case "creategroupvariable":
		return "create_group_variable"
	case "upsertrepositoryfiles":
		return "upsert_repository_files"
	case "generateandpushvaluestemplate":
		return "generate_and_push_values_template"
	case "createproject":
		return "create_project"
	case "createprojectfromtemplate":
		return "create_project_from_template"
	case "createprojectmirror":
		return "create_project_mirror"
	case "updateprojectmirror":
		return "update_project_mirror"
	case "listprojectmirrors":
		return "list_project_mirrors"
	case "deleteprojectmirror":
		return "delete_project_mirror"
	case "ensuregroup":
		return "ensure_group"
	case "buildauthenticatedurl":
		return "build_authenticated_url"
	case "get_commit_statuses":
		return "get_commit_status"
	default:
		return normalized
	}
}

func requiresGitLabClient(operation string) bool {
	switch operation {
	case "create_mr",
		"get_project",
		"create_issue",
		"get_issue",
		"add_comment",
		"create_pipeline",
		"get_commit_status",
		"get_merge_request",
		"approve_merge_request",
		"create_group",
		"ensure_group",
		"ensure_values_project_from_template",
		"ensure_values_project",
		"assign_group_members_by_email",
		"add_member_to_group",
		"fork_project",
		"delete_fork_relation",
		"get_group_id_by_name",
		"get_user_id_by_email",
		"create_group_access_token",
		"pull_mirror_project",
		"share_project_with_group",
		"share_group_with_group",
		"create_group_variable",
		"upsert_repository_files",
		"generate_and_push_values_template",
		"create_project",
		"create_project_from_template",
		"create_project_mirror",
		"update_project_mirror",
		"list_project_mirrors",
		"delete_project_mirror",
		"init_environment":
		return true
	default:
		return false
	}
}
