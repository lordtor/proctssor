package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sonarqube-service/internal/config"
	"sonarqube-service/internal/nats"
	"sonarqube-service/internal/registry"
	"sonarqube-service/internal/server"
	"sonarqube-service/internal/service"
	"github.com/lordtor/workflow-sdk/otel"
	"github.com/rs/zerolog"
)

func main() {
	logger := zerolog.New(os.Stderr).With().Timestamp().Logger()
	logger.Info().Msg("Starting sonarqube-service...")

	cfg, err := config.Load()
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to load configuration")
	}

	if err := cfg.Validate(); err != nil {
		logger.Fatal().Err(err).Msg("Invalid configuration")
	}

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
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		traceShutdown()
	}()

	token := cfg.SonarQube.Token
	if token == "" && cfg.SonarQube.TokenFile != "" {
		if data, err := os.ReadFile(cfg.SonarQube.TokenFile); err == nil {
			token = strings.TrimSpace(string(data))
		} else {
			logger.Warn().Err(err).Str("token_file", cfg.SonarQube.TokenFile).Msg("Failed to read SONARQUBE_TOKEN_FILE")
		}
	}
	token = strings.TrimSpace(token)

	if token == "" {
		logger.Warn().Msg("SonarQube token is empty (from env or file), SonarQube client will be unauthenticated")
	} else {
		logger.Info().Msg("SonarQube token is set (from env or file)")
	}

	sonarqubeClient := service.NewSonarQubeClient(
		cfg.SonarQube.URL,
		token,
		cfg.SonarQube.VerifyTLS,
		&logger,
	)

	handler := service.NewHandler(sonarqubeClient, &logger)

	consumer, err := nats.NewConsumer(
		cfg.NATS.URL,
		cfg.NATS.Subscriber.SubjectPrefix+".>",
		cfg.NATS.Subscriber.QueueGroup,
		handler,
	)
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to create NATS consumer")
	}
	defer consumer.Close()

	go func() {
		logger.Info().Str("subject", cfg.NATS.Subscriber.SubjectPrefix+".>").Msg("Starting NATS consumer")
		if err := consumer.Start(ctx); err != nil && err != context.Canceled {
			logger.Error().Err(err).Msg("NATS consumer error")
		}
	}()

	select {
	case <-consumer.Ready():
		logger.Info().Msg("NATS consumer ready")
	case <-time.After(5 * time.Second):
		logger.Warn().Msg("Consumer readiness timeout, continuing anyway")
	}

	registryClient := registry.NewClient(
		cfg.Registry.EngineURL,
		cfg.Service.Name,
		cfg.Service.Type,
		cfg.Service.Endpoint,
		cfg.Service.Metadata,
	)

	if err := registryClient.Register(ctx); err != nil {
		logger.Warn().Err(err).Msg("Failed to register with engine - service can still run")
	}

	go registryClient.StartHeartbeat(ctx, cfg.Registry.HeartbeatInterval)

	startTime := time.Now()

	httpServer := server.NewServer(fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port))

	go func() {
		httpServer.Start(
			startTime,
			func() bool { return consumer.IsConnected() },
			func() bool { return sonarqubeClient != nil && sonarqubeClient.IsConnected() },
		)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Info().Str("signal", sig.String()).Msg("Received shutdown signal")
	case <-ctx.Done():
		logger.Info().Msg("Context cancelled")
	}

	logger.Info().Msg("Shutting down...")

	if err := registryClient.Unregister(context.Background()); err != nil {
		logger.Warn().Err(err).Msg("Failed to unregister")
	}

	registryClient.Stop()

	if err := httpServer.Stop(); err != nil {
		logger.Warn().Err(err).Msg("Failed to stop HTTP server")
	}

	cancel()

	logger.Info().Msg("sonarqube-service stopped")
}
