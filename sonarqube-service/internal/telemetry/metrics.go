package telemetry

import (
	"net/http"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	registerOnce sync.Once

	workflowCommandsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sonarqube_service_workflow_commands_total",
			Help: "Total number of workflow commands processed by sonarqube-service.",
		},
		[]string{"operation", "status", "error_code"},
	)

	workflowCommandDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sonarqube_service_workflow_command_duration_seconds",
			Help:    "Workflow command processing duration in seconds.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"operation", "status"},
	)

	workflowResponsesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sonarqube_service_workflow_responses_total",
			Help: "Total number of responses sent by sonarqube-service.",
		},
		[]string{"status", "error_code"},
	)

	workflowCommandsInFlight = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "sonarqube_service_workflow_commands_in_flight",
			Help: "Current number of workflow commands in processing.",
		},
	)

	dependencyUp = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sonarqube_service_dependency_up",
			Help: "Dependency availability status (1 = up, 0 = down).",
		},
		[]string{"dependency"},
	)
)

func ensureRegistered() {
	registerOnce.Do(func() {
		prometheus.MustRegister(
			workflowCommandsTotal,
			workflowCommandDurationSeconds,
			workflowResponsesTotal,
			workflowCommandsInFlight,
			dependencyUp,
		)
	})
}

func Handler() http.Handler {
	ensureRegistered()
	return promhttp.Handler()
}

func IncInFlight() {
	ensureRegistered()
	workflowCommandsInFlight.Inc()
}

func DecInFlight() {
	ensureRegistered()
	workflowCommandsInFlight.Dec()
}

func ObserveCommand(operation, status, errorCode string, durationSeconds float64) {
	ensureRegistered()
	if operation == "" {
		operation = "unknown"
	}
	if status == "" {
		status = "unknown"
	}
	if errorCode == "" {
		errorCode = "none"
	}

	workflowCommandsTotal.WithLabelValues(operation, status, errorCode).Inc()
	workflowCommandDurationSeconds.WithLabelValues(operation, status).Observe(durationSeconds)
}

func ObserveResponse(status, errorCode string) {
	ensureRegistered()
	if status == "" {
		status = "unknown"
	}
	if errorCode == "" {
		errorCode = "none"
	}

	workflowResponsesTotal.WithLabelValues(status, errorCode).Inc()
}

func SetDependencyStatus(name string, up bool) {
	ensureRegistered()
	if name == "" {
		name = "unknown"
	}
	if up {
		dependencyUp.WithLabelValues(name).Set(1)
	} else {
		dependencyUp.WithLabelValues(name).Set(0)
	}
}
