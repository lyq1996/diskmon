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

## Phase 2 enhancements

- SMART read APIs now return the same JSON envelope contract (`data` / `error`) as other APIs.
- SMART query/business extraction is centralized in `internal/service` to reduce web-layer logic leakage.
- Trend API supports robust numeric extraction (including numeric strings) and returns summary metadata:
  - `total_records`
  - `matched_records`
  - `non_numeric_count`
- Notification flow supports both failure and recovery webhook events (`FAILED` / `RECOVERED`) with per-disk suppression for repeated failures.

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
