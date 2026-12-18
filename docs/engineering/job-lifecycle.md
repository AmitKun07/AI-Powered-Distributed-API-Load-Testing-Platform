# Distributed Job Lifecycle, Idempotency & Cancellation

## 1. State Machine

Each load test receives a PostgreSQL-backed UUID (`id`) and follows a strict state machine in `load_tests`:

```text
   [POST /api/v1/tests]
           │
           ▼
        queued ────(POST /cancel)────► cancelled (terminal)
           │
    (Worker Atomic Claim)
           │
           ▼
        running ───(POST /cancel)────► cancelled (terminal)
           │
           ├──(Execution Error / Stale Reaper)──► failed (terminal)
           │
           └──(Metrics Processor Tx)─────────────► completed (terminal)
```

Terminal states (`completed`, `failed`, `cancelled`) are invariant and cannot overwrite one another.

---

## 2. Atomic Claiming & Worker Idempotency (`services/load-tester/worker.go`)

Kafka guarantees at-least-once delivery, meaning multiple worker replicas or consumer restarts may deliver the same `loadtest-jobs` message more than once:

1. **Conditional Atomic Claim**: `claimQueuedJob` executes:
   ```sql
   UPDATE load_tests
   SET status = 'running', started_at = NOW(), claimed_by = $2, claimed_at = NOW()
   WHERE id = $1 AND status = 'queued'
   ```
   The worker inspects `res.RowsAffected()`. Only the single worker that gets `rows == 1` proceeds with execution.
2. **Duplicate / Terminal Delivery Handling**: If `rows == 0`, the worker queries the existing row status (`queued`, `running`, `completed`, `failed`, or `cancelled`) and exits cleanly with `nil` so the offset is safely committed without re-executing external HTTP requests.
3. **Stale Job Reaper**: A background reaper (`reapStaleRunningJobs`) inspects `load_tests` rows stuck in `running` whose `claimed_at` exceeds the stale threshold (15 minutes) and transitions them to `failed` with a clear error message rather than silently re-running requests that may already have hit external systems.

---

## 3. Metrics Persistence Idempotency (`services/metrics-processor/main.go`)

In `saveMetricsTx`:
1. Acquires a row-level lock on the parent `load_tests` record with `SELECT status FROM load_tests WHERE id = $1 FOR UPDATE`.
2. Inserts or updates `test_results` with `ON CONFLICT (test_id) DO UPDATE ... RETURNING (xmax = 0)`. When `xmax != 0` (`inserted == false`), `metrics_duplicates_prevented_total` is incremented and status transition logic preserves existing terminal state integrity.
3. Conditional `load_tests` status update:
   - Never overwrites `completed` or `failed`.
   - If `load_tests.status = 'cancelled'`, preserves `'cancelled'` while still persisting partial execution metrics captured prior to cancellation.
   - Only transitions `queued` / `running` -> `'completed'` (or `'failed'` on fatal error).
4. Synchronizes Redis (`test:{id}:status`, `test:{id}:results`) using `finalStatus` after database commit.

---

## 4. Cancellation Policy & Race Prevention

Cancellation (`POST /api/v1/tests/:id/cancel`) is **graceful stop + immediate state lock**:
1. Gateway atomically updates `load_tests.status = 'cancelled'` ONLY `WHERE id = $1 AND status IN ('queued', 'running')`, writes `"cancelled"` to Redis (`test:{id}:status`), and logs cancellation. If the test is already `completed`, `failed`, or `cancelled`, cancellation cannot overwrite it.
2. Active `load-tester` execution watches cancellation via a background poller checking **both** Redis (`test:{id}:status`) and PostgreSQL (`isTestCancelled`), canceling the execution `context.Context` immediately when `cancelled` is observed.
3. Stopping the executor context halts scheduling of new HTTP requests, allows bounded cleanup of in-flight goroutines (`sync.WaitGroup` + HTTP request cancellation), publishes partial metrics collected so far, and commits final metrics without overwriting `'cancelled'`.

---

## 5. Health vs Readiness Separation

| Service | Liveness Endpoint | Readiness Endpoint | Critical Dependencies Checked on `/ready` |
|---|---|---|---|
| `api-gateway` | `GET /live`, `GET /health` | `GET /ready` | PostgreSQL (`SELECT 1`), Kafka TCP (`KAFKA_BROKERS`); Redis is degraded/optional with Postgres fallback |
| `load-tester` | `GET /health` (:9090) | `GET /ready` (:9090) | PostgreSQL (`SELECT 1`), Kafka TCP |
| `metrics-processor` | `GET /health` (:9091) | `GET /ready` (:9091) | PostgreSQL (`SELECT 1`), Kafka TCP |
| `ai-analyzer` | `GET /health` (:5000) | `GET /ready` (:5000) | PostgreSQL (`SELECT 1`) |

Temporary dependency outages mark `/ready` as `503 Service Unavailable` so traffic or scraping visibility signals degradation without causing orchestrator restart loops on `/health`.
