package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"gitlab-service/internal/telemetry"

	sdkserver "github.com/lordtor/workflow-sdk/server"
)

type Server struct {
	addr          string
	server        *http.Server
	actionConsole http.Handler
}

type HealthResponse = sdkserver.HealthResponse

func NewServer(addr string) *Server {
	return &Server{
		addr: addr,
	}
}

func (s *Server) WithActionConsole(handler http.Handler) *Server {
	s.actionConsole = handler
	return s
}

func (s *Server) Start(startTime time.Time, natsConnected func() bool, gitlabConnected func() bool) {
	mux := http.NewServeMux()

	// NATS is the service's own infrastructure: without it no command ever arrives,
	// so it belongs in health. GitLab is a third party — an outage there stops the
	// service from serving, but the process is fine, so it only gates readiness.
	health := func() []sdkserver.DependencyCheck {
		natsOK := natsConnected != nil && natsConnected()
		telemetry.SetDependencyStatus("nats", natsOK)
		return []sdkserver.DependencyCheck{{Name: "nats", OK: natsOK}}
	}

	readiness := func() []sdkserver.DependencyCheck {
		checks := health()
		gitlabOK := gitlabConnected != nil && gitlabConnected()
		telemetry.SetDependencyStatus("gitlab", gitlabOK)
		return append(checks, sdkserver.DependencyCheck{Name: "gitlab", OK: gitlabOK})
	}

	sdkserver.RegisterHealthEndpointsWithReadiness(mux, "gitlab-service", startTime, health, readiness)

	if s.actionConsole != nil {
		mux.Handle("/api/v1/", s.actionConsole)
	}

	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		info := map[string]interface{}{
			"name":        "gitlab-service",
			"version":     "1.0.0",
			"description": "GitLab integration service for workflow automation",
			"endpoints": []string{
				"GET /health - Health check",
				"GET /ready - Readiness check",
				"GET /live - Liveness check",
				"GET /info - Service information",
				"GET /metrics - Prometheus metrics",
				"GET /openapi.yaml - OpenAPI specification",
				"GET /docs - OpenAPI shortcut",
				"GET /api/v1/operations - Action Console operations",
				"POST /api/v1/operations/{operation} - Run Action Console operation",
				"GET /api/v1/projects/{project}/options/{kind} - Project lookup options",
				"GET /api/v1/mirrors/manual-activity - Manual mirror activity",
				"POST /api/v1/mirrors/operations/{operation} - Run mirror operation",
			},
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(info)
	})

	mux.HandleFunc("/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		data, err := os.ReadFile("api/openapi.yaml")
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "openapi spec not found",
				"details": err.Error(),
			})
			return
		}

		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(data)
	})

	mux.HandleFunc("/docs", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/openapi.yaml", http.StatusTemporaryRedirect)
	})

	mux.Handle("/metrics", telemetry.Handler())

	s.server = &http.Server{
		Addr:         s.addr,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	log.Printf("Starting HTTP server on %s", s.addr)
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Failed to start HTTP server: %v", err)
	}
}

func (s *Server) Stop() error {
	if s.server != nil {
		return s.server.Close()
	}
	return nil
}

func NewMux() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "gitlab-service is running")
	})

	return mux
}
