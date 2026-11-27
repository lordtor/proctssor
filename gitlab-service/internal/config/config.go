package config

import (
	"fmt"
	registry "github.com/lordtor/workflow-sdk/registry"
	"log"
	"os"
	"strings"
	"time"

	sdkconfig "github.com/lordtor/workflow-sdk/config"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Server   ServerConfig   `yaml:"server"`
	NATS     NATSConfig     `yaml:"nats"`
	GitLab   GitLabConfig   `yaml:"gitlab"`
	Registry RegistryConfig `yaml:"registry"`
	Service  ServiceConfig  `yaml:"service"`
	Auth     AuthConfig     `yaml:"auth"`
}

type ServerConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type AuthConfig struct {
	ViewerRoles   []string `yaml:"viewer_roles"`
	OperatorRoles []string `yaml:"operator_roles"`
	AdminRoles    []string `yaml:"admin_roles"`
}

type NATSConfig struct {
	URL        string           `yaml:"url"`
	Timeout    time.Duration    `yaml:"timeout"`
	Subscriber SubscriberConfig `yaml:"subscriber"`
}

type SubscriberConfig struct {
	SubjectPrefix string `yaml:"subject_prefix"`
	QueueGroup    string `yaml:"queue_group"`
}

type GitLabConfig struct {
	URL       string `yaml:"url"`
	Token     string `yaml:"token"`
	TokenFile string `yaml:"token_file"`
	VerifyTLS bool   `yaml:"verify_tls"`
}

type RegistryConfig struct {
	EngineURL         string        `yaml:"engine_url"`
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
	Timeout           time.Duration `yaml:"timeout"`
}

type ServiceConfig struct {
	Name     string            `yaml:"name"`
	Type     string            `yaml:"type"`
	Endpoint string            `yaml:"endpoint"`
	Metadata map[string]string `yaml:"metadata"`
}

func Load() (*Config, error) {
	cfg := &Config{
		Server: ServerConfig{
			Host: "0.0.0.0",
			Port: 8081,
		},
		NATS: NATSConfig{
			URL:     "nats://localhost:4222",
			Timeout: 30 * time.Second,
			Subscriber: SubscriberConfig{
				SubjectPrefix: "wf.cmd.service.gitlab-service",
				QueueGroup:    "gitlab-service",
			},
		},
		GitLab: GitLabConfig{
			URL:       "https://gitlab.com",
			Token:     "",
			TokenFile: "",
			VerifyTLS: true,
		},
		Registry: RegistryConfig{
			EngineURL:         "http://engine:8080",
			HeartbeatInterval: 30 * time.Second,
			Timeout:           10 * time.Second,
		},
		Auth: AuthConfig{
			ViewerRoles:   []string{"ibdop-user", "ibdop-projects-user", "ibdop-admin", "ibdop-devops"},
			OperatorRoles: []string{"ibdop-admin", "ibdop-devops"},
			AdminRoles:    []string{"ibdop-admin", "ibdop-devops"},
		},
		Service: ServiceConfig{
			Name:     "gitlab-service",
			Type:     "external",
			Endpoint: "http://gitlab-service:8081",
			Metadata: map[string]string{
				"description":                         "GitLab integration service for workflow automation",
				"version":                             "1.0.0",
				"create_project":                      "Create GitLab project",
				"create_project_from_template":        "Create project from template",
				"create_project_mirror":               "Create project push mirror (http/https)",
				"update_project_mirror":               "Update project push mirror (http/https)",
				"list_project_mirrors":                "List project push mirrors",
				"delete_project_mirror":               "Delete project push mirror",
				"create_group":                        "Create GitLab group",
				"ensure_group":                        "Get or create GitLab group",
				"ensure_values_project_from_template": "Ensure values project exists and bootstrap files from service-side template",
				"ensure_values_project":               "Ensure values project exists and bootstrap files from service-side template",
				"assign_group_members_by_email":       "Assign maintainers/developers in group from email lists",
				"init_environment":                    "Initialize team environment: ensure group, ensure values repo, assign roles by email lists",
				"add_member_to_group":                 "Add user to GitLab group",
				"fork_project":                        "Fork project to namespace",
				"delete_fork_relation":                "Delete project fork relation",
				"get_group_id_by_name":                "Resolve group ID by name",
				"get_user_id_by_email":                "Resolve user ID by email",
				"create_group_access_token":           "Create group access token",
				"pull_mirror_project":                 "Create pull-mirrored project",
				"share_project_with_group":            "Share project with group",
				"build_authenticated_url":             "Build mirror URL with optional username/password",
				"create_mr":                           "Create merge request",
				"get_project":                         "Get project information",
				"create_issue":                        "Create issue",
				"get_issue":                           "Get issue",
				"add_comment":                         "Add comment to issue or MR",
				"create_pipeline":                     "Create CI pipeline",
				"get_commit_status":                   "Get commit statuses",
				"get_merge_request":                   "Get merge request details",
				"approve_merge_request":               "Approve merge request",
				"encode_base64":                       "Encode data as base64",
				"decode_base64":                       "Decode base64 data",
				"health_check":                        "Service health check",
				"info":                                "Service information",
			},
		},
	}

	yamlPath := os.Getenv("CONFIG_PATH")
	if yamlPath == "" {
		yamlPath = "config.yaml"
	}

	if data, err := os.ReadFile(yamlPath); err == nil {
		if err := parseYAML(data, cfg); err != nil {
			return nil, err
		}
	}

	applyEnvOverrides(cfg)

	// Контракты действий уезжают в реестр вместе с metadata: движок читает их
	// из ключей "<action>_schema", модельер — из schema.input.
	registry.ApplyActionSchemas(cfg.Service.Metadata, ActionSchemas)

	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	cfg.Server.Host = sdkconfig.GetEnv("SERVER_HOST", sdkconfig.GetEnv("GITLAB_SERVICE_API_HOST", cfg.Server.Host))
	cfg.Server.Port = sdkconfig.GetEnvAsInt("SERVER_PORT", sdkconfig.GetEnvAsInt("GITLAB_SERVICE_API_PORT", cfg.Server.Port))

	cfg.NATS.URL = sdkconfig.GetEnv("NATS_URL", sdkconfig.GetEnv("GITLAB_SERVICE_NATS_URL", cfg.NATS.URL))
	cfg.NATS.Timeout = sdkconfig.GetEnvAsDuration("NATS_TIMEOUT", sdkconfig.GetEnvAsDuration("GITLAB_SERVICE_NATS_TIMEOUT", cfg.NATS.Timeout))
	cfg.NATS.Subscriber.SubjectPrefix = sdkconfig.GetEnv("NATS_SUBJECT_PREFIX", sdkconfig.GetEnv("GITLAB_SERVICE_NATS_SUBJECT_PREFIX", cfg.NATS.Subscriber.SubjectPrefix))
	cfg.NATS.Subscriber.QueueGroup = sdkconfig.GetEnv("NATS_QUEUE_GROUP", sdkconfig.GetEnv("GITLAB_SERVICE_NATS_QUEUE_GROUP", cfg.NATS.Subscriber.QueueGroup))

	cfg.GitLab.URL = sdkconfig.GetEnv("GITLAB_URL", sdkconfig.GetEnv("GITLAB_SERVICE_GITLAB_URL", cfg.GitLab.URL))
	cfg.GitLab.Token = sdkconfig.GetEnv("GITLAB_TOKEN", sdkconfig.GetEnv("GITLAB_SERVICE_GITLAB_TOKEN", cfg.GitLab.Token))
	cfg.GitLab.TokenFile = sdkconfig.GetEnv("GITLAB_TOKEN_FILE", sdkconfig.GetEnv("GITLAB_SERVICE_GITLAB_TOKEN_FILE", cfg.GitLab.TokenFile))
	cfg.GitLab.VerifyTLS = sdkconfig.GetEnvAsBool("GITLAB_VERIFY_TLS", sdkconfig.GetEnvAsBool("GITLAB_SERVICE_GITLAB_VERIFY_TLS", cfg.GitLab.VerifyTLS))

	cfg.Registry.EngineURL = sdkconfig.GetEnv("ENGINE_URL", sdkconfig.GetEnv("GITLAB_SERVICE_ENGINE_URL", cfg.Registry.EngineURL))
	cfg.Registry.HeartbeatInterval = sdkconfig.GetEnvAsDuration("HEARTBEAT_INTERVAL", sdkconfig.GetEnvAsDuration("GITLAB_SERVICE_HEARTBEAT_INTERVAL", cfg.Registry.HeartbeatInterval))
	cfg.Registry.Timeout = sdkconfig.GetEnvAsDuration("REGISTRY_TIMEOUT", sdkconfig.GetEnvAsDuration("GITLAB_SERVICE_REGISTRY_TIMEOUT", cfg.Registry.Timeout))

	cfg.Service.Name = sdkconfig.GetEnv("SERVICE_NAME", sdkconfig.GetEnv("GITLAB_SERVICE_NAME", cfg.Service.Name))
	cfg.Service.Type = sdkconfig.GetEnv("SERVICE_TYPE", sdkconfig.GetEnv("GITLAB_SERVICE_TYPE", cfg.Service.Type))
	cfg.Service.Endpoint = sdkconfig.GetEnv("SERVICE_ENDPOINT", sdkconfig.GetEnv("GITLAB_SERVICE_ENDPOINT", cfg.Service.Endpoint))

	cfg.Auth.ViewerRoles = roleListFromEnv("AUTH_VIEWER_ROLES", cfg.Auth.ViewerRoles)
	cfg.Auth.OperatorRoles = roleListFromEnv("AUTH_OPERATOR_ROLES", cfg.Auth.OperatorRoles)
	cfg.Auth.AdminRoles = roleListFromEnv("AUTH_ADMIN_ROLES", cfg.Auth.AdminRoles)
}

func roleListFromEnv(name string, fallback []string) []string {
	value, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback
	}
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == '|' || r == ' ' })
}

func parseYAML(data []byte, cfg *Config) error {
	return yaml.Unmarshal(data, cfg)
}

func (c *Config) Validate() error {
	if c.NATS.URL == "" {
		return fmt.Errorf("NATS_URL is required")
	}
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("PORT must be between 1 and 65535, got %d", c.Server.Port)
	}
	if c.GitLab.URL == "" {
		return fmt.Errorf("GITLAB_URL is required")
	}
	if c.GitLab.Token == "" && c.GitLab.TokenFile == "" {
		log.Printf("WARNING: GITLAB_TOKEN not configured — GitLab operations will fail until credentials are provided")
	}
	return nil
}
