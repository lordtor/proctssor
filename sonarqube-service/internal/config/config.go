package config

import (
	"fmt"
	"log"
	"os"
	"time"

	sdkconfig "github.com/lordtor/workflow-sdk/config"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Server    ServerConfig    `yaml:"server"`
	NATS      NATSConfig      `yaml:"nats"`
	SonarQube SonarQubeConfig `yaml:"sonarqube"`
	Registry  RegistryConfig  `yaml:"registry"`
	Service   ServiceConfig   `yaml:"service"`
}

type ServerConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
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

type SonarQubeConfig struct {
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
			Port: 8087,
		},
		NATS: NATSConfig{
			URL:     "nats://localhost:4222",
			Timeout: 30 * time.Second,
			Subscriber: SubscriberConfig{
				SubjectPrefix: "wf.cmd.service.sonarqube-service",
				QueueGroup:    "sonarqube-service",
			},
		},
		SonarQube: SonarQubeConfig{
			URL:       "http://localhost:9000",
			Token:     "",
			TokenFile: "",
			VerifyTLS: true,
		},
		Registry: RegistryConfig{
			EngineURL:         "http://engine:8080",
			HeartbeatInterval: 30 * time.Second,
			Timeout:           10 * time.Second,
		},
		Service: ServiceConfig{
			Name:     "sonarqube-service",
			Type:     "external",
			Endpoint: "http://sonarqube-service:8087",
			Metadata: map[string]string{
				"description":                "SonarQube integration service for workflow automation",
				"version":                    "1.0.0",
				"init_team_environment":      "Initialize team environment: create group, set global permissions, create permission template",
				"create_group":               "Create SonarQube group",
				"set_global_permissions":     "Set global permissions for group",
				"create_permission_template": "Create permission template with group permissions",
				"health_check":               "Service health check",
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

	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	cfg.Server.Host = sdkconfig.GetEnv("SERVER_HOST", cfg.Server.Host)
	cfg.Server.Port = sdkconfig.GetEnvAsInt("SERVER_PORT", cfg.Server.Port)

	cfg.NATS.URL = sdkconfig.GetEnv("NATS_URL", cfg.NATS.URL)
	cfg.NATS.Timeout = sdkconfig.GetEnvAsDuration("NATS_TIMEOUT", cfg.NATS.Timeout)
	cfg.NATS.Subscriber.SubjectPrefix = sdkconfig.GetEnv("NATS_SUBJECT_PREFIX", cfg.NATS.Subscriber.SubjectPrefix)
	cfg.NATS.Subscriber.QueueGroup = sdkconfig.GetEnv("NATS_QUEUE_GROUP", cfg.NATS.Subscriber.QueueGroup)

	cfg.SonarQube.URL = sdkconfig.GetEnv("SONARQUBE_URL", cfg.SonarQube.URL)
	cfg.SonarQube.Token = sdkconfig.GetEnv("SONARQUBE_TOKEN", cfg.SonarQube.Token)
	cfg.SonarQube.TokenFile = sdkconfig.GetEnv("SONARQUBE_TOKEN_FILE", cfg.SonarQube.TokenFile)
	cfg.SonarQube.VerifyTLS = sdkconfig.GetEnvAsBool("SONARQUBE_VERIFY_TLS", cfg.SonarQube.VerifyTLS)

	cfg.Registry.EngineURL = sdkconfig.GetEnv("ENGINE_URL", cfg.Registry.EngineURL)
	cfg.Registry.HeartbeatInterval = sdkconfig.GetEnvAsDuration("HEARTBEAT_INTERVAL", cfg.Registry.HeartbeatInterval)
	cfg.Registry.Timeout = sdkconfig.GetEnvAsDuration("REGISTRY_TIMEOUT", cfg.Registry.Timeout)

	cfg.Service.Name = sdkconfig.GetEnv("SERVICE_NAME", cfg.Service.Name)
	cfg.Service.Type = sdkconfig.GetEnv("SERVICE_TYPE", cfg.Service.Type)
	cfg.Service.Endpoint = sdkconfig.GetEnv("SERVICE_ENDPOINT", cfg.Service.Endpoint)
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
	if c.SonarQube.URL == "" {
		return fmt.Errorf("SONARQUBE_URL is required")
	}
	if c.SonarQube.Token == "" && c.SonarQube.TokenFile == "" {
		log.Printf("WARNING: SONARQUBE_TOKEN not configured — SonarQube operations will fail until credentials are provided")
	}
	return nil
}
