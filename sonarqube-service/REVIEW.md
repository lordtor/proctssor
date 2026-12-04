# Service Review: SonarQube Service
**Status:** ✅ Etalon (Standard)

## What is done well
- **Resilience**: Proper graceful shutdown and health check integration.
- **Security**: Support for both environment variables and token files for secrets.
- **Observability**: Full integration with OpenTelemetry and structured logging via `zerolog`.
- **Patterns**: Strict adherence to the workflow-sdk contract.

## Observations & Risks
- **Boilerplate Duplication**: The `main.go` contains ~150 lines of infrastructure code that is nearly identical to other services. This makes global changes (e.g., changing registry logic) tedious.

## Recommendations for Improvement
- [ ] **Move boilerplate to SDK**: Transition the startup logic into a shared SDK function (e.g., `sdk.Run()`) to reduce `main.go` to just a few lines of configuration.

## Pre-Migration Checklist (Separate Repo)
- [ ] Verify that `go.mod` points to the remote `lordtor/workflow-sdk`.
- [ ] Ensure Dockerfile is autonomous and doesn't rely on local relative paths.
- [ ] Verify that all environment variables are documented in the README/config.