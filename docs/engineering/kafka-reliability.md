# Kafka Reliability & Dead-Letter Queue Architecture

## 1. Topics & Consumer Groups

| Topic | Producer | Consumer Group | Purpose |
|---|---|---|---|
| `loadtest-jobs` | `api-gateway` (handlers + outbox relay) | `workers` (`load-tester`) | Dispatch queued load test jobs keyed by `test_id` |
| `loadtest-jobs-dlq` | `load-tester` (`HandleAndCommit`) | — (DLQ archive) | Unrecoverable or invalid job payloads with error metadata |
| `metrics` | `load-tester` (`worker.go`) | `metrics-processor` | Completed/cancelled load test results keyed by `test_id` |
| `metrics-dlq` | `metrics-processor` (`HandleAndCommit`) | — (DLQ archive) | Unrecoverable or invalid metrics payloads with error metadata |

By default in `docker-compose.yml`, `KAFKA_NUM_PARTITIONS` is set to `4`, allowing up to 4 `load-tester` worker replicas or `metrics-processor` consumers to process distinct partitions concurrently.

---

## 2. Explicit Fetch / Commit Semantics (`services/shared/kafkautil/reliable.go`)

Both `load-tester` and `metrics-processor` configure `kafka.NewReader` with `CommitInterval: 0` (manual commit mode) and execute `FetchMessage` -> process -> `CommitMessages` via `HandleAndCommit`:

```text
FetchMessage (no auto-commit)
    │
    ▼
Validate & Process Handler(ctx, msg)
    ├── nil error ─────────────────────────────────► CommitMessages ──► Done
    ├── ErrPermanent (e.g. invalid JSON / missing ID)
    │       └─► PublishToDLQ (with retry, RequireAll)
    │               ├── DLQ ack OK ────────────────► CommitMessages
    │               └── DLQ failed ────────────────► Return error (DO NOT COMMIT)
    └── Retryable error
            └─► Retry with exponential backoff + jitter (MaxAttempts = 3)
                    ├── Handler succeeded ─────────► CommitMessages
                    └── Retries exhausted ─────────► PublishToDLQ
                                                        ├── DLQ ack OK ─► CommitMessages
                                                        └── DLQ failed ─► Return error (DO NOT COMMIT)
```

### Key Guarantees
1. **No Silent Message Loss**: A Kafka offset is NEVER committed if handler processing failed and DLQ publication also failed. Upon consumer restart, Kafka redelivers the uncommitted message.
2. **Bounded Retries with Jitter**: `DefaultRetryPolicy()` uses `MaxAttempts: 3`, `InitialBackoff: 250ms`, `MaxBackoff: 2s`, and +/-20% jitter, aborting immediately on `context.Canceled`.
3. **Permanent Error Detection**: Errors wrapped in `kafkautil.ErrPermanent` skip unnecessary retry loops and route directly to the DLQ (and are still only committed once the DLQ broker write is acknowledged).
4. **Durable Producer Writes**: `kafka.Writer` across gateway, load-tester, and DLQ writers uses `RequiredAcks: kafka.RequireAll`, wrapped in `PublishWithRetry`, with `BatchTimeout: 10ms` to avoid 1-second stalls on single-message writes while waiting for broker acknowledgment.

---

## 3. DLQ Record Format (`kafkautil.DLQEnvelope`)

DLQ messages preserve the original topic, partition, offset, key, timestamp, failure count, error string, service name, and base64/JSON-encoded original payload inside `kafkautil.DLQEnvelope`:

- `original_topic`, `original_partition`, `original_offset`, `original_key`
- `failed_service`, `error`, `attempts`, `failed_at`, `payload`

This allows operators to inspect why a poison message failed and replay corrected payloads safely.

---

## 4. Transactional Outbox & Concurrent Gateway Relay (`services/api-gateway`)

To guarantee PostgreSQL (`load_tests`) and Kafka (`loadtest-jobs`) stay consistent even when Kafka is temporarily unreachable:

1. `CreateTestWithOutbox` (`store.go`) inserts both `load_tests` (`status = 'queued'`) and `kafka_outbox` (`status = 'processing'`, owned by the creating gateway instance ID with a 15-second lease) inside a single PostgreSQL transaction.
2. The gateway immediately attempts synchronous `PublishWithRetry` to `loadtest-jobs`:
   - If Kafka succeeds -> `MarkOutboxPublished` updates `kafka_outbox.status = 'published'`.
   - If Kafka fails -> `ReleaseOutboxOnError` resets `status = 'pending'`, sets exponential backoff `next_attempt_at`, and clears the lease (`claimed_by = NULL`) while still keeping the job safely persisted in PostgreSQL.
3. `OutboxRelay` (`outbox.go`) runs on every gateway replica every 3 seconds, claiming batches using:
   - `WHERE (status = 'pending' AND next_attempt_at <= NOW()) OR (status = 'processing' AND lease_expires_at < NOW())`
   - Locked with `FOR UPDATE OF o SKIP LOCKED` (`claimBatch`).
4. This prevents two gateway replicas from claiming the same pending event simultaneously AND automatically recovers leased events if a gateway crashes mid-publish. Once `attempts >= outboxMaxRetries` (`10`), the outbox item is marked `failed` and the linked `load_tests` row is transitioned to `failed` (if still `queued`).
