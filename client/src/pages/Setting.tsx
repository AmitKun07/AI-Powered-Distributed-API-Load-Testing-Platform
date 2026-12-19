import { useCallback, useEffect, useState } from "react";
import { CheckCircle2, RefreshCw, RotateCcw, Save, Shield, XCircle } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import { ErrorState, LoadingState } from "@/components/ui/States";
import { getHealth, getPlatformConfig } from "@/services/api";
import { useSession } from "@/contexts/useSession";
import type { HealthResponse, PlatformConfig } from "@/types/api";

function StatusPill({ up }: { up: boolean }) {
  return up ? (
    <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-0.5 text-[11px] font-medium text-emerald-400">
      <CheckCircle2 className="h-3 w-3" /> Connected
    </span>
  ) : (
    <span className="inline-flex items-center gap-1 rounded-full border border-red-500/30 bg-red-500/10 px-2.5 py-0.5 text-[11px] font-medium text-red-400">
      <XCircle className="h-3 w-3" /> Unavailable
    </span>
  );
}

export default function Settings() {
  const { session, rotateSession } = useSession();
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [config, setConfig] = useState<PlatformConfig | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [rotating, setRotating] = useState(false);

  const [defaultRequests, setDefaultRequests] = useState("100");
  const [defaultConcurrency, setDefaultConcurrency] = useState("10");
  const [defaultTimeoutMs, setDefaultTimeoutMs] = useState("10000");
  const [savedMsg, setSavedMsg] = useState<string | null>(null);

  useEffect(() => {
    try {
      const raw = localStorage.getItem("loadlab_defaults");
      if (raw) {
        const parsed = JSON.parse(raw);
        if (parsed.requests) setDefaultRequests(String(parsed.requests));
        if (parsed.concurrency) setDefaultConcurrency(String(parsed.concurrency));
        if (parsed.timeout_ms) setDefaultTimeoutMs(String(parsed.timeout_ms));
      }
    } catch {
      // ignore
    }
  }, []);

  const refresh = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [h, c] = await Promise.all([getHealth(), getPlatformConfig()]);
      setHealth(h);
      setConfig(c);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to inspect backend status");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    refresh();
  }, [refresh]);

  const handleSaveDefaults = (e: React.FormEvent) => {
    e.preventDefault();
    localStorage.setItem(
      "loadlab_defaults",
      JSON.stringify({
        requests: Math.max(1, Number(defaultRequests) || 100),
        concurrency: Math.max(1, Number(defaultConcurrency) || 10),
        timeout_ms: Math.max(100, Number(defaultTimeoutMs) || 10000),
      })
    );
    setSavedMsg("Default load test preferences saved locally.");
    window.setTimeout(() => setSavedMsg(null), 3000);
  };

  return (
    <MainLayout>
      <div className="space-y-6 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-lg font-bold text-zinc-100">Settings & Platform Connectivity</h1>
            <p className="text-xs text-zinc-500">
              Monitor service readiness and configure default test parameters. Secrets are never exposed here.
            </p>
          </div>
          <button
            type="button"
            onClick={refresh}
            disabled={loading}
            className="inline-flex items-center gap-1.5 rounded border border-[#303030] bg-[#161616] px-3 py-2 text-xs text-zinc-300 hover:bg-[#222] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
            Check Connectivity
          </button>
        </div>

        {error && <ErrorState title="Gateway Unreachable" message={error} onRetry={refresh} />}

        {loading && !health ? (
          <LoadingState message="Checking backend dependencies…" />
        ) : health ? (
          <section className="rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
            <h2 className="mb-4 text-sm font-semibold text-zinc-100">Infrastructure Health</h2>
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
              <div className="flex items-center justify-between rounded border border-[#242424] bg-[#121212] p-3 text-xs">
                <span className="text-zinc-300">API Gateway</span>
                <StatusPill up={health.status === "ok"} />
              </div>
              <div className="flex items-center justify-between rounded border border-[#242424] bg-[#121212] p-3 text-xs">
                <span className="text-zinc-300">PostgreSQL</span>
                <StatusPill up={health.dependencies.postgres?.status === "up"} />
              </div>
              <div className="flex items-center justify-between rounded border border-[#242424] bg-[#121212] p-3 text-xs">
                <span className="text-zinc-300">Redis</span>
                <StatusPill up={health.dependencies.redis?.status === "up"} />
              </div>
              <div className="flex items-center justify-between rounded border border-[#242424] bg-[#121212] p-3 text-xs">
                <span className="text-zinc-300">Kafka</span>
                <StatusPill up={health.dependencies.kafka?.status === "up"} />
              </div>
              <div className="flex items-center justify-between rounded border border-[#242424] bg-[#121212] p-3 text-xs">
                <span className="text-zinc-300">AI Analyzer</span>
                <StatusPill up={health.dependencies.ai_analyzer?.status === "up"} />
              </div>
            </div>
          </section>
        ) : null}

        <section className="rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className="flex items-center gap-2 text-sm font-semibold text-zinc-100">
                <Shield className="h-4 w-4 text-[#F4793A]" /> Anonymous Browser Session
              </h2>
              <p className="mt-1 text-xs text-zinc-500">
                Tests and bulk suites are scoped to your HttpOnly session cookie. Tokens are never stored in browser JS storage.
              </p>
            </div>
            <button
              type="button"
              disabled={rotating}
              onClick={async () => {
                setRotating(true);
                try {
                  await rotateSession();
                } finally {
                  setRotating(false);
                }
              }}
              className="inline-flex items-center gap-1.5 rounded border border-[#333] bg-[#202020] px-3 py-1.5 text-xs text-zinc-200 hover:bg-[#2a2a2a] disabled:opacity-50"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {rotating ? "Resetting…" : "Start New Session"}
            </button>
          </div>
          {session && (
            <dl className="mt-4 grid gap-3 text-xs sm:grid-cols-2">
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Session ID</dt>
                <dd className="mt-1 font-semibold text-zinc-100">{session.sessionId}</dd>
              </div>
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Expires At</dt>
                <dd className="mt-1 font-semibold text-zinc-100">
                  {new Date(session.expiresAt).toLocaleString()}
                </dd>
              </div>
            </dl>
          )}
        </section>

        {config && (
          <section className="rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
            <h2 className="mb-3 text-sm font-semibold text-zinc-100">Session Quotas & Gateway Limits</h2>
            <dl className="grid gap-3 text-xs sm:grid-cols-2 lg:grid-cols-3">
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Max Requests / Test</dt>
                <dd className="mt-1 font-semibold text-zinc-100">{config.max_requests.toLocaleString()}</dd>
              </div>
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Max Concurrency</dt>
                <dd className="mt-1 font-semibold text-zinc-100">{config.max_concurrency.toLocaleString()}</dd>
              </div>
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Max Timeout</dt>
                <dd className="mt-1 font-semibold text-zinc-100">{config.max_timeout_ms.toLocaleString()} ms</dd>
              </div>
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Private / Localhost Targets</dt>
                <dd className="mt-1 font-semibold text-zinc-100">
                  {config.allow_private_targets ? "Allowed (dev mode)" : "Blocked (SSRF protection active)"}
                </dd>
              </div>
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">3xx Redirect Policy</dt>
                <dd className="mt-1 font-semibold text-zinc-100">
                  {config.allow_3xx_success ? "Counted as success" : "Recorded as redirect (non-2xx)"}
                </dd>
              </div>
              <div className="rounded border border-[#242424] bg-[#121212] p-3">
                <dt className="text-zinc-500">Supported Methods</dt>
                <dd className="mt-1 font-semibold text-zinc-100">{config.supported_methods.join(", ")}</dd>
              </div>
            </dl>
          </section>
        )}

        <form onSubmit={handleSaveDefaults} className="space-y-4 rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
          <h2 className="text-sm font-semibold text-zinc-100">Default Load Test Settings</h2>
          {savedMsg && (
            <p className="rounded border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-300">
              {savedMsg}
            </p>
          )}
          <div className="grid gap-4 sm:grid-cols-3">
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Default Requests</span>
              <input
                type="number"
                min={1}
                value={defaultRequests}
                onChange={(e) => setDefaultRequests(e.target.value)}
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100"
              />
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Default Concurrency</span>
              <input
                type="number"
                min={1}
                value={defaultConcurrency}
                onChange={(e) => setDefaultConcurrency(e.target.value)}
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100"
              />
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Default Timeout (ms)</span>
              <input
                type="number"
                min={100}
                value={defaultTimeoutMs}
                onChange={(e) => setDefaultTimeoutMs(e.target.value)}
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100"
              />
            </label>
          </div>
          <button
            type="submit"
            className="inline-flex items-center gap-1.5 rounded bg-[#F4793A] px-4 py-2 text-xs font-semibold text-white hover:bg-[#e5682e]"
          >
            <Save className="h-3.5 w-3.5" /> Save Defaults
          </button>
        </form>
      </div>
    </MainLayout>
  );
}
