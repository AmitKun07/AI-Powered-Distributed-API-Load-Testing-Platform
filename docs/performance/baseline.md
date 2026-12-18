# Platform Performance Baseline

## 1. Test Environment

| Component | Configuration / Measured Specification |
|---|---|
| Host CPU | 12 logical processors (`Win32_ComputerSystem.NumberOfLogicalProcessors = 12`) |
| Host Memory | 15.4 GB RAM (`Win32_ComputerSystem.TotalRAM_GB = 15.4`) |
| Container Runtime | Docker Desktop (Docker Compose multi-service stack on `app-network`) |
| Target Workload Container | Controlled local `nginx:1.27-alpine` (`http://bench-target/`, internal `app-network`, removed after test) |
| Worker Replicas (Baseline) | 1 worker container (`WORKER_CONCURRENCY_LIMIT=1000`, `MAX_CONCURRENCY=1000` during benchmark) |
| Container Resource Limits | Gateway `256MiB`, Worker `512MiB`, Metrics Processor `256MiB`, Postgres `512MiB`, Redis `256MiB`, Kafka `1GiB`, Zookeeper `512MiB`, AI Analyzer `256MiB`, Frontend `128MiB`, Prometheus `256MiB`, Grafana `256MiB` |

> **Important Security Note**: During controlled Docker-network benchmarking only, `ALLOW_PRIVATE_TARGETS=true` was passed as a temporary environment override so the worker could hit the isolated `nginx` benchmark container on `app-network`. After benchmarking completed, the stack was recreated with default `ALLOW_PRIVATE_TARGETS=false`, `WORKER_CONCURRENCY_LIMIT=200`, `MAX_CONCURRENCY=500`, and `bench-target` was removed.

## 2. Idle Resource Footprint (`docker stats --no-stream`)

Captured before running the benchmark suite:

| Container | CPU % | Memory Usage | Memory Limit | % of Limit |
|---|---|---|---|---|
| `loadtest_gateway` | 0.00% | 9.773 MiB | 256 MiB | 3.82% |
| `worker-1` | 0.12% | 8.777 MiB | 512 MiB | 1.71% |
| `loadtest_metrics_processor` | 0.51% | 12.97 MiB | 256 MiB | 5.07% |
| `loadtest_ai_analyzer` | 4.02% | 28.04 MiB | 256 MiB | 10.95% |
| `loadtest_postgres` | 1.43% | 45.13 MiB | 512 MiB | 8.82% |
| `loadtest_redis` | 0.76% | 9.223 MiB | 256 MiB | 3.60% |
| `loadtest_kafka` | 1.76% | 446.4 MiB | 1 GiB | 43.60% |
| `loadtest_zookeeper` | 0.38% | 186.3 MiB | 512 MiB | 36.38% |
| `loadtest_prometheus` | 0.36% | 43.29 MiB | 256 MiB | 16.91% |
| `loadtest_grafana` | 0.19% | 97.96 MiB | 256 MiB | 38.26% |
| `loadtest_frontend` | 0.00% | 10.2 MiB | 128 MiB | 7.97% |

## 3. Baseline Reference Workload

Reference job submitted via `POST /api/v1/tests`:
- **Configuration**: `GET http://bench-target/`, `total_requests = 2000`, `concurrency = 50`, `timeout_seconds = 10`
- **Recorded Test ID**: `f7244b55-d970-4f05-9f17-828ebfc27818`

| Metric | Measured Baseline Value |
|---|---|
| Status | `completed` |
| Successful / Failed Requests | `2000` / `0` (0% error rate) |
| Worker RPS | `11,534.70` req/s |
| Average Latency | `3.73` ms |
| P50 Latency | `2.21` ms |
| P95 Latency | `12.50` ms |
| P99 Latency | `18.19` ms |
| Worker HTTP Execution Duration | `173.39` ms |
| End-to-End Lifecycle Latency (Submit -> Completed Poll) | `1,237` ms |

## 4. Initial Bottleneck Discovered Against Baseline

Concurrent `POST /api/v1/tests` submissions (`10` concurrent workers, `30` total requests) prior to Kafka tuning exhibited:
- **Gateway Submission RPS**: `9.59` req/s
- **Average Submission Latency**: `1,041.43` ms (`p50 = 1,045.79` ms, `p95 = 1,065.89` ms, `p99 = 1,069.52` ms)

**Root Cause**: `kafka.Writer` in `services/api-gateway/main.go` and `services/load-tester/worker.go` used the default `segmentio/kafka-go` `BatchTimeout` of `1s`, stalling single-message synchronous publishes waiting for batch window expiration. Adding `BatchTimeout: 10 * time.Millisecond` reduced average submission latency by **87.8%** (from `1,041.43` ms to `126.66` ms).
