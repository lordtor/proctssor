# Build stage
FROM golang:1.25-alpine AS builder

# Install build dependencies
RUN apk add --no-cache git

# Set working directory
WORKDIR /workspace

# Copy local shared module first
COPY sdk/ sdk/

# Create service directory structure
RUN mkdir -p sonarqube-service

WORKDIR /workspace/sonarqube-service

# Copy go mod files
COPY sonarqube-service/go.mod sonarqube-service/go.sum ./
RUN go mod download

# Copy source code
COPY sonarqube-service/. .

# Build the application
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o sonarqube-service ./cmd/server/

# Production stage
FROM alpine:3.20

# Install ca-certificates
RUN apk --no-cache add ca-certificates

# Set working directory
WORKDIR /app

# Copy binary from builder
COPY --from=builder /workspace/sonarqube-service/sonarqube-service /bin/server
COPY --from=builder /workspace/sonarqube-service/api/openapi.yaml /app/api/openapi.yaml
COPY --from=builder /workspace/sonarqube-service/config.yaml /app/config.yaml
COPY --from=builder /workspace/sonarqube-service/internal/template/init-scripts/ /app/internal/template/init-scripts/

# Expose port
EXPOSE 8087

# Health check
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:8087/health || exit 1

# Run the application
ENTRYPOINT ["/bin/server"]
