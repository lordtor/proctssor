# GitLab Service

`gitlab-service` is an async integration worker for BPMN service tasks.
It receives commands from NATS (`wf.cmd.service.gitlab-service.*`) and
returns service responses back to engine.

## Configuration

Configuration sources:
1. Environment variables (primary in docker-compose)
2. Optional `config.yaml` (loaded when present)

Main variables:
- `NATS_URL` (default `nats://localhost:4222`)
- `ENGINE_URL` (default `http://engine:8080`)
- `SERVER_HOST` (default `0.0.0.0`)
- `SERVER_PORT` (default `8081`)
- `GITLAB_URL` (default `https://gitlab.com`)
- `GITLAB_TOKEN` (required for authenticated API operations)
- `GITLAB_TOKEN_FILE` (optional secret file fallback for token)
- `GITLAB_VERIFY_TLS` (default `true`)
- `HEARTBEAT_INTERVAL` (default `30s`)
- `SERVICE_ENDPOINT` (default `http://gitlab-service:8081`)
- `OTEL_EXPORTER_OTLP_ENDPOINT` (enables tracing when set)
- `OTEL_EXPORTER_OTLP_INSECURE` (optional, for non-TLS OTLP endpoint)
- `OTEL_TRACES_SAMPLER_ARG` (trace sampling ratio in range `0..1`, default `1.0`)

## Supported Workflow Operations

Core:
- `create_mr`, `get_merge_request`, `approve_merge_request`
- `create_issue`, `get_issue`, `add_comment`
- `create_pipeline`, `get_commit_status`
- `get_project`

Groups/projects:
- `create_project`
- `create_project_from_template`
- `ensure_values_project` (create values repo if missing and bootstrap expected files)
- `ensure_values_project_from_template` (backward-compatible alias to `ensure_values_project`)
- `create_group`
- `ensure_group` (resolve group by name or create if missing)
- `add_member_to_group`
- `fork_project`
- `delete_fork_relation`
- `share_project_with_group`
- `get_group_id_by_name`
- `get_user_id_by_email`
- `create_group_access_token`

Mirrors:
- `pull_mirror_project` (create project with pull-mirror import)
- `create_project_mirror` (create push mirror)
- `update_project_mirror` (update push mirror, optional URL replacement)
- `list_project_mirrors` (list push mirrors)
- `delete_project_mirror` (delete push mirror)
- `build_authenticated_url` (compose mirror URL with optional username/password)

Utility:
- `encode_base64`, `decode_base64`
- `health_check`

## HTTP Endpoints

- `GET /health` — NATS connectivity; drives the container health check
- `GET /ready` — NATS plus GitLab reachability (cached 30s); 503 without a working token
- `GET /live` — process is running, no dependencies
- `GET /info`
- `GET /metrics`
- `GET /openapi.yaml`
- `GET /docs` (redirect to `/openapi.yaml`)
- `GET /api/v1/operations` — Action Console operation list and access levels
- `POST /api/v1/operations/{operation}` — run an Action Console operation
- `GET /api/v1/projects/{project}/options/{kind}` — project lookup options
- `GET /api/v1/mirrors/manual-activity` — manual mirror activity
- `POST /api/v1/mirrors/operations/{operation}` — run a mirror operation
## Notes

- Service logs use standard Go logger (`log.Printf`).
- Prometheus metrics are available on `/metrics`.
- OpenTelemetry tracing is enabled when `OTEL_EXPORTER_OTLP_ENDPOINT` is configured.
