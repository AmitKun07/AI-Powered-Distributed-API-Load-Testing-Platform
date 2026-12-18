# Testing & Verification Guide

This repository uses a **multi-module Go layout** (`services/shared`, `services/api-gateway`, `services/load-tester`, `services/metrics-processor`), a **Node.js service** (`services/ai-analyzer`), and a **React/TypeScript frontend** (`client`).

> Always run Go commands inside each module directory (not only at repository root), because there is no single root `go.mod`.

---

## 1. Go Unit & Race Tests

### Per-Module Unit Tests (Host or Linux)
```powershell
cd services/shared; go test ./...
cd ../api-gateway; go test ./...
cd ../load-tester; go test ./...
cd ../metrics-processor; go test ./...
```

### Race Detector (`-race`)
On Linux (or via Docker `golang:1.25` when Windows host lacks compatible CGO/MinGW runtime):
```powershell
docker run --rm -v "${PWD}:/app" -w /app/services golang:1.25 sh -c '
  cd shared && go test -race ./... &&
  cd ../api-gateway && go test -race ./... &&
  cd ../load-tester && go test -race ./... &&
  cd ../metrics-processor && go test -race ./...
'
```

---

## 2. Live PostgreSQL & Kafka Integration Tests

With Docker Compose infrastructure running (`postgres`, `redis`, `kafka`, `zookeeper`), integration tests guarded by env vars (`INTEGRATION_DB_URL`, `INTEGRATION_KAFKA_BROKERS`) validate real concurrent outbox relays, atomic job claiming, cancellation races, metrics deduplication, and DLQ/commit reliability:

```powershell
docker run --rm --network ai-powereddistributedapiloadtestingplatform_app-network `
  -v "${PWD}:/app" -w /app/services `
  -e INTEGRATION_DB_URL="postgres://<user>:<password>@postgres:5432/loadtest?sslmode=disable" `
  -e INTEGRATION_KAFKA_BROKERS="kafka:9092" `
  golang:1.25 sh -c '
    cd shared && go test -race -v ./... &&
    cd ../api-gateway && go test -race -v ./... &&
    cd ../load-tester && go test -race -v ./... &&
    cd ../metrics-processor && go test -race -v ./...
  '
```

*Replace `<user>:<password>` with the local Postgres credentials configured in your `.env` without committing them.*

---

## 3. Node.js AI Analyzer Tests

```powershell
cd services/ai-analyzer
npm test
```

Covers test result retrieval, invalid UUID/missing test handling, Gemini error handling, response validation, and caching behavior (`node --test`).

---

## 4. Frontend Tests, Lint & Build

```powershell
cd client
npm test
npm run lint
npm run build
```

---

## 5. Docker Compose Stack Verification

Start full stack:
```powershell
docker compose up -d --build
```

Scale workers horizontally (using 4 partitions configured via `KAFKA_NUM_PARTITIONS=4`):
```powershell
docker compose up -d --scale worker=2
```

Inspect service health & monitoring targets:
```powershell
docker compose ps
curl http://localhost:8080/health
curl http://localhost:8080/ready
curl http://localhost:8080/api/v1/config
curl http://localhost:9090/api/v1/targets
curl http://localhost:3000/api/health
```
