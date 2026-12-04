package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog"
)

type SonarQubeClient struct {
	baseURL    string
	httpClient *http.Client
	logger     *zerolog.Logger
	token      string
}

type SQGroup struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	MembersCount int    `json:"membersCount"`
}

type SQGroupSearchResult struct {
	Groups []SQGroup `json:"userGroups"`
	Paging struct {
		PageIndex int `json:"pageIndex"`
		PageSize  int `json:"pageSize"`
		Total     int `json:"total"`
	} `json:"paging"`
}

type SQPermissionTemplate struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	ProjectKeyPattern string `json:"projectKeyPattern"`
}

type SQPermissionTemplateSearchResult struct {
	PermissionTemplates []SQPermissionTemplate `json:"permissionTemplates"`
}

type sqError struct {
	Errors []struct {
		Msg string `json:"msg"`
	} `json:"errors"`
}

func NewSonarQubeClient(sqURL, token string, verifyTLS bool, logger *zerolog.Logger) *SonarQubeClient {
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: !verifyTLS,
		},
	}
	return &SonarQubeClient{
		baseURL: strings.TrimRight(sqURL, "/"),
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
		},
		logger: logger,
		token:  token,
	}
}

func (c *SonarQubeClient) IsConnected() bool {
	req, err := http.NewRequest(http.MethodGet, c.baseURL+"/api/system/status", nil)
	if err != nil {
		return false
	}
	req.SetBasicAuth(c.token, "")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (c *SonarQubeClient) doRequest(ctx context.Context, method, path string, data url.Values) ([]byte, error) {
	var bodyReader io.Reader
	if data != nil {
		bodyReader = strings.NewReader(data.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	req.SetBasicAuth(c.token, "")
	if data != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("executing request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var sqErr sqError
		if jsonErr := json.Unmarshal(respBody, &sqErr); jsonErr == nil && len(sqErr.Errors) > 0 {
			var msgs []string
			for _, e := range sqErr.Errors {
				msgs = append(msgs, e.Msg)
			}
			return nil, fmt.Errorf("sonarqube api error (status %d): %s", resp.StatusCode, strings.Join(msgs, "; "))
		}
		return nil, fmt.Errorf("sonarqube api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return respBody, nil
}

func (c *SonarQubeClient) CreateGroup(ctx context.Context, name string) error {
	data := url.Values{
		"name":        {name},
		"description": {name},
	}
	_, err := c.doRequest(ctx, http.MethodPost, "/api/user_groups/create", data)
	return err
}

func (c *SonarQubeClient) SetGlobalPermissions(ctx context.Context, groupName string, permissions []string) error {
	for _, perm := range permissions {
		data := url.Values{
			"groupName":  {groupName},
			"permission": {perm},
		}
		if _, err := c.doRequest(ctx, http.MethodPost, "/api/permissions/add_group", data); err != nil {
			return fmt.Errorf("setting permission %q for group %q: %w", perm, groupName, err)
		}
	}
	return nil
}

func (c *SonarQubeClient) CreatePermissionTemplate(ctx context.Context, name, description, projectKeyPattern string) (*SQPermissionTemplate, error) {
	data := url.Values{
		"name":              {name},
		"description":       {description},
		"projectKeyPattern": {projectKeyPattern},
	}
	respBody, err := c.doRequest(ctx, http.MethodPost, "/api/permissions/create_template", data)
	if err != nil {
		return nil, err
	}

	var result struct {
		PermissionTemplate SQPermissionTemplate `json:"permissionTemplate"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing create_template response: %w", err)
	}
	return &result.PermissionTemplate, nil
}

func (c *SonarQubeClient) SetTemplateGroupPermissions(ctx context.Context, templateId, groupName string, permissions []string) error {
	for _, perm := range permissions {
		data := url.Values{
			"templateId": {templateId},
			"groupName":  {groupName},
			"permission": {perm},
		}
		if _, err := c.doRequest(ctx, http.MethodPost, "/api/permissions/add_group_to_template", data); err != nil {
			return fmt.Errorf("setting template permission %q for group %q: %w", perm, groupName, err)
		}
	}
	return nil
}

func (c *SonarQubeClient) SearchGroup(ctx context.Context, name string) (*SQGroup, error) {
	path := fmt.Sprintf("/api/user_groups/search?q=%s", url.QueryEscape(name))
	respBody, err := c.doRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	var result SQGroupSearchResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing search_group response: %w", err)
	}

	for i := range result.Groups {
		if result.Groups[i].Name == name {
			return &result.Groups[i], nil
		}
	}
	return nil, nil
}

func (c *SonarQubeClient) SearchPermissionTemplates(ctx context.Context, name string) (*SQPermissionTemplate, error) {
	path := fmt.Sprintf("/api/permissions/search_templates?q=%s", url.QueryEscape(name))
	respBody, err := c.doRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	var result SQPermissionTemplateSearchResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing search_templates response: %w", err)
	}

	for i := range result.PermissionTemplates {
		if result.PermissionTemplates[i].Name == name {
			return &result.PermissionTemplates[i], nil
		}
	}
	return nil, nil
}

func (c *SonarQubeClient) InitTeamEnvironment(ctx context.Context, teamName string) error {
	groupName := "sonar_" + teamName

	group, err := c.SearchGroup(ctx, groupName)
	if err != nil {
		return fmt.Errorf("searching group: %w", err)
	}
	if group == nil {
		if err := c.CreateGroup(ctx, groupName); err != nil {
			return fmt.Errorf("creating group: %w", err)
		}
		c.logger.Info().Str("group", groupName).Msg("created sonarqube group")
	}

	if err := c.SetGlobalPermissions(ctx, groupName, []string{"scan", "provisioning"}); err != nil {
		return fmt.Errorf("setting global permissions: %w", err)
	}
	c.logger.Info().Str("group", groupName).Msg("set global permissions")

	tmpl, err := c.SearchPermissionTemplates(ctx, teamName)
	if err != nil {
		return fmt.Errorf("searching permission template: %w", err)
	}
	if tmpl == nil {
		tmpl, err = c.CreatePermissionTemplate(ctx, teamName, teamName, teamName+"-.*")
		if err != nil {
			return fmt.Errorf("creating permission template: %w", err)
		}
		c.logger.Info().Str("template", teamName).Msg("created permission template")
	}

	allPermissions := []string{"admin", "codeviewer", "issueadmin", "securityhotspotadmin", "scan", "user", "provisioning"}

	groupPermissions := map[string][]string{
		"sonar-administrators": allPermissions,
		"sonar_admins":         allPermissions,
		groupName:              {"user", "codeviewer", "issueadmin"},
		"sonar_ib":             {"user", "codeviewer", "issueadmin", "securityhotspotadmin"},
	}

	for grp, perms := range groupPermissions {
		if err := c.SetTemplateGroupPermissions(ctx, tmpl.ID, grp, perms); err != nil {
			return fmt.Errorf("setting template group permissions for %q: %w", grp, err)
		}
	}
	c.logger.Info().Str("template", teamName).Msg("set template group permissions")

	return nil
}
