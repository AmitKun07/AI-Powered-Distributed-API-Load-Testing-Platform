# LoadTest AI — Production Readiness Audit

**Audit date:** 2026-12-20  
**Target deployment topology:**
1. **Vercel** — React + TypeScript + Vite frontend
2. **Oracle Cloud Ampere ARM64 Ubuntu VM (2 OCPUs, 12 GB RAM)** — Backend services & infrastructure via Docker Compose
3. **GitHub Container Registry (GHCR)** — Immutable SHA-tagged `linux/arm64` images
4. **Caddy** — Automatic HTTPS and reverse proxy
5. **Google Gemini API** — AI performance analysis

**Audit mode:** Read-only repository inspection + live local test/build/compose verification. No commits, pushes, deployments, image publishes, or destructive operations were performed. No secret values were printed or copied.

---

## 1. Executive Summary

LoadTest AI already has a strong engineering foundation: SSRF-safe DNS-pinning HTTP client with redirect validation, HttpOnly SHA-256-hashed anonymous sessions with PostgreSQL ownership checks enforced before Redis/AI Analyzer access, transactional outbox relay, idempotent Kafka/PostgreSQL architecture, production Compose port isolation (`caddy` only on 80/443; `grafana` bound to `127.0.0.1:3000`), and passing unit/lint/build suites across Go, Node.js, and React.

**However, it is NOT ready to deploy publicly with Vercel + Oracle Cloud yet** due to **1 P0 architectural blocker** (cross-origin cookie + CSRF `Sec-Fetch-Site` rejection between `*.vercel.app` and Oracle backend) and **6 P1 release blockers** (missing IP-based rate limits / global caps enabling unlimited session minting and Gemini spend, missing `client/vercel.json` SPA rewrite, no emergency kill switch, AI Analyzer error/rate-limiter hygiene, non-root containers, and root `.env` variable naming mismatch).

---

## 2. Current Architecture

```
React + TypeScript + Vite Frontend (planned: Vercel)
        │  HTTPS (fetch with credentials: "include")
        ▼
Caddy Reverse Proxy (Oracle Cloud ARM64, :80 / :443)
        │
        ▼
Go Gin API Gateway (:8080, internal only)
   ├── Anonymous session auth (HttpOnly cookie -> SHA-256 hash in PostgreSQL)
   ├── CSRF Origin/Referer + Sec-Fetch-Site check
   ├── Per-session Redis Lua rate limiter (optional fail-closed)
   ├── SSRF-safe HTTP client (DNS pinning + CheckRedirect)
   ├── Transactional outbox -> Kafka: loadtest-jobs
   └── Internal proxy -> Node.js AI Analyzer (:5000, X-Internal-Service-Key)
        │
        ▼
Kafka (loadtest-jobs) ──► Go Load Tester Worker (:9090 metrics, internal)
                                 │
                                 ▼
                         Kafka (metrics) ──► Go Metrics Processor (:9091 metrics, internal)
                                                    │
                                                    ▼
                                         PostgreSQL 16 (source of truth)
                                         Redis 7.4 (cache / status / rate limits)
                                         Prometheus + Grafana (127.0.0.1:3000 SSH tunnel)
```

---

## 3. Production Readiness Score

**Score: 68 / 100 — Not Ready for Public Vercel + Oracle Launch (Fix P0/P1 first)**

| Domain | Score | Rationale |
|---|---|---|
| Core Backend & Concurrency | 82/100 | Solid SSRF client, ownership checks, outbox, passing Go unit tests; `go test -race` blocked locally by MinGW. |
| Security & Abuse Protection | 58/100 | Strong session hashing & ownership checks, but **no IP/global limits** on session minting, test submission, or Gemini spend. |
| Vercel Frontend Readiness | 45/100 | Clean Vite build & OG PNG, but **no `client/vercel.json` SPA rewrite** and **incompatible cross-site cookie/CSRF rules** if deployed on `*.vercel.app` vs Oracle domain. |
| Docker / Compose / ARM64 | 75/100 | Valid dev/prod Compose, isolated ports, 5.75 GB memory cap on 12 GB VM; containers run as root and lack `services/.dockerignore` + expanded `.dockerignore`. |
| Observability & Ops | 72/100 | Prometheus targets all match internal DNS; missing alert rules and emergency kill-switch flag. |
| Env & Secrets Hygiene | 80/100 | `.gitignore` correctly ignores `.env` & `.env.*` while tracking `*.example`; no real `.env` tracked in Git; minor `.env` var mismatch (`DB_*` vs `POSTGRES_*`). |

---

## 4. Critical Findings (P0)

### P0-1: Vercel ↔ Oracle Cross-Site Cookie & CSRF Hard Block
- **Files:** `services/api-gateway/middleware.go` (`RequireCSRFOrigin`, lines 61–67), `compose.production.yml` (`COOKIE_SAME_SITE: ${COOKIE_SAME_SITE:-lax}`), `.env.production.example`
- **Exact issue:** `RequireCSRFOrigin()` unconditionally rejects every state-changing request carrying `Sec-Fetch-Site: cross-site` with HTTP `403 CSRF_ORIGIN_MISMATCH`. Additionally, `COOKIE_SAME_SITE=lax` prevents browsers from sending the anonymous session cookie on cross-site `fetch()` requests from `https://<project>.vercel.app` to `https://api.<domain>`.
- **Why it matters:** Every `POST /api/v1/session/anonymous`, `POST /api/v1/tests`, `POST /api/v1/bulk-tests`, `DELETE /api/v1/tests/:id`, and `POST /api/v1/analyze/:test_id` will **fail completely** in production when Vercel and Oracle use different eTLD+1 domains.
- **Evidence:** `services/api-gateway/middleware.go:61-67` (`if fetchSite == "cross-site" { c.Abort() }`).
- **Recommended fix (best to fallback):**
  1. **Recommended — Same-origin Vercel rewrite proxy:** Add `client/vercel.json` rewriting `/api/:path*` to `https://api.<yourdomain>/api/:path*` (keeping `VITE_API_BASE_URL` empty). Browsers see a **same-origin** app — `SameSite=Lax` and `Sec-Fetch-Site: same-origin` work natively even on `*.vercel.app` with zero third-party cookie blocking.
  2. **Alternative — Same-site custom subdomains:** Host frontend at `https://app.<yourdomain>` (Vercel) and backend at `https://api.<yourdomain>` (Oracle). Browsers send `Sec-Fetch-Site: same-site` and allow `SameSite=Lax`.
  3. **Fallback (avoid if possible):** `COOKIE_SAME_SITE=none; COOKIE_SECURE=true` plus relaxing `Sec-Fetch-Site` check only when exact `Origin` matches `FRONTEND_ORIGIN` (still blocked by Safari ITP / strict third-party cookie browsers).
- **Fixed:** No (requires architectural choice + `client/vercel.json`).
- **Verification:** NOT RUN (requires chosen domain/rewrite strategy).

---

## 5. High-Priority Findings (P1)

### P1-1: Unlimited Anonymous Session Minting Bypasses All Quotas & Gemini Spend Limits
- **Files:** `services/api-gateway/session.go` (`CreateAnonymousSession`), `services/api-gateway/main.go` (route `/api/v1/session/anonymous`), `services/api-gateway/ratelimit.go`
- **Exact issue:** `POST /api/v1/session/anonymous` has **no IP-based rate limit**, and `RateLimitMiddleware` keys exclusively by `sessionID`. There is also no global active-test cap, Kafka queue-depth cap, or global daily Gemini call cap.
- **Why it matters:** A single script sending `POST /api/v1/session/anonymous` without a cookie can mint unlimited sessions, bypassing `ANONYMOUS_MAX_ACTIVE_TESTS`, `ANONYMOUS_MAX_TESTS_PER_HOUR`, `ANONYMOUS_MAX_BULK_TESTS_PER_HOUR`, `ANONYMOUS_RATE_LIMIT_PER_MIN`, and triggering unbounded load-test traffic and Gemini API billing.
- **Evidence:** `services/api-gateway/main.go:167` has no `RateLimitMiddleware` on `POST /session/anonymous`.
- **Recommended fix:** Add Redis-backed **per-IP** rate limits (using `c.ClientIP()` strictly with Gin `SetTrustedProxies` restricted to `TRUSTED_PROXIES`) on `POST /api/v1/session/anonymous`, `POST /api/v1/tests`, and `POST /api/v1/analyze/:test_id`, plus a global active-test cap and global daily AI analysis cap.
- **Fixed:** No.
- **Verification:** Verified by code inspection.

### P1-2: Missing `client/vercel.json` for SPA Routing
- **File:** `client/` (missing `vercel.json`)
- **Exact issue:** No `vercel.json` rewrite rule exists for React Router paths (`/results`, `/load-test`, `/bulk-tests`, `/tests/:id`, `/request`, `/setting`).
- **Why it matters:** Refreshing or directly opening any route other than `/` on Vercel returns HTTP `404`.
- **Recommended fix:** Create `client/vercel.json` with SPA fallback rewrite `/(.*) -> /index.html` (and `/api/:path*` proxy rewrite if using Strategy 1 from P0-1).
- **Fixed:** No.
- **Verification:** Verified `client/vercel.json` does not exist.

### P1-3: AI Analyzer Leaks Raw Error Text, Has Unbounded Rate-Limit Map, and Unthrottled Legacy Route
- **File:** `services/ai-analyzer/src/app.js` (lines 21–36, 104, 111–119)
- **Exact issue:**
  1. Line 104 returns `"Gemini analysis failed: " + err.message` (can leak upstream API/DB details).
  2. `createRateLimiter` stores hits in an in-memory `Map` that never prunes expired IP keys (slow memory leak).
  3. Legacy `GET /analyze/:test_id` omits `limiter`.
- **Recommended fix:** Return generic client-safe 502 messages (log full error server-side), prune stale map entries or move rate limit to Redis/gateway, and add `limiter` (or remove legacy alias if unused).
- **Fixed:** No.
- **Verification:** Verified by code inspection.

### P1-4: No Emergency Kill Switch for New Test Submissions
- **Files:** `services/shared/config/config.go`, `services/api-gateway/handlers.go` (`CreateTest`, `CreateBulkTest`)
- **Exact issue:** No env flag (e.g., `DISABLE_NEW_TESTS=true` / `DISABLE_AI_ANALYSIS=true`) exists to pause heavy workloads during an incident or abuse spike without shutting down the dashboard/history.
- **Recommended fix:** Add `DISABLE_NEW_TESTS` and `DISABLE_AI_ANALYSIS` flags returning HTTP `503` with a clear maintenance message while keeping read/dashboard/history routes online.
- **Fixed:** No.
- **Verification:** Verified by code inspection.

### P1-5: `services/ai-analyzer/.env.example` Is Missing
- **File:** `services/ai-analyzer/.env.example`
- **Exact issue:** `git status` reports it modified/tracked, yet the file does not exist on disk (`file does not exist`). Note that `services/ai-analyzer/.env` is also absent — Docker Compose correctly injects everything from root `.env` (`GEMINI_API_KEY:?...`).
- **Why it matters:** Either restore it as a minimal pointer doc or intentionally remove it from Git so docs match reality (root `.env` is already the single source of truth).
- **Fixed:** No.
- **Verification:** Confirmed missing on disk during audit.

### P1-6: All Application Containers Run as `root`
- **Files:** `services/api-gateway/Dockerfile`, `services/load-tester/Dockerfile`, `services/metrics-processor/Dockerfile`, `services/ai-analyzer/Dockerfile`
- **Exact issue:** None of the 4 backend Dockerfiles drop privileges to a non-root user (`USER`).
- **Why it matters:** Increases blast radius if a container process is ever compromised.
- **Recommended fix:** Add `adduser -D -u 10001 appuser && USER appuser` in the 3 Go Alpine stages, and `USER node` in `services/ai-analyzer/Dockerfile`.
- **Fixed:** No.
- **Verification:** Verified by reading all 4 Dockerfiles.

---

## 6. Medium-Priority Findings (P2)

1. **`services/.dockerignore` missing & incomplete nested `.dockerignore` files**
   - `client/.dockerignore` and `services/ai-analyzer/.dockerignore` ignore only `.env`, not `.env.*` or `src/.env` (`client/src/.env` exists on disk!).
   - No `services/.dockerignore` exists, so `services/load-tester/load-tester.exe` and `services/metrics-processor/metrics-processor.exe` are sent into Docker build contexts.
2. **Root `.env` uses `DB_USER`/`DB_PASSWORD`/`DB_NAME` while `docker-compose.yml` reads `POSTGRES_USER`/`POSTGRES_PASSWORD`/`POSTGRES_DB`**
   - Local Compose silently falls back to `admin`/`admin`/`loadtest`. `.env.production` already uses `POSTGRES_*` consistently.
3. **SSRF transport allows `http.ProxyFromEnvironment`**
   - `services/shared/validate/ssrf_client.go:53` sets `Proxy: http.ProxyFromEnvironment`. If `HTTP_PROXY`/`HTTPS_PROXY` were ever injected into the container environment, traffic could bypass `DialContext` IP validation. Set `Proxy: nil` when `!opts.AllowPrivateTargets`.
4. **Unused gateway-only env vars duplicated onto `worker` in `docker-compose.yml`**
   - `COOKIE_*`, `ANONYMOUS_*`, `TRUSTED_PROXIES`, and `INTERNAL_SERVICE_SECRET` are passed to `worker` in `docker-compose.yml` though only `gateway` uses them (`compose.production.yml` is already clean).
5. **Redundant `env_file: !reset []` in `compose.production.yml`**
   - Safe, but leftover from when `docker-compose.yml` referenced `services/ai-analyzer/.env`.
6. **AI Analyzer graceful shutdown lacks hard timeout**
   - `services/ai-analyzer/server.js:43-49` waits indefinitely on `server.close(...)` if keep-alive sockets linger. Add a 10s `setTimeout(() => process.exit(1), 10000).unref()`.
7. **`gofmt` formatting drift**
   - `gofmt -l services/` flagged 4 files: `services/api-gateway/handlers.go`, `services/metrics-processor/main.go`, `services/shared/config/config.go`, `services/shared/metrics/calculator.go`.
8. **Missing Prometheus alert rules**
   - `prometheus.yml` scrapes all 4 internal services (`gateway:8080`, `worker:9090`, `metrics-processor:9091`, `ai-analyzer:5000`), but has no alerting rules for service down, Kafka backlog, high memory, or Gemini error spikes.
9. **`docs/PRODUCTION_DEPLOYMENT.md` assumes same-origin Caddy frontend**
   - Needs a Vercel + Oracle Cloud section documenting `client/vercel.json` rewrites or subdomain setup, `PUBLIC_SITE_URL`, and `FRONTEND_ORIGIN`.

---

## 7. Low-Priority Findings (P3)

1. Remove stray compiled Windows binaries `services/load-tester/load-tester.exe` and `services/metrics-processor/metrics-processor.exe` if unused locally.
2. Add `charset=utf-8` on Nginx HTML responses (`client/nginx.conf`) so older HTTP clients decode em-dashes cleanly.
3. Add a `CGO_ENABLED=0` build note for local Windows vs Linux CI `go test -race ./...`.
4. Add `logging:` rotation (`max-size: "10m"`, `max-file: "3"`) in `compose.production.yml` to prevent VM disk growth.
5. Verify Gemini model IDs (`gemini-3.5-flash-lite`, `gemini-3.5-flash`) against your active Google AI API key quota right before going live (cannot be verified without making a live external API call).

---

## 8. Security Audit Summary

| Control | Status | Evidence |
|---|---|---|
| Anonymous session crypto RNG + SHA-256 hash | PASS | `services/api-gateway/session.go:42-55` (`crypto/rand`, `sha256`, `subtle.ConstantTimeCompare`) |
| HttpOnly / Secure cookie flags | PASS (prod enforced) | `config.go:336`, `session.go:96-112` |
| Ownership check before Redis & AI Analyzer | PASS | `handlers.go:404, 481, 750` (`TestBelongsToSession` in PostgreSQL first) |
| Internal service secret (`X-Internal-Service-Key`) | PASS | `handlers.go:769`, `app.js:4-17` (`crypto.timingSafeEqual`), prod enforced |
| SSRF DNS rebinding + redirect protection | PASS (note `Proxy: nil`) | `services/shared/validate/ssrf_client.go` (single DNS lookup, direct IP dial, `CheckRedirect`, strips auth/cookie headers cross-origin) |
| CSRF protection | PASS same-origin / **BLOCKER cross-site** | `middleware.go:61-67` (see P0-1) |
| IP-based rate limits / global caps | **MISSING (P1-1)** | Only per-session Redis limiting exists today |
| Tracked secrets in Git | PASS | `git ls-files` shows only `.env.example`, `client/.env.example`, `services/ai-analyzer/.env.example` |
| `.gitignore` coverage | PASS | `.env`, `.env.*`, `!.env.example`, `!.env.production.example` verified via `git check-ignore -v` |

---

## 9. Environment Variable Audit (Names Only — Zero Values Printed)

- **Root `.env`:** Contains `DB_USER`, `DB_PASSWORD`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DATABASE_URL`, `DOCKER_DB_HOST`, `REDIS_URL`, `KAFKA_BROKERS`, `KAFKA_JOBS_TOPIC`, `KAFKA_METRICS_TOPIC`, `SERVER_PORT`, `FRONTEND_ORIGIN`, `WORKER_CONCURRENCY_LIMIT`, `MAX_REQUESTS`, `MAX_CONCURRENCY`, `DEFAULT_TIMEOUT_MS`, `MAX_TIMEOUT_MS`, `MAX_BODY_BYTES`, `ALLOW_PRIVATE_TARGETS`, `ALLOW_3XX_SUCCESS`, `ANONYMOUS_SESSION_TTL_DAYS`, `COOKIE_NAME`, `COOKIE_SECURE`, `COOKIE_SAME_SITE`, `ANONYMOUS_MAX_*`, `ANONYMOUS_RATE_LIMIT_PER_MIN`, `GATEWAY_REPLICAS`, `RATE_LIMIT_FAIL_CLOSED`, `TRUSTED_PROXIES`, `INTERNAL_SERVICE_SECRET`, `AI_ANALYZER_URL`, `GEMINI_API_KEY`, `GEMINI_MODEL`, `GEMINI_FALLBACK_MODEL`, `GF_SECURITY_ADMIN_USER`, `GF_SECURITY_ADMIN_PASSWORD`.
  - **Note:** Missing `POSTGRES_USER`/`POSTGRES_PASSWORD`/`POSTGRES_DB` (Compose falls back to `admin`/`admin`/`loadtest`).
- **Root `.env.production`:** Contains all required production vars including `IMAGE_TAG`, `GHCR_PREFIX`, `DOMAIN`, `ACME_EMAIL`, `APP_ENV`, `POSTGRES_*`, `DATABASE_URL`, `REDIS_URL`, `KAFKA_BROKERS`, `GEMINI_*`, `INTERNAL_SERVICE_SECRET`, `COOKIE_*`, `TRUSTED_PROXIES`, `RATE_LIMIT_FAIL_CLOSED`, `ANONYMOUS_*`, `GF_SECURITY_ADMIN_*`. **Ignored by Git (`.gitignore:3`).**
- **`services/ai-analyzer/.env`:** Not present (good — Compose passes vars from root `.env`).
- **`client/.env`:** Contains only `VITE_API_BASE_URL`, `VITE_PUBLIC_SITE_URL` (no secrets).
- **`client/src/.env`:** Exists, contains only `VITE_API_BASE_URL` (ignored by `client/src/.gitignore:25`, NOT ignored by `client/.dockerignore`!).

---

## 10. Vercel Readiness

- **Build command:** `npm run build` (`tsc -b && vite build`) — **PASS**
- **Output directory:** `dist`
- **Root directory on Vercel:** `client`
- **Env vars needed on Vercel:** `VITE_PUBLIC_SITE_URL` (real frontend HTTPS URL), `VITE_API_BASE_URL` (empty if using Vercel `/api/*` rewrite proxy, or `https://api.<domain>` if using same-site subdomains)
- **Blockers:**
  1. Missing `client/vercel.json` SPA + API rewrite config (**P1-2**).
  2. Cross-site `Sec-Fetch-Site` / `SameSite=Lax` incompatibility if using `*.vercel.app` directly against a separate Oracle domain (**P0-1**).

---

## 11. Oracle Cloud ARM64 & Docker Compose Readiness

Resolved production ports and resource limits (`docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml config --format json`):

| Service | Host Ports | Memory Limit | CPU Limit |
|---|---|---|---|
| `caddy` | `80/tcp`, `443/tcp`, `443/udp` | 128 MB | 0.50 |
| `frontend` | none | 128 MB | 0.25 |
| `gateway` | none | 256 MB | 0.75 |
| `worker` | none | 512 MB | 1.00 |
| `metrics-processor` | none | 256 MB | 0.50 |
| `ai-analyzer` | none | 256 MB | 0.50 |
| `postgres` | none | 1,024 MB | 1.00 |
| `redis` | none | 512 MB | 0.50 |
| `kafka` | none | 1,536 MB | 1.00 |
| `zookeeper` | none | 512 MB | 0.50 |
| `prometheus` | none | 512 MB | 0.50 |
| `grafana` | `127.0.0.1:3000/tcp` | 256 MB | 0.50 |
| **Total** | **Only 80/443 public** | **5,888 MB (~5.75 GB / 12 GB)** | **7.50 soft ceiling** |

Headroom on a 2 OCPU / 12 GB RAM Ampere VM is healthy (~6.25 GB left for Linux OS, Docker, and page cache). Keep `worker` at `replicas: 1` and conservative anonymous limits initially.

---

## 12. Database, Kafka & Worker Readiness

- Migrations live in both `migrations/` (Docker initdb) and `services/shared/db/migrations/` (run automatically at `api-gateway` startup via `db.RunMigrations`).
- Outbox relay runs inside `api-gateway`; Redis cache fallback degrades gracefully on `GET /tests/:id/status` while PostgreSQL remains the source of truth.
- Live Kafka/PostgreSQL/Redis crash-recovery tests were **NOT RUN** in this audit pass (only unit tests + Compose config validation).

---

## 13. Actual Test & Verification Results

| Check | Result | Details |
|---|---|---|
| `go vet ./...` (`shared`, `api-gateway`, `load-tester`, `metrics-processor`) | **PASS** | Exit code 0 across all 4 modules |
| `go test ./...` (`CGO_ENABLED=0`) — `shared` | **PASS** | `config`, `contracts`, `kafkautil`, `metrics`, `validate` passed |
| `go test ./...` (`CGO_ENABLED=0`) — `api-gateway` | **PASS** | `24.533s` |
| `go test ./...` (`CGO_ENABLED=0`) — `load-tester` | **PASS** | `0.687s` |
| `go test ./...` (`CGO_ENABLED=0`) — `metrics-processor` | **PASS** | `2.526s` |
| `go test -race ./...` (Windows host) | **NOT RUN (toolchain blocker)** | `C:\MinGW\bin\gcc.exe` failed with `{Illegal System DLL Relocation}`; run in Linux CI / Docker |
| `gofmt -l services/` | **FAIL (formatting drift)** | 4 files unformatted (`handlers.go`, `metrics-processor/main.go`, `config.go`, `calculator.go`) |
| `services/ai-analyzer`: `npm test` | **PASS** | `6/6` passed |
| `client`: `npm test` | **PASS** | `4/4` passed |
| `client`: `npm run lint` | **PASS** | Exit code 0 |
| `client`: `npm run build` (`tsc -b && vite build`) | **PASS** | `dist/` built cleanly (`8.44s`) |
| `docker compose config --quiet` (dev) | **PASS** | Exit code 0 |
| `docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml config --quiet` | **PASS** | Exit code 0 |
| Live Gemini model validation | **NEEDS CLOUD VERIFICATION** | Requires live external API call with production key |
| Clean-DB migration test & Kafka/Redis outage drill | **NOT RUN** | Should run against disposable Docker stack before launch |
| Oracle ARM64 VM + Caddy TLS + Vercel live deploy | **NEEDS CLOUD VERIFICATION** | Not deployed yet |

---

## 14. Files Modified During This Audit

- Created `docs/PRODUCTION_READINESS_AUDIT.md` (this report). No application, infrastructure, or secret files were modified during the read-only audit phase.

---

## 15. Proposed Remediation Order

1. **P0-1 + P1-2 (Vercel routing & cookie/CSRF compatibility):** Add `client/vercel.json` with SPA fallback (and `/api/*` rewrite proxy to Oracle, or configure same-site `app.<domain>` + `api.<domain>`).
2. **P1-1 + P1-4 (Abuse protection & kill switch):** Add per-IP Redis rate limiting on `POST /api/v1/session/anonymous`, `POST /api/v1/tests`, and `POST /api/v1/analyze/:test_id`, plus global active-test cap and `DISABLE_NEW_TESTS` / `DISABLE_AI_ANALYSIS` flags.
3. **P1-3 (AI Analyzer hardening):** Sanitize 502 error messages, prune rate-limit `Map`, rate-limit legacy `/analyze/:test_id`, and add 10s shutdown timeout.
4. **P1-6 + P2-1 (Docker hardening):** Add non-root `USER` to all 4 backend Dockerfiles, add `services/.dockerignore`, and expand `client/.dockerignore` / `services/ai-analyzer/.dockerignore` to exclude `.env.*` and `src/.env`.
5. **P2-2 to P2-7 (Hygiene):** Set `Proxy: nil` when `!opts.AllowPrivateTargets` in `ssrf_client.go`, clean up unused `worker` env vars in `docker-compose.yml`, restore or remove `services/ai-analyzer/.env.example`, align `DB_*` vs `POSTGRES_*` in root `.env`, run `gofmt -w`, and add log rotation in `compose.production.yml`.
6. **Pre-launch verification:** Run `go test -race ./...` in Linux CI/Docker, run clean-DB migration test, verify Gemini model IDs live, publish ARM64 images via GHCR, deploy to Oracle + Vercel, and run live two-session ownership & HTTPS smoke tests.

---

## 16. Rollback & Recovery Recommendations

- Always deploy immutable `IMAGE_TAG=<git-sha>` tags (never `latest`). Roll back by changing `IMAGE_TAG` in `.env.production` to the previous SHA and running:
  ```bash
  docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml pull
  docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml up -d
  ```
- Take a compressed `pg_dump` backup before every upgrade (`docker exec loadtest_postgres pg_dump -U $POSTGRES_USER -Fc $POSTGRES_DB > backup_$(date +%Y%m%d_%H%M%S).dump`).
- Keep `DISABLE_NEW_TESTS=true` available once implemented for instant abuse mitigation without losing dashboard visibility.


---

## 17. Remediation Pass — Applied Fixes & Verification (2026-12-20)

All remediation groups (Option 1 Vercel `/api/*` rewrite proxy + Groups A–H) have been implemented without committing, pushing, deploying, publishing images, or touching secret values.

| Item | Status | Files Modified / Added |
|---|---|---|
| **P0-1 / P1-2: Vercel `/api/*` rewrite proxy & SPA fallback** | Fixed (needs real Oracle domain before deploy) | `client/vercel.json` (new), `docs/PRODUCTION_DEPLOYMENT.md` |
| **A: IP rate limits & global active-test cap** | Fixed | `services/shared/config/config.go`, `services/api-gateway/main.go`, `services/api-gateway/ratelimit.go`, `services/api-gateway/store.go`, `services/api-gateway/handlers.go`, `services/api-gateway/bulk.go` |
| **B: Emergency kill switches (`DISABLE_NEW_TESTS`, `DISABLE_AI_ANALYSIS`)** | Fixed | `services/shared/config/config.go`, `services/api-gateway/handlers.go`, `services/api-gateway/bulk.go`, `docker-compose.yml`, `compose.production.yml`, `.env.example`, `.env.production.example` |
| **C: AI Analyzer error sanitization, limiter cleanup, legacy throttle & shutdown timeout** | Fixed | `services/ai-analyzer/src/app.js`, `services/ai-analyzer/server.js`, `services/ai-analyzer/test/analyzer.test.js` |
| **D: Non-root Docker containers** | Fixed | `services/api-gateway/Dockerfile`, `services/load-tester/Dockerfile`, `services/metrics-processor/Dockerfile`, `services/ai-analyzer/Dockerfile` |
| **E: `.dockerignore` hardening** | Fixed | `services/.dockerignore` (new), `client/.dockerignore`, `services/ai-analyzer/.dockerignore` |
| **F: Docker log rotation (`json-file`, `10m × 3`)** | Fixed | `compose.production.yml` |
| **G: SSRF transport hardening (`Proxy: nil` when private targets blocked)** | Fixed | `services/shared/validate/ssrf_client.go` |
| **H: `gofmt`, worker env cleanup, AI analyzer `.env.example`, Nginx UTF-8** | Fixed | `gofmt -w services/`, `docker-compose.yml`, `compose.production.yml`, `services/ai-analyzer/.env.example`, `client/nginx.conf` |

### Post-Remediation Verification Results

- `client/vercel.json` JSON validation: **PASS** (`vite`, 4 rewrites)
- `client`: `npm test` (4/4), `npm run lint`, `npm run build`: **PASS**
- `services/ai-analyzer`: `npm test` (6/6, including sanitized 502 error assertion): **PASS**
- `docker compose config --quiet` (dev): **PASS** (`exit code 0`)
- `docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml config --quiet` (prod): **PASS** (`exit code 0`)
- `gofmt -w services/`: **PASS**
- Go `go vet ./...` & `go test ./...` (`CGO_ENABLED=0`): **PASS** (`shared`, `api-gateway` 24.637s, `load-tester` 0.614s, `metrics-processor` cached)
- `go test -race ./...`: **NOT RUN** (Windows MinGW `gcc.exe` DLL relocation error; run in Linux CI / Docker)
- Live Vercel ↔ Oracle end-to-end proxy, TLS, cookie, and Gemini model checks: **NEEDS CLOUD VERIFICATION**


---

## 18. Second-Stage Independent Verification Audit (2026-12-20)

| # | Check | Status | Evidence / Output Summary |
|---|---|---|---|
| 1 | **Vercel → Caddy → Gateway proxy chain & spoofing defense** | **PASS (with documented trade-off)** | `TestCSRFAndIPRateLimitWithTrustedProxies` verified: cross-site `Sec-Fetch-Site: cross-site` rejected (`403`); spoofed `X-Forwarded-For` from untrusted remote (`198.51.100.25`) ignored (shared bucket → `429` on 3rd call); trusted proxy subnet (`172.16.0.0/12`) honored for distinct client IPs. **Documented limitation:** Caddy overwrites `X-Forwarded-For` with `{remote_host}`, so Vercel-proxied requests share Vercel's egress IP at Gateway. |
| 2 | **Global quota concurrency (`GLOBAL_MAX_ACTIVE_TESTS`)** | **FAIL → FIXED → PASS** | **Bug found:** initial `SELECT COUNT(*) FROM load_tests WHERE status IN ('queued','running')` lacked a cross-session global lock, allowing race bypass across concurrent sessions/replicas. **Fix:** added `SELECT pg_advisory_xact_lock(7249103841)` in both `services/api-gateway/store.go` and `services/api-gateway/bulk.go`. Verified with 25 concurrent transactions vs cap 10 in disposable `postgres:16-alpine` → `ACTIVE_COUNT=10` (`CONCURRENT_QUOTA_OK`), rollback release → `AFTER_ROLLBACK_ACTIVE=0` (`ROLLBACK_AND_RELEASE_OK`). |
| 3 | **Kill switches (`DISABLE_NEW_TESTS`, `DISABLE_AI_ANALYSIS`)** | **PASS** | `TestKillSwitchesReturn503WithoutBlockingConfigOrLive`: `CreateTest` (`503 TESTS_TEMPORARILY_DISABLED`), `CreateBulkTest` (`503 TESTS_TEMPORARILY_DISABLED`), `ProxyAnalyze` POST (`503 AI_ANALYSIS_TEMPORARILY_DISABLED`); `/live` (`200`) and `/api/v1/config` (`200`, flags reflected) remain accessible. Env changes require container restart (`docker compose up -d gateway`). |
| 4 | **Non-root Docker runtime verification** | **PASS (UID/tmp) / FAIL (local `.env` DB creds)** | All 4 rebuilt containers verified non-root with writable `/tmp`: `loadtest_gateway` (`uid=10001(appuser)`), `worker` (`uid=10001(appuser)`), `loadtest_metrics_processor` (`uid=10001(appuser)`), `loadtest_ai_analyzer` (`uid=1000(node)`, listening on `:5000`, `gemini_configured: true`). **Caught real local `.env` mismatch:** Go services logged `pq: password authentication failed for user "postgres" (28P01)` because root `.env` `DATABASE_URL` uses user `postgres` while `loadtest_postgres` was initialized with `POSTGRES_USER:-admin`. |
| 5 | **Linux Go race tests (`go test -race ./...`)** | **PASS** | Executed in `golang:1.25-alpine` with `CGO_ENABLED=1` and `gcc`/`musl-dev`: `shared` (`config`, `contracts`, `kafkautil`, `metrics`, `validate`), `api-gateway` (`25.242s`), `load-tester` (`1.386s`), `metrics-processor` (`1.083s`) — zero failures, zero data races. |
| 6 | **Vercel configuration (`client/vercel.json`)** | **PASS (placeholder pending)** | 14/14 regex cases verified: SPA routes (`/`, `/results`, `/load-test`, `/bulk-tests/:uuid`, `/tests/123`, `/setting`) rewrite to `/index.html`; `/api/*`, `/health`, `/ready`, `/og-preview.png`, `/og-preview.svg`, `/favicon.svg`, `/assets/*` are excluded from SPA fallback. Placeholder `YOUR_ORACLE_BACKEND_DOMAIN` remains intentionally until real HTTPS origin is provisioned. |
| 7 | **Clean DB migrations & idempotency** | **PASS** | Disposable `postgres:16-alpine` ran `001_initial_schema.sql`, `002_reliability_upgrades.sql`, `003_anonymous_sessions_ownership.sql` twice consecutively with `ON_ERROR_STOP=1` (`exit 0`, all 6 tables created cleanly, zero errors on re-run). |
| 8 | **Live Kafka/Redis restart drills, worker SIGTERM & volume checks** | **NOT RUN** | Requires healthy local DB credentials first (blocked by local `.env` `28P01` mismatch) — do not reset existing volumes. |
| 9 | **Live Vercel ↔ Oracle proxy, TLS, cookies, Gemini models** | **NEEDS CLOUD VERIFICATION** | Requires deployed Oracle ARM64 VM + Caddy HTTPS domain + Vercel project. |

### Files Modified / Added in Second-Stage Verification
- `services/api-gateway/store.go` — Added `pg_advisory_xact_lock(7249103841)` before global active-test count check.
- `services/api-gateway/bulk.go` — Added `pg_advisory_xact_lock(7249103841)` before global active-test count check.
- `services/api-gateway/security_audit_test.go` *(new)* — Unit tests for kill switches, CSRF same-origin/cross-site rules, spoofed vs trusted `X-Forwarded-For`, and IP rate limits.
- `docs/PRODUCTION_READINESS_AUDIT.md` — Appended this second-stage verification table.

### Unresolved Action Items (User)
1. **Local `.env` mismatch (`28P01`):** Align `POSTGRES_USER` / `POSTGRES_PASSWORD` / `DATABASE_URL` in your local root `.env` (without committing or exposing values) so local `loadtest_gateway`, `worker`, and `loadtest_metrics_processor` authenticate against your existing `loadtest_postgres` container.
2. **Production deploy:** Replace `https://YOUR_ORACLE_BACKEND_DOMAIN` in `client/vercel.json`, set `FRONTEND_ORIGIN=https://<your-project>.vercel.app` in `.env.production` on Oracle, and leave `VITE_API_BASE_URL` empty on Vercel.


---

## 19. Final Local Runtime Verification (2026-12-20)

| # | Check | Status | Exact Command / Output Summary |
|---|---|---|---|
| 1 | **Local DB & internal DNS mismatch fix (`docker-compose.yml`)** | **FAIL → FIXED → PASS** | Root `.env` contained host-level `DB_USER=postgres`, `DB_NAME=mydatabase`, `DATABASE_URL=postgresql://postgres:***@localhost:5432/mydatabase`, `REDIS_URL=redis://localhost:6379/0`, and `KAFKA_BROKERS=localhost:29092`, while the existing `loadtest_postgres` volume is initialized with role `admin` and database `loadtest` (7 tables, 89 rows intact). Updated `docker-compose.yml` to use `${DOCKER_DATABASE_URL:-postgres://${POSTGRES_USER:-admin}:${POSTGRES_PASSWORD:-admin}@postgres:5432/${POSTGRES_DB:-loadtest}?sslmode=disable}`, `${DOCKER_REDIS_URL:-redis://redis:6379/0}`, and `${DOCKER_KAFKA_BROKERS:-kafka:9092}` — leaving root `.env`, `.env.production`, and existing volumes completely untouched. |
| 2 | **All 4 backend containers healthy & DB queries authenticated** | **PASS** | `GET http://localhost:8080/ready` → `{"status":"ready","dependencies":{"kafka":{"status":"up"},"postgres":{"status":"up"},"redis":{"status":"up"}}}`; `GET http://localhost:8080/health` → `{"status":"ok","dependencies":{"ai_analyzer":{"status":"up"},"kafka":{"status":"up"},"postgres":{"status":"up"},"redis":{"status":"up"}}}`. |
| 3 | **Redis restart recovery** | **PASS** | `docker restart loadtest_redis` → waited healthy → `REDIS_RECOVERY_READY=ready REDIS=up PG=up KAFKA=up`. |
| 4 | **Kafka restart recovery** | **PASS** | `docker restart loadtest_kafka` → worker logged `kafka fetch error, retrying` and reconnected automatically → `KAFKA_RECOVERY_READY=ready KAFKA=up PG=up REDIS=up`. |
| 5 | **Worker graceful `SIGTERM`** | **PASS** | `docker kill --signal=SIGTERM ai-powereddistributedapiloadtestingplatform-worker-1` → logged `"shutting down load-tester worker"`, `EXIT_CODE=0`, restarted cleanly by `unless-stopped`, returned `WORKER_RESTART_HEALTH=healthy`. |
| 6 | **Non-root UIDs & writable `/tmp`** | **PASS** | `loadtest_gateway` (`uid=10001`, `health=healthy`), `worker` (`uid=10001`, `health=healthy`), `loadtest_metrics_processor` (`uid=10001`, `health=healthy`), `loadtest_ai_analyzer` (`uid=1000`, `health=healthy`). All 4 passed writable `/tmp` probe; zero permission errors in logs. |
| 7 | **Docker Compose dev & prod validation** | **PASS** | `docker compose config --quiet` → `DEV_COMPOSE_EXIT=0`; `docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml config --quiet` → `PROD_COMPOSE_EXIT=0`. |
| 8 | **Regression suites (already executed, no Go/JS/TS code changed since)** | **PASS** | Linux `go test -race ./...` & `go vet ./...` (`golang:1.25-alpine`, zero races), `ai-analyzer` `npm test` (6/6), `client` `npm test` (4/4) / `npm run lint` / `npm run build`, clean-DB migrations + idempotency + 25-tx concurrent `pg_advisory_xact_lock` quota test. |
| 9 | **In-flight pending job persistence across restart** | **NOT RUN** | Requires submitting a synthetic test against a safe non-private target; outbox + PostgreSQL atomic claim/idempotency already covered by unit/DB tests. |
| 10 | **Cloud deployment (Oracle ARM64 + Caddy TLS + GHCR + Vercel + live Gemini)** | **NEEDS CLOUD VERIFICATION** | Requires real Oracle HTTPS domain in `client/vercel.json`, GitHub Actions GHCR push, Oracle VM `.env.production`, and live Vercel smoke tests. |

### Files Modified in This Step
- `docker-compose.yml` — Switched container-internal `DATABASE_URL`, `REDIS_URL`, and `KAFKA_BROKERS` defaults to `DOCKER_DATABASE_URL`, `DOCKER_REDIS_URL`, and `DOCKER_KAFKA_BROKERS` (safe internal service DNS defaults matching `loadtest_postgres`, `redis`, and `kafka`).
- `docs/PRODUCTION_READINESS_AUDIT.md` — Appended Section 19.
