package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lordtor/workflow-sdk/otel"
	"github.com/rs/zerolog"
	"gitlab-service/internal/config"
	"gitlab-service/internal/nats"
	"gitlab-service/internal/registry"
	"gitlab-service/internal/server"
	"gitlab-service/internal/service"
	"gitlab-service/internal/telemetry"
)

func main() {
	// Initialize logger
	logger := zerolog.New(os.Stderr).With().Timestamp().Logger()
	logger.Info().Msg("Starting gitlab-service...")

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to load configuration")
	}

	if err := cfg.Validate(); err != nil {
		logger.Fatal().Err(err).Msg("Invalid configuration")
	}

	// Create context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	traceShutdown, err := otel.InitTracing(ctx, cfg.Service.Name)
	if err != nil {
		logger.Warn().Err(err).Msg("Failed to initialize OTel tracing")
	}
	defer func() {
		if traceShutdown == nil {
			return
		}
		traceShutdown()
	}()

	token := cfg.GitLab.Token
	if token == "" && cfg.GitLab.TokenFile != "" {
		if data, err := os.ReadFile(cfg.GitLab.TokenFile); err == nil {
			token = strings.TrimSpace(string(data))
		} else {
			logger.Warn().Err(err).Str("token_file", cfg.GitLab.TokenFile).Msg("Failed to read GITLAB_TOKEN_FILE")
		}
	}
	token = strings.TrimSpace(token)

	if token == "" {
		logger.Warn().Msg("GitLab token is empty (from env or file), GitLab client will be unauthenticated")
	} else {
		logger.Info().Msg("GitLab token is set (from env or file)")
	}

	// Create GitLab client
	gitlabClient, err := service.NewGitLabClient(
		cfg.GitLab.URL,
		token,
		cfg.GitLab.VerifyTLS,
		&logger,
	)
	if err != nil {
		logger.Warn().Err(err).Msg("Failed to create GitLab client - service can still run without it")
		// Continue without GitLab client - service can still run
	}

	// Create service handler
	handler := service.NewHandler(gitlabClient, &logger)

	// Create NATS consumer
	consumer, err := nats.NewConsumer(
		cfg.NATS.URL,
		cfg.NATS.Subscriber.SubjectPrefix+".>", // Subscribe to all subjects under the prefix
		cfg.NATS.Subscriber.QueueGroup,
		handler,
	)
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to create NATS consumer")
	}
	defer consumer.Close()

	// Start NATS consumer in background
	go func() {
		logger.Info().Str("subject", cfg.NATS.Subscriber.SubjectPrefix+".>").Msg("Starting NATS consumer")
		if err := consumer.Start(ctx); err != nil && err != context.Canceled {
			logger.Error().Err(err).Msg("NATS consumer error")
		}
	}()

	// Wait for consumer to be ready
	select {
	case <-consumer.Ready():
		logger.Info().Msg("NATS consumer ready")
	case <-time.After(5 * time.Second):
		logger.Warn().Msg("Consumer readiness timeout, continuing anyway")
	}

	// Create registry client and register service
	registryClient := registry.NewClient(
		cfg.Registry.EngineURL,
		cfg.Service.Name,
		cfg.Service.Type,
		cfg.Service.Endpoint,
		cfg.Service.Metadata,
	)

	// Register with engine
	if err := registryClient.Register(ctx); err != nil {
		logger.Warn().Err(err).Msg("Failed to register with engine - service can still run")
	}

	// Start heartbeat in background with telemetry (#269)
	go func() {
		interval := cfg.Registry.HeartbeatInterval
		if interval <= 0 {
			interval = 30 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := registryClient.Heartbeat(ctx); err != nil {
					telemetry.ObserveHeartbeat("error")
					logger.Warn().Err(err).Msg("Heartbeat error, re-registering")
					if regErr := registryClient.Register(ctx); regErr != nil {
						logger.Warn().Err(regErr).Msg("Re-registration failed")
					}
				} else {
					telemetry.ObserveHeartbeat("success")
				}
			}
		}
	}()

	// Track start time for uptime
	startTime := time.Now()

	// Create and start HTTP server
	httpServer := server.NewServer(fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)).WithActionConsole(server.NewActionConsole(handler, cfg.Auth, cfg.Service.Metadata))

	go func() {
		httpServer.Start(
			startTime,
			func() bool { return consumer.IsConnected() },
			func() bool { return gitlabClient != nil && gitlabClient.IsConnected() },
		)
	}()

	// Wait for shutdown signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Info().Str("signal", sig.String()).Msg("Received shutdown signal")
	case <-ctx.Done():
		logger.Info().Msg("Context cancelled")
	}

	// Graceful shutdown
	logger.Info().Msg("Shutting down...")

	// Unregister from registry
	if err := registryClient.Unregister(context.Background()); err != nil {
		logger.Warn().Err(err).Msg("Failed to unregister")
	}

	// Stop heartbeat
	registryClient.Stop()

	// Stop HTTP server
	if err := httpServer.Stop(); err != nil {
		logger.Warn().Err(err).Msg("Failed to stop HTTP server")
	}

	// Cancel context to stop NATS consumer
	cancel()

	logger.Info().Msg("gitlab-service stopped")
}
