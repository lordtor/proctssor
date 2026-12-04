package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"sonarqube-service/internal/telemetry"

	sdkserver "github.com/lordtor/workflow-sdk/server"
)

type Server struct {
	addr   string
	server *http.Server
}

type HealthResponse = sdkserver.HealthResponse

func NewServer(addr string) *Server {
	return &Server{
		addr: addr,
	}
}

func (s *Server) Start(startTime time.Time, natsConnected func() bool, sonarqubeConnected func() bool) {
	mux := http.NewServeMux()

	sdkserver.RegisterHealthEndpoints(mux, "sonarqube-service", startTime, func() []sdkserver.DependencyCheck {
		natsOK := natsConnected != nil && natsConnected()
		sonarqubeOK := sonarqubeConnected != nil && sonarqubeConnected()
		telemetry.SetDependencyStatus("nats", natsOK)
		telemetry.SetDependencyStatus("sonarqube", sonarqubeOK)
		return []sdkserver.DependencyCheck{
			{Name: "nats", OK: natsOK},
			{Name: "sonarqube", OK: sonarqubeOK},
		}
	})

	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		info := map[string]interface{}{
			"name":        "sonarqube-service",
			"version":     "1.0.0",
			"description": "SonarQube integration service for workflow automation",
			"endpoints": []string{
				"GET /health - Health check",
				"GET /ready - Readiness check",
				"GET /live - Liveness check",
				"GET /info - Service information",
				"GET /metrics - Prometheus metrics",
				"GET /openapi.yaml - OpenAPI specification",
				"GET /docs - OpenAPI shortcut",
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
		fmt.Fprintf(w, "sonarqube-service is running")
	})

	return mux
}
