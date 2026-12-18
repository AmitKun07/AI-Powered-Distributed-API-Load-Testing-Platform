# API & Messaging Reference

Base URL: `http://localhost:8080`

## Gateway REST Endpoints

### Health & Monitoring
- `GET /health` — Liveness & dependency status (`postgres`, `redis`, `kafka`, `ai_analyzer`). Never exposes credentials.
- `GET /ready` — Readiness probe (`200` when PostgreSQL and Kafka are reachable, `503` otherwise).
- `GET /metrics` — Prometheus metrics exposition.

### Configuration
- `GET /api/v1/config` — Returns safe server limits (`max_requests`, `max_concurrency`, `default_timeout_ms`, `max_timeout_ms`, `max_body_bytes`, `allow_private_targets`, `allow_3xx_success`, `supported_methods`).

### Load Tests
- `POST /api/v1/tests` (legacy alias: `POST /test`)
  - Request body:
    ```json
    {
      "test_name": "Users endpoint smoke test",
      "url": "https://httpbin.org/get",
      "method": "GET",
      "requests": 100,
      "concurrency": 10,
      "timeout_ms": 10000,
      "headers": { "Accept": "application/json" },
      "body": ""
    }
    ```
  - Response (`202 Accepted`):
    ```json
    {
      "test_id": "11111111-1111-4111-8111-111111111111",
      "status": "queued",
      "message": "Load test queued",
      "created_at": "2026-12-16T19:00:00Z",
      "outbox_pending": false
    }
    ```

- `GET /api/v1/tests?search=&status=all&sort=newest&page=1&limit=20` — Paginated test history with embedded result summaries.
- `GET /api/v1/tests/:id` — Full test configuration, status, and result record.
- `GET /api/v1/tests/:id/status` — Fast status check (served from Redis `test:{id}:status` with PostgreSQL fallback; includes `cache_source` and `elapsed_ms`).
- `GET /api/v1/tests/:id/results` — Full completed metrics record (served from Redis `test:{id}:results` with PostgreSQL fallback).
- `POST /api/v1/tests/:id/cancel` — Cancels a `queued` or `running` test.
- `GET /api/v1/summary` — Dashboard KPIs and recent time-series points.
- `GET /results` — Backward-compatible alias returning recent `test_results` rows.

### Request Workspace Proxy
- `POST /api/v1/request` — Executes a single SSRF-validated HTTP request and returns `{ status_code, status_text, duration_ms, headers, body, size_bytes, truncated }`.

### AI Analysis (Proxied by Gateway & Served by AI Analyzer `:5000`)
- `POST /api/v1/analyze/:test_id` — Generates structured Gemini performance insights for a completed test (or returns cached DB analysis unless `{ "force": true }` or `?refresh=true`).
- `GET /api/v1/analyze/:test_id` — Retrieves persisted AI analysis (`404` if not yet generated).

## Versioned Kafka Message Contracts (`v1`)

### Topic: `loadtest-jobs`
```json
{
  "version": "v1",
  "test_id": "uuid",
  "test_name": "Smoke test",
  "url": "https://httpbin.org/get",
  "method": "GET",
  "headers": { "Accept": "application/json" },
  "body": "",
  "requests": 100,
  "concurrency": 10,
  "timeout_ms": 10000,
  "created_at": "2026-12-16T19:00:00Z"
}
```

### Topic: `metrics`
```json
{
  "version": "v1",
  "test_id": "uuid",
  "url": "https://httpbin.org/get",
  "status": "completed",
  "total_requests": 100,
  "successful_requests": 98,
  "failed_requests": 2,
  "average_latency_ms": 120.5,
  "p50_latency_ms": 100.0,
  "p90_latency_ms": 180.0,
  "p95_latency_ms": 220.0,
  "p99_latency_ms": 350.0,
  "min_latency_ms": 40.0,
  "max_latency_ms": 500.0,
  "rps": 150.5,
  "error_rate": 2.0,
  "duration_ms": 664.45,
  "status_codes": { "200": 98, "500": 2 },
  "error_reasons": { "http_500": 2 },
  "completed_at": "2026-12-16T19:00:02Z"
}
```
