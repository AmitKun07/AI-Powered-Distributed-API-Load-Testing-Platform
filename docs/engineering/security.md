# Security & SSRF Protection Architecture

## 1. Threat Model

Both the **API Gateway** (submission validation + Request Workspace HTTP proxy) and **Load Tester Workers** (high-concurrency HTTP execution) accept user-supplied URLs. Without strict controls, attackers could exploit these components to perform Server-Side Request Forgery (SSRF) against:
- Loopback interfaces (`127.0.0.1`, `::1`, `localhost`, `localhost.localdomain`)
- Private RFC1918 IPv4 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`) and RFC4193 IPv6 ULAs (`fc00::/7`)
- Link-local / cloud metadata endpoints (`169.254.0.0/16`, `169.254.169.254`, `metadata.google.internal`, `fe80::/10`)
- Unspecified / multicast / CGNAT (`100.64.0.0/10`) / IPv4-mapped IPv6 (`::ffff:127.0.0.1`)
- Alternate IP encodings (decimal integer `http://2130706433`, hex `http://0x7f000001`, octal `http://0177.0.0.1`)
- HTTP 30x redirects from a public host to an internal destination
- DNS rebinding (TOCTOU between initial DNS validation and socket `connect()`)

---

## 2. Multi-Layer SSRF Defense (`services/shared/validate`)

All external URL validation and HTTP execution use `services/shared/validate`:

### Layer 1: Static URL & Input Validation (`validate.go`)
- Restricts schemes strictly to `http` and `https`.
- Rejects embedded userinfo (`user:pass@host`) and missing hosts.
- Enforces HTTP method allowlist (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`), request count (`<= MAX_REQUESTS`), concurrency (`<= MAX_CONCURRENCY`), timeout bounds, header count/size limits, and body byte limits (`MAX_BODY_BYTES`).
- Normalizes alternate IP encodings (`parseAlternateIPv4` in `ssrf_client.go`) before hostname/IP checks so hex/octal/integer encodings cannot evade IP classification.

### Layer 2: Connection-Time Dial Validation & DNS Rebinding Defense (`ssrf_client.go`)
Instead of relying solely on pre-flight DNS checks before `http.Client.Do`, both Gateway Request Workspace (`handlers.go`) and Load Tester Executor (`executor.go`) use `validate.NewSafeHTTPClient(...)` backed by `validate.NewSafeTransport(...)`:

1. **Resolver Inspection**: Custom `DialContext` resolves hostnames at connection time via the configured `Resolver` interface (`LookupIPAddr`).
2. **All-Address Rejection**: Rejects connection if ANY resolved IP belongs to blocked CIDR ranges (when `AllowPrivateTargets == false`), preventing dual-record bypasses.
3. **IP Pinning at TCP Dial**: Dials the exact validated IP literal (`net.JoinHostPort(resolvedIP, port)`) directly on the socket while keeping `TLSClientConfig` hostname verification anchored to the original URL host, eliminating DNS rebinding TOCTOU windows without disabling TLS certificate validation.

### Layer 3: Redirect Target Validation (`CheckRedirect`)
`NewSafeHTTPClient` attaches a `CheckRedirect` policy to every HTTP client:
- Caps redirect hops at `maxRedirects` (`10` max hops).
- Validates every intermediate `Location` target via `ValidateTargetURLWithLookup` before allowing the client to follow the redirect.
- Returns `ErrSSRFBlocked` immediately if a public endpoint attempts to redirect toward localhost, metadata IPs, or internal ranges.

---

## 3. Secrets & Configuration Hygiene

- **No Secrets in Frontend**: Vite builds expose only `VITE_*` variables; `GEMINI_API_KEY`, `DATABASE_URL`, and `REDIS_URL` remain strictly backend-only.
- **Startup Guardrails & Clean Health Output**: `/ready` and `/health` endpoints report dependency status booleans/latencies without leaking passwords, stack traces, or raw DSNs.
- **Local Development Escape Hatch**: `ALLOW_PRIVATE_TARGETS` defaults strictly to `false` across production/Docker configs and must be explicitly enabled only for isolated local development or controlled integration benchmarks.
