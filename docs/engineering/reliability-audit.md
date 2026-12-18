# Reliability, Security & Performance Engineering Audit

**Repository**: AI-Powered Distributed API Load Testing Platform  
**Audit Scope**: All Go services (`shared`, `api-gateway`, `load-tester`, `metrics-processor`), Node.js `ai-analyzer`, React/TypeScript `client`, PostgreSQL migrations, Redis integration, Kafka messaging, Prometheus/Grafana, and Docker Compose.

---

## 1. Existing Architecture & Service Responsibilities

```text
React Frontend (:5173)
        │  HTTP/REST
        ▼
Go API Gateway (:8080) ◄──► Redis (:6379) [test:{id}:status, metadata, results]
        │      │
        │      ├──► PostgreSQL (:5432 / host :5433) [load_tests, test_results, test_analyses, kafka_outbox]
        │      └──► AI Analyzer (:5000, Node.js + @google/genai)
        ▼
Kafka Topic: loadtest-jobs (DLQ: loadtest-jobs-dlq)
        │
        ▼
Go Load Tester Workers (:9090 metrics)
        │
        ▼
Kafka Topic: metrics (DLQ: metrics-dlq)
        │
        ▼
Go Metrics Processor (:9091 metrics) ──► PostgreSQL + Redis Cache Update
```

- **Go API Gateway (`services/api-gateway`)**: Validates test submissions, persists `load_tests` + `kafka_outbox` atomically, publishes to `loadtest-jobs`, relays pending outbox items, serves status/results/summary/history, executes single Workspace HTTP requests (`POST /api/v1/request`), and proxies AI analysis requests.
- **Go Load Tester (`services/load-tester`)**: Consumes `loadtest-jobs` (`group=workers`), executes concurrent HTTP requests via `Executor`, computes millisecond metrics/percentiles, updates live progress in Redis, and publishes `MetricsPayload` to `metrics`.
- **Go Metrics Processor (`services/metrics-processor`)**: Consumes `metrics` (`group=metrics-processor`), idempotently upserts `test_results`, updates `load_tests`, and refreshes/invalidates Redis keys.
- **Node.js AI Analyzer (`services/ai-analyzer`)**: Reads completed `load_tests` + `test_results`, enforces rate limits, invokes Gemini (`@google/genai`), validates JSON output, and caches analyses in `test_analyses`.
- **React Client (`client`)**: SPA with routes `/`, `/load-test`, `/results`, `/tests/:id`, `/requests`, `/settings`, and `*`.

---

## 2. Database Lifecycle & Schema

Current tables (`migrations/001_initial_schema.sql`):
- `load_tests` (`id UUID PK`, status `queued|running|completed|failed|cancelled`, counts, timestamps).
- `test_results` (`id BIGSERIAL PK`, `test_id UUID UNIQUE`, latencies in ms, `rps`, `error_rate`, `status_code_distribution`, `error_distribution`).
- `test_analyses` (`id BIGSERIAL PK`, `test_id UUID UNIQUE`, `model`, `performance_rating`, `summary`, `analysis JSONB`).
- `kafka_outbox` (`id BIGSERIAL PK`, `test_id`, `topic`, `payload`, `status pending|published|failed`, `attempts`, `last_error`).
- `schema_migrations` (`version PK`, `applied_at`).

**Identified Schema Gap**: `kafka_outbox` lacks `status = 'processing'`, `claimed_by`, `claimed_at`, `lease_expires_at`, and `next_attempt_at` columns required for safe multi-replica `FOR UPDATE SKIP LOCKED` lease claiming. Also `load_tests` benefits from a `worker_id` / `heartbeat_at` (or lease check) for stale `running` recovery.

---

## 3. Detailed Issues Found in Source Code

### Issue R1 — Unconditional Kafka Offset Commits & Unchecked DLQ Publishing (Worker)
- **File & Function**: `services/load-tester/worker.go` — `consumeLoop` (lines 249–258), `sendToDLQ` (lines 454–472).
- **Current Behavior**: `consumeLoop` calls `reader.CommitMessages(commitCtx, msg)` unconditionally even when `handleMessage(...)` returns an error. `sendToDLQ` does not return an error, does not retry, and uses the caller `ctx` (which may be cancelled during shutdown).
- **Failure Scenario**: Transient Kafka failure when publishing metrics or writing to DLQ still commits the `loadtest-jobs` offset, permanently losing the job message.
- **Root Cause**: Commit logic is outside error-handling branches and `sendToDLQ` swallows errors.
- **Proposed Correction**: Return `error` from `sendToDLQ` with bounded exponential backoff + jitter and independent bounded context on shutdown; classify errors as retryable vs permanent; commit offset **only** when processing succeeds OR DLQ publish is confirmed; on exhausted retries + DLQ failure, do not commit so Kafka redelivers.
- **Tests Needed**: Unit + real Kafka integration tests verifying no commit on failed processing/DLQ failure, commit on DLQ success, poison-message routing, and consumer restart redelivery.

### Issue R2 — Unchecked DLQ Publishing Before Offset Commit (Metrics Processor)
- **File & Function**: `services/metrics-processor/main.go` — `consumeMetricsLoop` (lines 199–217), `sendMetricsToDLQ` (lines 364–382).
- **Current Behavior**: On invalid payload or DB retry exhaustion, `sendMetricsToDLQ` logs errors and returns nothing, and `commitMessage` immediately commits the offset.
- **Failure Scenario**: If both PostgreSQL and Kafka DLQ are transiently unreachable, the metrics message offset is committed and the completed test metrics are permanently lost.
- **Root Cause**: `sendMetricsToDLQ` has `void` return and lacks retry/confirmation before commit.
- **Proposed Correction**: Return `error` from `sendMetricsToDLQ`, retry with exponential backoff + jitter, and skip `commitMessage` if DLQ write fails. Also increase `RequiredAcks` to `kafka.RequireAll` on critical writers (`loadtest-jobs`, `metrics`, DLQs) where broker ISR allows (single broker ISR=1 works with `RequireAll` and guarantees broker commit).
- **Tests Needed**: Integration/unit tests for DB outage -> retry exhaustion -> DLQ failure (no commit) vs DLQ success (commit).

### Issue S1 — SSRF Redirect Bypass & DNS Rebinding (TOCTOU) in Worker & Gateway Proxy
- **File & Function**: `services/load-tester/executor.go` — `NewExecutor` (lines 35–58), `doOne` (lines 168–217); `services/api-gateway/handlers.go` — `ExecuteWorkspaceRequest` (lines 480–491); `services/shared/validate/validate.go` — `ValidateTargetURLWithResolver` (lines 140–194).
- **Current Behavior**: URL is validated once before execution, then Go's default `http.Client` performs its own unrestricted DNS lookup in `net.Dialer.DialContext` and follows HTTP redirects (`301`/`302`/`307`/`308`) without validating redirect targets.
- **Failure Scenario**:
  1. A public URL returns `302 Location: http://169.254.169.254/latest/meta-data/` or `http://127.0.0.1:8080/metrics` — both `worker` and `gateway` `/api/v1/request` follow the redirect into internal infrastructure.
  2. An attacker DNS server returns a public IP on the first lookup (validation) and `127.0.0.1` on the second lookup (`DialContext`), bypassing SSRF validation (DNS rebinding).
  3. Alternate IP representations (`0x7f000001`, octal `0177.0.0.1`, integer `2130706433`, IPv4-mapped IPv6 `::ffff:127.0.0.1`) or non-canonical host formats need consistent resolution + IP validation at dial time.
- **Root Cause**: Validation is decoupled from the TCP dialer and redirect policy.
- **Proposed Correction**: Build a centralized SSRF-safe `http.Client` / `http.Transport` factory in `services/shared/validate` (`NewSafeHTTPClient` / `NewSafeTransport`):
  - Custom `DialContext` resolves the target hostname once, validates **every** returned IP via `IsRestrictedIP` (handling IPv4, IPv6, IPv4-mapped IPv6, loopback, private, link-local, metadata, CGNAT, multicast, unspecified), and dials **only** the validated IP address directly (`net.JoinHostPort(validIP.String(), port)`) while preserving TLS `ServerName` verification.
  - `CheckRedirect` validates every redirect URL (scheme, credentials, host, DNS/IP) and enforces a strict redirect cap (max 5 hops; optionally configurable, rejecting private redirect targets).
  - Reuse this exact factory in both `load-tester` `Executor` and `api-gateway` `httpClient` for `/api/v1/request`.
- **Tests Needed**: Dedicated security test suite with local `httptest` redirect servers and mock DNS resolvers simulating localhost, private IPv4/IPv6, IPv4-mapped IPv6, redirect-to-private, redirect loops, alternate IPs, and DNS rebinding.

### Issue R3 — Non-Idempotent Job Claiming & Re-Execution Risk
- **File & Function**: `services/load-tester/worker.go` — `handleMessage` (lines 288–305).
- **Current Behavior**: Queries `SELECT status` separately, then executes `UPDATE load_tests SET status = 'running' WHERE id = $1 AND status IN ('queued', 'running')` without inspecting `RowsAffected()`.
- **Failure Scenario**:
  1. Two workers receive duplicate Kafka deliveries of the same job; both match `status IN ('queued', 'running')` and both execute the full HTTP load test simultaneously.
  2. A redelivered Kafka message for a `completed` or `failed` test executes `UPDATE` (0 rows affected), ignores the result, and re-runs the load test against the target API.
- **Root Cause**: Transition allows `'running'` and does not enforce atomic single-claim `RowsAffected() == 1`.
- **Proposed Correction**: Atomically claim only `WHERE id = $1 AND status = 'queued'` (returning `RowsAffected()` and/or `RETURNING status`), recording `worker_id` and `claimed_at`. If `RowsAffected() == 0`, skip execution cleanly (log existing status and commit offset). Add deliberate stale-`running` reaper policy: jobs stuck in `running` past a configurable stale lease (`STALE_JOB_TIMEOUT`, e.g., 10 minutes without completion) are transitioned to `failed` (`error_message = 'worker crashed or timed out before completion'`) rather than silently re-executing external HTTP traffic.
- **Tests Needed**: Concurrent PostgreSQL tests with two workers racing to claim the same job, duplicate delivery of completed/cancelled jobs, and stale-job recovery.

### Issue R4 — Uncoordinated Transactional Outbox Relay Under Multiple Replicas
- **File & Function**: `services/api-gateway/outbox.go` — `processBatch` (lines 50–135); `services/api-gateway/handlers.go` — `CreateTest` (lines 207–221).
- **Current Behavior**: `processBatch` runs a plain `SELECT ... WHERE o.status = 'pending'` without row locking or lease ownership, while `CreateTest` also attempts an uncoordinated Kafka publish outside the DB lock.
- **Failure Scenario**: Multiple gateway replicas claim and publish the exact same pending outbox rows simultaneously, or a crashed replica leaves work ambiguous.
- **Root Cause**: Missing `SELECT ... FOR UPDATE SKIP LOCKED` lease claiming in PostgreSQL.
- **Proposed Correction**: Migration `002_reliability_upgrades.sql` adding `claimed_by`, `claimed_at`, `lease_expires_at`, and `processing` state to `kafka_outbox`. Claim batches atomically in a transaction using `SELECT ... FROM kafka_outbox WHERE (status = 'pending' OR (status = 'processing' AND lease_expires_at < NOW())) ... FOR UPDATE SKIP LOCKED`, set `status = 'processing', claimed_by = $1, lease_expires_at = NOW() + interval '30 seconds'`, publish to Kafka outside the DB lock, then mark `'published'` or release back to `'pending'` (or `'failed'` + fail `load_tests` when `attempts >= maxOutboxAttempts`). In `CreateTest`, insert outbox as `'processing'` with a short lease (15s) owned by the request handler during immediate publish, and update to `'published'` or `'pending'` based on the publish result.
- **Tests Needed**: Concurrent multi-relay PostgreSQL tests verifying zero double-claims, lease expiration recovery, and retry exhaustion failure transition.

### Issue R5 — Cancellation vs Completion/Failure State Races
- **File & Function**: `services/load-tester/worker.go` (`markTestFailed`, `isTestCancelled`, lines 400–452); `services/metrics-processor/main.go` (`saveMetricsTx`, `updateRedisAfterSave`, lines 319–353); `services/api-gateway/store.go` (`CancelTest`, lines 324–353).
- **Current Behavior**:
  1. `markTestFailed` runs `UPDATE load_tests SET status = 'failed' ... WHERE id = $1` with no `status IN ('queued', 'running')` guard, allowing failure to overwrite `completed` or `cancelled`.
  2. `metrics-processor` `saveMetricsTx` preserves `'cancelled'` in SQL (`CASE WHEN status = 'cancelled' ...`), **but** `updateRedisAfterSave` unconditionally writes `m.Status` (`completed`) to Redis, causing Redis cache divergence!
  3. `isTestCancelled` short-circuits on Redis cache hit: if `CancelTest` updated PostgreSQL while Redis failed, `isTestCancelled` reads stale `running` from Redis and never detects cancellation.
- **Root Cause**: Unconditional SQL updates and non-transactional cache status assumptions.
- **Proposed Correction**:
  - Guard all terminal updates: `markTestFailed` only updates `WHERE id = $1 AND status IN ('queued', 'running')`.
  - In `saveMetricsTx`, use `UPDATE load_tests ... WHERE id = $1 AND status IN ('queued', 'running', 'cancelled') RETURNING status` (never overwriting `completed` or `failed`, and preserving `cancelled`), and pass the returned `finalStatus` to `updateRedisAfterSave`.
  - Document cancellation semantics explicitly: **graceful in-flight abort** — cancellation stops scheduling new requests immediately, cancels in-flight HTTP request contexts, persists partial metrics (`status = 'cancelled'`), and preserves terminal state invariants.
  - Fix `isTestCancelled` so a Redis `cancelled` hit returns `true` immediately, while non-cancelled still checks PostgreSQL (or Redis is only treated as an early-cancel accelerator).
- **Tests Needed**: Repeated concurrent race tests (cancellation vs completion, cancellation vs failure, double cancel, cancel during metrics publish) asserting terminal state invariants and zero goroutine leaks.

### Issue R6 — Liveness vs Readiness Conflation
- **File & Function**: `services/api-gateway/handlers.go` (`Health`, `Ready`, lines 569–641); `services/load-tester/worker.go` (`startMetricsServer`, lines 187–200); `services/metrics-processor/main.go` (`startMetricsServer`, lines 140–153); `services/ai-analyzer/src/app.js` (`GET /health`, lines 34–45).
- **Current Behavior**:
  - Worker and Metrics Processor expose `/health` returning `503` when PostgreSQL is down (blocking liveness during temporary DB restart) and have no `/ready` endpoint or Kafka check.
  - Gateway `/ready` only dials TCP on Kafka broker without verifying topic/metadata readiness (`ReadPartitions`), and `Health` performs synchronous serial checks against 4 deps.
- **Proposed Correction**:
  - Separate `/live` (or `/healthz` process liveness, always `200` when event loop/HTTP server responds) and `/ready` (dependency readiness with bounded timeouts: PostgreSQL + Kafka broker/topic check for Go services; DB pool for AI Analyzer).
  - Keep `/health` on Gateway executing dependency checks concurrently with short timeouts (for `Settings.tsx` UI compatibility) and returning `200` while `/ready` returns `200` or `503`.
  - Update `docker-compose.yml` healthchecks to probe `/ready`.

### Issue F1 — Frontend Polling Concurrency, Timeouts & Unmount Safety
- **File & Function**: `client/src/services/api.ts` (`requestJson`); `client/src/pages/LoadTest.tsx` (`startPolling`); `client/src/pages/TestDetail.tsx` (`useEffect` poll).
- **Current Behavior**: `requestJson` has no request timeout (`AbortSignal.timeout`), and `setInterval` pollers in `LoadTest.tsx` / `TestDetail.tsx` do not guard against overlapping slow poll calls or updates after unmount / test re-submission.
- **Proposed Correction**: Add bounded `fetch` timeout + `AbortSignal` support in `api.ts`, and guard polling loops with mounted refs, active-test-ID refs, and `inFlight` checks to prevent overlapping or stale state updates.

### Issue O1 — Observability Gaps
- **Files**: `services/api-gateway/handlers.go`, `services/load-tester/worker.go`, `services/metrics-processor/main.go`, `services/shared/db/db.go`, `services/shared/cache/redis.go`, `monitoring/grafana/dashboards/loadtest-platform.json`.
- **Current Behavior**: Missing active request gauges, job cancelled/started counters, per-request latency histogram on worker, Kafka retry/DLQ counters, duplicate-prevented counter on processor, DB `sql.DBStats` / Redis hit-miss metrics.
- **Proposed Correction**: Add bounded low-cardinality Prometheus metrics across Gateway, Worker, Metrics Processor, Redis, and DB pool, and update Grafana dashboard panels to visualize them cleanly.

---

## 4. Files Requiring Modification
- `migrations/002_reliability_upgrades.sql` & `services/shared/db/migrations/002_reliability_upgrades.sql`
- `services/shared/validate/*` (SSRF-safe HTTP client/transport + redirect & DNS rebinding protection)
- `services/shared/cache/redis.go` (optional hit/miss/error Prometheus hooks)
- `services/shared/db/db.go` (DB stats exporter)
- `services/api-gateway/outbox.go`, `store.go`, `handlers.go`, `main.go`
- `services/load-tester/worker.go`, `executor.go`
- `services/metrics-processor/main.go`
- `services/ai-analyzer/src/app.js`
- `docker-compose.yml`, `monitoring/grafana/dashboards/loadtest-platform.json`
- `client/src/services/api.ts`, `client/src/pages/LoadTest.tsx`, `client/src/pages/TestDetail.tsx`
- New comprehensive unit, security, concurrency, integration, and performance test suites + `docs/engineering/*` and `docs/performance/*`.
