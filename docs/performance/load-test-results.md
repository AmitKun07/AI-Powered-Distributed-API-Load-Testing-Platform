# Platform Performance & Capacity Measurements

All measurements below were collected against the live Docker Compose stack targeting an isolated `nginx:1.27-alpine` container (`http://bench-target/`) on `app-network`.

---

## 1. API Gateway Performance (`services/api-gateway`)

### A. Job Submission (`POST /api/v1/tests`, 30 requests @ concurrency 10)

| Build Configuration | RPS | Avg (ms) | P50 (ms) | P95 (ms) | P99 (ms) | Errors |
|---|---|---|---|---|---|---|
| Before `BatchTimeout` tuning (`kafka-go` 1s default) | `9.59` | `1,041.43` | `1,045.79` | `1,065.89` | `1,069.52` | `0` |
| After `BatchTimeout: 10ms` (`gateway` + `worker`) | `63.65` | `126.66` | `60.78` | `297.78` | — | `0` |

### B. Read & Status Endpoints

| Endpoint | Backing Store | Requests | Concurrency | RPS | Avg (ms) | P50 (ms) | P95 (ms) | P99 (ms) | Errors |
|---|---|---|---|---|---|---|---|---|---|
| `GET /api/v1/tests/:id/status` | Redis Cache Hit | `1,000` | `50` | `1,036.78` | `46.69` | `38.24` | `124.60` | `182.63` | `0` |
| `GET /api/v1/summary` | PostgreSQL | `200` | `20` | `634.33` | `30.19` | `20.52` | `89.25` | `121.01` | `0` |

---

## 2. Single-Worker Concurrency Progression (`services/load-tester`)

Target: `http://bench-target/` (single `worker-1` container, `512 MiB` memory limit).

| Concurrency | Total Requests | Worker RPS | Avg (ms) | P50 (ms) | P95 (ms) | P99 (ms) | Worker Exec Duration (ms) | End-to-End Poll (ms) | Errors |
|---|---|---|---|---|---|---|---|---|---|
| `10` | `1,000` | `10,483.43` | `0.87` | `0.71` | `1.97` | `4.20` | `95.39` | `1,244.4` | `0` |
| `50` | `2,500` | `12,981.42` | `3.12` | `1.53` | `11.73` | `16.35` | `192.58` | `1,220.5` | `0` |
| `100` | `5,000` | `13,752.57` | `6.24` | `3.55` | `19.78` | `34.04` | `363.57` | `1,624.8` | `0` |
| `250` | `5,000` | `14,739.62` | `12.36` | `9.46` | `34.61` | `57.45` | `339.22` | `1,629.6` | `0` |
| `500` | `10,000` | `9,485.58` | `42.77` | `28.93` | `125.83` | `194.25` | `1,054.23` | `2,479.5` | `0` |
| `1,000` | `10,000` | `20,731.88` | `30.60` | `27.39` | `69.88` | `95.60` | `482.35` | `1,652.6` | `0` |

**Observations**:
- Every concurrency level from `10` through `1,000` completed with `0` failed HTTP requests.
- Under Docker Desktop on Windows host virtualization, `nginx` / Go scheduler variance caused the `500c` run to experience higher tail latency (`1,054.23` ms total) while `1,000c` achieved peak single-worker throughput of `20,731.88` RPS (`482.35` ms total).
- End-to-end polling latency remained around `1.2s–2.5s` due to gateway Kafka publishing + Kafka consumer delivery + Metrics Processor persistence + 500ms client poll intervals.

---

## 3. Multi-Worker Scaling (`--scale worker=2`)

### Before Partition Increase (`loadtest-jobs` = 1 partition)
When `loadtest-jobs` had only 1 partition, two workers connected to the consumer group, but only 1 worker could hold the sole partition:
- `2W-Job-A` (`5000 x 250c`): `9,908.66` RPS (`504.61` ms worker exec, `1,601` ms e2e)
- `2W-Job-B` (`5000 x 250c`): `17,924.63` RPS (`278.95` ms worker exec, `2,830` ms e2e) — executed sequentially after Job A.

### After Partition Increase (`KAFKA_NUM_PARTITIONS=4`)
Rebuilt with `KAFKA_NUM_PARTITIONS: 4` in `docker-compose.yml`:
- `workers` consumer group assigned `partitions 2, 3` to `worker-1` (`worker@94d46375a0ce`) and `partitions 0, 1` to `worker-2` (`worker@3ab8b888b974`).
- Submitted **8 concurrent jobs** (`5000 x 250c` each = **40,000 total HTTP requests**).
- Both workers executed 4 jobs each simultaneously from `07:40:07.732Z` to `07:40:09.923Z` (**2.19 seconds total wall time**, ~**18,256 aggregate RPS** across both containers, `0` failed requests):
  - `worker-1` pair RPS range: `8,171.10` – `12,221.11` RPS (`17.07–25.70` ms avg latency).
  - `worker-2` pair RPS range: `10,829.99` – `12,267.76` RPS (`17.38–19.20` ms avg latency).

---

## 4. Infrastructure Component Measurements

### Kafka Consumer Lag (`kafka-consumer-groups`)
- `workers` group (`loadtest-jobs`): `lag = 0` (`43/43` offsets committed across checked partitions).
- `metrics-processor` group (`metrics`): `lag = 0` (`43/43` offsets committed).

### PostgreSQL Performance & Connections
- Active connections under load: `1 active`, `14 idle`.
- `EXPLAIN ANALYZE` on recent tests listing query (`load_tests` joined with `test_results`):
  - Plan: `Index Scan using idx_load_tests_created_at` + `idx_test_results_test_id`
  - Execution Time: `0.523 ms`.

### Redis Cache Performance & Outage Resilience
- Recorded Redis stats after benchmark suite:
  - `keyspace_hits`: `1,168`
  - `keyspace_misses`: `9` (**99.2% hit rate**)
  - `evicted_keys`: `0`
  - `used_memory_human`: `1.18M` (`used_memory_peak_human`: `1.48M`)
- **Redis Outage Verification**: Stopping `loadtest_redis` mid-run caused `GET /api/v1/tests/:id/status` to transparently fall back to PostgreSQL (`cache_source: "postgres"`) while `GET /ready` continued returning HTTP `200`. Restarting Redis restored `cache_source: "redis"` automatically.

### Post-Load Container Resource Snapshot (`docker stats --no-stream`)
- `loadtest_gateway`: `19.56 MiB`
- `worker-1`: `75.02 MiB` (peaked from `8.78 MiB` idle at `1,000c`)
- `loadtest_metrics_processor`: `13.59 MiB`
- `loadtest_postgres`: `65.48 MiB` (`8.38%` CPU)
- `loadtest_redis`: `9.656 MiB` (`7.84%` CPU)
- `loadtest_kafka`: `447 MiB` (`1.75%` CPU)

---

## 5. Bottlenecks & Capacity Summary

1. **Primary Ingestion Bottleneck (Resolved)**: Default `kafka.Writer` `BatchTimeout` (1s) capped synchronous gateway submissions at `9.59` RPS. Tuning `BatchTimeout: 10ms` unlocked `63.65` RPS (~6.6x improvement) with zero code changes to consumer semantics. Remaining latency (`~126` ms avg) is synchronous Postgres outbox transaction + synchronous `PublishWithRetry` (`RequireAll` ack).
2. **Parallel Job Scaling Bottleneck (Resolved)**: Single-partition `loadtest-jobs` serialized multi-worker execution. Setting `KAFKA_NUM_PARTITIONS: 4` enabled horizontal scaling across up to 4 concurrent worker containers.
3. **Host/Target Saturation Point**: Single Go worker sustained up to `1,000` concurrent goroutines and `20,731.88` RPS inside `75 MiB` RAM (under `512 MiB` container limit). Two concurrent workers at `250c` each sustained ~`18.3k` aggregate RPS limited primarily by the single `nginx` container and Windows Docker Desktop networking rather than Go worker memory.
4. **Read Path**: Redis hit rate of `99.2%` kept status lookups at `1,036.78` RPS; PostgreSQL summary queries (`0.523 ms` DB execution) handled `634.33` RPS at `20` concurrency within 15 total connections.
