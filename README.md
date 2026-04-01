# diskmon

## Phase 1 implemented baseline

This repository now includes a Phase 1 hardening baseline focused on reliability and maintainability:

- Layering foundation: `internal/service` introduced as application layer for settings/update workflow.
- API contract unification: JSON envelope with `data` / `error` and stable error codes.
- Request policy hardening: `/api/settings` requires `application/json`, size-limited body, unknown-field rejection.
- Collector governance baseline: bounded parallel disk collection and per-disk execution timeout.
- Security baseline: common security headers middleware.
- Operability baseline: `/healthz` endpoint with database ping check.
- Regression guardrails: initial unit/handler tests for settings decode/validation and API envelope behavior.

## API response envelope

Successful responses:

```json
{
  "data": {}
}
```

Error responses:

```json
{
  "error": {
    "code": "INVALID_ARGUMENT",
    "message": "human readable message",
    "request_id": "optional request id"
  }
}
```

## Health check

- `GET /healthz`: returns `200` when process and DB are healthy, `503` otherwise.
