# AI-Powered Distributed API Load Testing Platform

A distributed HTTP load-testing platform built with Go, Kafka, PostgreSQL, Redis, Node.js (Google Gemini AI), React/TypeScript, Prometheus, and Grafana.

## Architecture

```text
React Frontend (Vite / Nginx :5173)
        │
        ▼
Go API Gateway (Gin :8080) ◄──► Redis (:6379) [Status, Metadata & Result Cache]
        │      │
        │      ├──► PostgreSQL (:5432 / host :5433) [Source of Truth + Outbox]
        │      └──► AI Analyzer (Express + Gemini :5000)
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

Monitoring:
Prometheus (:9090) scrapes gateway, worker, metrics-processor, ai-analyzer
Grafana (:3000) visualizes Prometheus metrics + PostgreSQL test history
```

## Technology Stack

- **Frontend**: React 19, TypeScript, Vite, Tailwind CSS, React Router, Lucide icons
- **API Gateway & Workers**: Go 1.25, Gin, `segmentio/kafka-go`, `go-redis/v9`, `lib/pq`, `prometheus/client_golang`
- **AI Analyzer**: Node.js 22, Express, `@google/genai`, `pg`, `prom-client`
- **Infrastructure**: Apache Kafka + Zookeeper, PostgreSQL 16, Redis 7.4, Docker & Docker Compose
- **Monitoring**: Prometheus v2.55.1, Grafana 11.3.0

## Folder Structure

```text
├── client/                     # React + TypeScript + Vite frontend & Nginx Dockerfile
├── migrations/                 # Idempotent SQL schema migrations
├── monitoring/grafana/         # Provisioned Grafana datasources & dashboards
├── services/
│   ├── shared/                 # Shared Go config, DB/migrations, Kafka contracts, metrics, SSRF validation, Redis cache
│   ├── api-gateway/            # Go HTTP API Gateway, outbox relay, request workspace proxy
│   ├── load-tester/            # Go concurrent load test worker pool + Prometheus server
│   ├── metrics-processor/      # Go Kafka consumer + idempotent PostgreSQL persistence
│   └── ai-analyzer/            # Node.js Gemini performance analyzer service
├── docs/API.md                 # Detailed REST & Kafka contract documentation
├── docker-compose.yml          # Full multi-service orchestration
├── prometheus.yml              # Prometheus scrape configuration
└── .env.example                # Root environment template
```

## Environment Configuration

Never commit `.env` files or expose secrets in `VITE_*` variables. Copy the `.env.example` templates as needed:

- Root: `.env.example` -> `.env`
- Frontend: `client/.env.example` -> `client/.env`
- AI Analyzer: `services/ai-analyzer/.env.example` -> `services/ai-analyzer/.env`

Key environment variables:

| Variable | Description | Default |
|---|---|---|
| `DATABASE_URL` | PostgreSQL connection URL | `postgres://admin:admin@localhost:5433/loadtest?sslmode=disable` |
| `REDIS_URL` | Redis connection URL | `redis://localhost:6379/0` |
| `KAFKA_BROKERS` | Comma-separated Kafka brokers | `localhost:29092` (`kafka:9092` in Docker) |
| `SERVER_PORT` | API Gateway HTTP port | `8080` |
| `FRONTEND_ORIGIN` | Allowed CORS origins | `http://localhost:5173` |
| `WORKER_CONCURRENCY_LIMIT` | Hard worker pool cap per job | `200` |
| `MAX_REQUESTS` | Maximum requests allowed per test | `100000` |
| `MAX_CONCURRENCY` | Maximum concurrency allowed per test | `500` |
| `ALLOW_PRIVATE_TARGETS` | Dev-only flag to allow localhost/private IP targets | `false` |
| `ALLOW_3XX_SUCCESS` | Whether HTTP 3xx responses count as successful | `false` |
| `GEMINI_API_KEY` | Google Gemini API key (backend only) | — |
| `GEMINI_MODEL` | Primary Gemini model name | `gemini-3.5-flash-lite` |
| `GEMINI_FALLBACK_MODEL` | Fallback Gemini model if primary unavailable | `gemini-3.5-flash` |

> **Docker Database URL Behavior**: When `RUNNING_IN_DOCKER=true` and `DATABASE_URL` uses `localhost` or `127.0.0.1`, Go and Node services normalize only the host to `DOCKER_DB_HOST` (default `postgres`). External database URLs are preserved untouched.

## Quick Start (Docker Compose)

1. Ensure `services/ai-analyzer/.env` contains your `GEMINI_API_KEY` (or export it in `.env`).
2. Start all services:
   ```bash
   docker compose up -d --build
   ```
3. Inspect service health:
   ```bash
   docker compose ps
   curl http://localhost:8080/health  
   curl http://localhost:8080/ready
   ```
4. Access the UIs:
   - **Frontend Dashboard**: http://localhost:5173
   - **API Gateway**: http://localhost:8080
   - **AI Analyzer**: http://localhost:5000/health
   - **Prometheus**: http://localhost:9090
   - **Grafana**: http://localhost:3000 (default `admin` / `admin`)

Useful lifecycle commands:
```bash
docker compose logs -f gateway worker metrics-processor ai-analyzer
docker compose up -d --build gateway worker
docker compose down
```

## Local Development Setup

Start backing infrastructure via Docker:
```bash
docker compose up -d postgres redis zookeeper kafka
```

Run services locally (each Go service loads env vars and runs idempotent migrations on startup):
```bash
# Terminal 1 - API Gateway
cd services/api-gateway && go run .

# Terminal 2 - Load Tester Worker
cd services/load-tester && go run .

# Terminal 3 - Metrics Processor
cd services/metrics-processor && go run .

# Terminal 4 - AI Analyzer
cd services/ai-analyzer && npm install && npm start

# Terminal 5 - Frontend
cd client && npm install && npm run dev
```

## Database Migrations & Schema

Idempotent SQL migrations live in `migrations/001_initial_schema.sql` (and are embedded in `services/shared/db/migrations/001_initial_schema.sql` with PostgreSQL advisory locking `pg_advisory_lock`).

Tables:
- `load_tests`: UUID primary key, target config (`url`, `method`, `headers`, `body`, `timeout_ms`, `total_requests`, `concurrency`), lifecycle `status` (`queued`, `running`, `completed`, `failed`, `cancelled`), counts, `error_message`, timestamps.
- `test_results`: Unique `test_id` FK (`ON DELETE CASCADE`) for idempotency, request counts, latency percentiles in **ms**, `rps`, `error_rate`, `duration_ms`, `status_code_distribution` (JSONB), `error_distribution` (JSONB).
- `test_analyses`: Persisted Gemini AI analyses keyed uniquely by `test_id` to prevent redundant Gemini API calls.
- `kafka_outbox`: Transactional outbox table guaranteeing tests are retried or marked `failed` if Kafka publishing fails.

## Metric Units & Percentile Calculation

- **Latency units**: All stored and returned latencies (`average_latency_ms`, `min_latency_ms`, `max_latency_ms`, `p50_latency_ms`, `p90_latency_ms`, `p95_latency_ms`, `p99_latency_ms`) are in **milliseconds (ms)**.
- **Success policy**: HTTP `2xx` responses are successful; `3xx` are recorded as redirects (counted successful only when `ALLOW_3XX_SUCCESS=true`); `4xx`/`5xx` and transport errors/timeouts are failures.
- **Latency filtering**: Latency percentiles and averages are calculated exclusively from **successful** completed requests so failed requests never skew metrics with `0 ms`.
- **Percentile method**: Type 7 linear interpolation on sorted millisecond durations (`pos = p * (n - 1)`, interpolating between `floor(pos)` and `ceil(pos)`).
- **RPS**: `total_executed_requests / total_execution_duration_seconds`.
- **Error rate**: `(failed_requests / total_requests) * 100` (percentage `0..100`).

## Kafka Topics & Redis Usage

- **Kafka Topics**:
  - `loadtest-jobs` (and `loadtest-jobs-dlq`): Versioned `v1` `LoadTestJob` messages keyed by `test_id`.
  - `metrics` (and `metrics-dlq`): Versioned `v1` `MetricsPayload` messages keyed by `test_id`.
  - Consumers commit offsets manually only after processing succeeds.
- **Redis Keys**:
  - `test:{test_id}:status` (TTL 15m): Fast status & live progress lookups with automatic PostgreSQL fallback if Redis is down.
  - `test:{test_id}:metadata` (TTL 30m): Cached test configuration metadata.
  - `test:{test_id}:results` (TTL 30m): Cached completed results, invalidated and refreshed by `metrics-processor`.

## Testing Commands

```bash
# Go shared, gateway, worker, and processor tests
cd services/shared && go test -v ./...
cd services/api-gateway && go test -v ./...
cd services/load-tester && go test -v ./...
cd services/metrics-processor && go test -v ./...

# AI Analyzer Node.js tests
cd services/ai-analyzer && npm test

# Frontend tests, TypeScript check, production build, and ESLint
cd client && npm test && npm run build && npm run lint
```

## API Reference

See [docs/API.md](docs/API.md) for full request/response contracts, status codes, and Kafka payload schemas.

## Troubleshooting

- **Target URL rejected with SSRF error**: Private IPs, loopback (`localhost`, `127.0.0.1`), and cloud metadata IPs (`169.254.169.254`) are blocked by default. For local dev testing against a local server, set `ALLOW_PRIVATE_TARGETS=true` on both `gateway` and `worker`.
- **PostgreSQL port 5432 already in use**: Set `POSTGRES_HOST_PORT=5433` in `.env` (default in `docker-compose.yml` is `5433:5432`).
- **Gemini returns 503**: Ensure `GEMINI_API_KEY` is configured in `services/ai-analyzer/.env` or root `.env`.
