# Production Deployment Guide (Oracle Cloud Ampere ARM64)

This guide covers deploying **LoadTest AI** onto an Ubuntu `linux/arm64` VM (tested sizing: **2 OCPU / 12 GB RAM**, e.g., Oracle Cloud `VM.Standard.A1.Flex`) using **Caddy** for automatic HTTPS and **GHCR** immutable ARM64 images.

---

## 1. Cloud VM & Ubuntu ARM64 Preparation

1. Provision an **Ubuntu 22.04 or 24.04 LTS (`aarch64` / ARM64)** VM with at least **2 OCPU, 12 GB RAM, and 50 GB boot volume**.
2. Create an `oci` / `ubuntu` / `deploy` sudo user with SSH key authentication and disable password SSH login (`/etc/ssh/sshd_config`: `PasswordAuthentication no`).
3. Update system packages:
   ```bash
   sudo apt-get update && sudo apt-get upgrade -y
   sudo apt-get install -y ca-certificates curl gnupg ufw jq
   ```

## 2. Docker Engine & Docker Compose Installation

```bash
sudo install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/ubuntu/gpg | sudo gpg --dearmor -o /etc/apt/keyrings/docker.gpg
sudo chmod a+r /etc/apt/keyrings/docker.gpg
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu $(. /etc/os-release && echo "$VERSION_CODENAME") stable" | sudo tee /etc/apt/sources.list.d/docker.list > /dev/null
sudo apt-get update
sudo apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
sudo usermod -aG docker "$USER"
newgrp docker
```

## 3. Cloud & Host Firewall Configuration (SSH, 80, 443)

1. **Cloud Security List / NSG Ingress Rules**:
   - Allow **TCP `22`** restricted to `<YOUR_ADMIN_IP>/32`.
   - Allow **TCP `80`** and **TCP/UDP `443`** from `0.0.0.0/0` (Caddy HTTP→HTTPS redirect, ACME TLS, and HTTP/3).
   - **Do NOT open** `5432`, `5433`, `6379`, `8080`, `9090`, `9091`, `29092`, `5000`, or `3000` in the cloud firewall.
2. **Host Firewall (`ufw`) + Oracle iptables Note**:
   Ubuntu images on Oracle Cloud include restrictive `iptables` rules alongside UFW. Remember that Docker-published ports bind via `DOCKER-USER` chain and can bypass default UFW chains; because `compose.production.yml` removes host ports from every internal service (`!reset []`) and binds Grafana strictly to `127.0.0.1:3000`, only Caddy (`80`, `443`) is bound to `0.0.0.0`:
   ```bash
   sudo ufw default deny incoming
   sudo ufw default allow outgoing
   sudo ufw allow 22/tcp
   sudo ufw allow 80/tcp
   sudo ufw allow 443/tcp
   sudo ufw allow 443/udp
   sudo ufw enable
   ```

## 4. Domain & DNS Configuration

Point an `A` (and optionally `AAAA`) DNS record for `<YOUR_DOMAIN>` (e.g., `loadtest.example.com`) to `<YOUR_VM_PUBLIC_IP>` and wait for DNS propagation (`dig +short <YOUR_DOMAIN>`) before starting Caddy so Let's Encrypt ACME HTTP-01 / TLS-ALPN-01 succeeds on first boot.

## 5. Production Environment Setup

```bash
git clone https://github.com/AmitKun07/AI-Powered-Distributed-API-Load-Testing-Platform.git /opt/loadtest-ai
cd /opt/loadtest-ai
cp .env.production.example .env.production
chmod 600 .env.production
```

Generate strong secrets and fill `.env.production`:
```bash
openssl rand -hex 32   # Use for INTERNAL_SERVICE_SECRET
openssl rand -base64 24 # Use for POSTGRES_PASSWORD and GF_SECURITY_ADMIN_PASSWORD
```
Verify every placeholder (`replace_with_*`, `DOMAIN`, `ACME_EMAIL`, `FRONTEND_ORIGIN`, `IMAGE_TAG`) is replaced.

## 6. GHCR Image Publishing & Pull Authentication

Workflow `.github/workflows/build-arm64.yml` builds `linux/arm64` images on push to `main`/`master` and tags them with `${{ github.sha }}`:
- `ghcr.io/amitkun07/ai-powered-distributed-api-load-testing-platform-gateway:<SHA>`
- `ghcr.io/amitkun07/ai-powered-distributed-api-load-testing-platform-worker:<SHA>`
- `ghcr.io/amitkun07/ai-powered-distributed-api-load-testing-platform-metrics-processor:<SHA>`
- `ghcr.io/amitkun07/ai-powered-distributed-api-load-testing-platform-ai-analyzer:<SHA>`
- `ghcr.io/amitkun07/ai-powered-distributed-api-load-testing-platform-frontend:<SHA>`

On the VM, authenticate if packages are private:
```bash
echo "<GHCR_READ_PAT>" | docker login ghcr.io -u <GITHUB_USER> --password-stdin
```

## 7. Initial Database Migration & Starting the Application

Embedded SQL migrations (`001`–`003`) are executed automatically and idempotently under a PostgreSQL advisory lock when `gateway`, `worker`, or `metrics-processor` starts (they do **not** rely on `/docker-entrypoint-initdb.d` running on existing volumes).

Validate and start the stack:
```bash
cd /opt/loadtest-ai
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml config --quiet
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml pull
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml up -d
```

## 8. Verifying Container Health, Logs & HTTPS

```bash
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml ps
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml logs -f caddy gateway worker
```

Test HTTPS, HTTP→HTTPS redirect, and health:
```bash
curl -I http://<YOUR_DOMAIN>/health          # Expect 308 Permanent Redirect to https://
curl -sS https://<YOUR_DOMAIN>/health | jq .
curl -sS https://<YOUR_DOMAIN>/ready | jq .
```

## 9. Verifying Anonymous Sessions, Execution, History & Isolation

```bash
# 1. Create Browser A cookie jar
curl -sS -D - -c /tmp/sessA.txt -X POST -H "Origin: https://<YOUR_DOMAIN>" https://<YOUR_DOMAIN>/api/v1/session/anonymous
# Confirm Set-Cookie contains HttpOnly; Secure; SameSite=Lax

# 2. Submit a test under Session A
TEST_ID=$(curl -sS -b /tmp/sessA.txt -H "Origin: https://<YOUR_DOMAIN>" -H "Content-Type: application/json" \
  -d '{"test_name":"Prod Smoke","url":"https://httpbin.org/get","method":"GET","requests":10,"concurrency":2}' \
  https://<YOUR_DOMAIN>/api/v1/tests | jq -r .test_id)

# 3. Poll status & fetch history/results
curl -sS -b /tmp/sessA.txt https://<YOUR_DOMAIN>/api/v1/tests/$TEST_ID/status | jq .
curl -sS -b /tmp/sessA.txt https://<YOUR_DOMAIN>/api/v1/tests | jq .

# 4. Create Browser B cookie jar and confirm 404 isolation
curl -sS -c /tmp/sessB.txt -X POST -H "Origin: https://<YOUR_DOMAIN>" https://<YOUR_DOMAIN>/api/v1/session/anonymous >/dev/null
curl -i -sS -b /tmp/sessB.txt https://<YOUR_DOMAIN>/api/v1/tests/$TEST_ID   # Must return HTTP 404
rm -f /tmp/sessA.txt /tmp/sessB.txt
```

To inspect Grafana securely over SSH without exposing port `3000`:
```bash
ssh -N -L 3000:127.0.0.1:3000 <SSH_USER>@<YOUR_VM_PUBLIC_IP>
# Open http://localhost:3000 locally
```

## 10. PostgreSQL Backups & Restore

Create a compressed backup (`pg_dump -Fc`):
```bash
mkdir -p /opt/loadtest-backups
docker exec loadtest_postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > "/opt/loadtest-backups/loadtest_$(date -u +%Y%m%dT%H%M%SZ).dump"
ls -lh /opt/loadtest-backups/
```

Restore & verify a backup (stop writers briefly or restore into a verification DB first):
```bash
# Non-destructive restore verification into a temporary database:
docker exec loadtest_postgres sh -c 'psql -U "$POSTGRES_USER" -d postgres -c "DROP DATABASE IF EXISTS loadtest_restore_check;" && psql -U "$POSTGRES_USER" -d postgres -c "CREATE DATABASE loadtest_restore_check;"'
cat /opt/loadtest-backups/<BACKUP_FILE>.dump | docker exec -i loadtest_postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d loadtest_restore_check --no-owner'
docker exec loadtest_postgres sh -c 'psql -U "$POSTGRES_USER" -d loadtest_restore_check -c "SELECT COUNT(*) AS sessions FROM anonymous_sessions; SELECT COUNT(*) AS tests FROM load_tests;"'
docker exec loadtest_postgres sh -c 'psql -U "$POSTGRES_USER" -d postgres -c "DROP DATABASE loadtest_restore_check;"'
```

## 11. Redeployment & Rollback

Deploy a new immutable SHA:
```bash
sed -i 's/^IMAGE_TAG=.*/IMAGE_TAG=<NEW_GIT_SHA>/' .env.production
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml pull
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml up -d
```

Rollback to a previous immutable SHA:
```bash
sed -i 's/^IMAGE_TAG=.*/IMAGE_TAG=<PREVIOUS_GIT_SHA>/' .env.production
docker compose --env-file .env.production -f docker-compose.yml -f compose.production.yml up -d
```


## 11. Vercel Frontend Deployment (Same-Origin `/api/*` Rewrite Proxy)

To deploy the React frontend on the free `*.vercel.app` subdomain while keeping `HttpOnly`, `Secure`, `SameSite=Lax` cookies and strict `Sec-Fetch-Site` CSRF validation intact:

1. In `client/vercel.json`, replace `https://YOUR_ORACLE_BACKEND_DOMAIN` with the actual HTTPS origin served by Caddy on your Oracle Cloud VM (e.g. `https://api-your-vm.duckdns.org` or your HTTPS domain).
2. In the Vercel project settings:
   - **Root Directory:** `client`
   - **Build Command:** `npm run build`
   - **Output Directory:** `dist`
   - **Environment Variables:**
     - `VITE_API_BASE_URL` = *(leave empty so requests stay same-origin against `/api/*`)*
     - `VITE_PUBLIC_SITE_URL` = `https://<your-project>.vercel.app`
3. In `.env.production` on the Oracle Cloud VM:
   - `FRONTEND_ORIGIN=https://<your-project>.vercel.app`
   - `COOKIE_SECURE=true`
   - `COOKIE_SAME_SITE=lax`
   - `TRUSTED_PROXIES=172.16.0.0/12` (Docker bridge subnet where Caddy runs)
   - Emergency kill switches (optional): `DISABLE_NEW_TESTS=false`, `DISABLE_AI_ANALYSIS=false`
   - Abuse caps: `ANONYMOUS_SESSION_CREATE_RATE_PER_MIN=10`, `IP_RATE_LIMIT_PER_MIN=60`, `GLOBAL_MAX_ACTIVE_TESTS=10`

### Security & Proxy Notes for Vercel Rewrites
- **Cookies:** `api-gateway` sets host-only cookies (no `Domain` attribute), so `Set-Cookie` passes through Vercel and is stored on `https://<your-project>.vercel.app` with `HttpOnly; Secure; SameSite=Lax; Path=/`.
- **CSRF:** Browser requests stay same-origin (`Sec-Fetch-Site: same-origin`, `Origin: https://<your-project>.vercel.app`), so CSRF validation remains at full strength without relaxing `Sec-Fetch-Site` checks.
- **`X-Forwarded-For`:** Caddy overwrites `X-Forwarded-For` with `{remote_host}` to prevent IP spoofing from direct callers. As a result, when traffic arrives via Vercel's rewrite proxy, the Gateway sees **Vercel's egress IP** rather than the individual end-user IP (so `IP_RATE_LIMIT_PER_MIN` and `ANONYMOUS_SESSION_CREATE_RATE_PER_MIN` act as shared Vercel-edge protection until you configure Vercel-trusted proxy ranges or move to same-site custom subdomains). Keep `GLOBAL_MAX_ACTIVE_TESTS` and per-session quotas enabled as your primary abuse defense.
- **Static assets:** `client/vercel.json` excludes `/og-preview.png`, `/og-preview.svg`, `/favicon.svg`, and `/assets/` from the SPA rewrite so social previews and favicons return `200` directly.
