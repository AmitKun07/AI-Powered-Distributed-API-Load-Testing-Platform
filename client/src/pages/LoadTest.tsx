import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { Play, Plus, Square, Trash2, ExternalLink } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import MetricsList from "@/features/load-test/components/MetricsList";
import AIInsightPanel from "@/features/load-test/components/AIInsightPanel";
import { ErrorState, StatusBadge } from "@/components/ui/States";
import { formatMs } from "@/lib/utils";
import {
  cancelTest,
  createLoadTest,
  getAIAnalysis,
  getPlatformConfig,
  getTestResults,
  getTestStatus,
  triggerAIAnalysis,
} from "@/services/api";
import { useSession } from "@/contexts/useSession";
import type {
  AIAnalysisResponse,
  CreateTestRequest,
  HttpMethod,
  PlatformConfig,
  TestResultRecord,
  TestStatusResponse,
} from "@/types/api";

type HeaderRow = { id: string; key: string; value: string; enabled: boolean };

const METHODS: HttpMethod[] = ["GET", "POST", "PUT", "PATCH", "DELETE"];

const TERMINAL_STATUSES = new Set(["completed", "failed", "cancelled"]);

function loadDefaults(): { requests: string; concurrency: string; timeoutMs: string } {
  try {
    const raw = localStorage.getItem("loadlab_defaults");
    if (raw) {
      const parsed = JSON.parse(raw);
      return {
        requests: String(parsed.requests || 100),
        concurrency: String(parsed.concurrency || 10),
        timeoutMs: String(parsed.timeout_ms || 10000),
      };
    }
  } catch {
    // ignore storage errors
  }
  return { requests: "100", concurrency: "10", timeoutMs: "10000" };
}

export default function LoadTestPage() {
  const location = useLocation();
  const navigate = useNavigate();
  const { ready: sessionReady } = useSession();
  const retryConfig = (location.state as { retryConfig?: Partial<CreateTestRequest> } | null)?.retryConfig;
  const defaults = loadDefaults();

  const [config, setConfig] = useState<PlatformConfig | null>(null);
  const [testName, setTestName] = useState(retryConfig?.test_name || "");
  const [url, setUrl] = useState(retryConfig?.url || "https://httpbin.org/get");
  const [method, setMethod] = useState<HttpMethod>(retryConfig?.method || "GET");
  const [requests, setRequests] = useState(String(retryConfig?.requests || defaults.requests));
  const [concurrency, setConcurrency] = useState(String(retryConfig?.concurrency || defaults.concurrency));
  const [timeoutMs, setTimeoutMs] = useState(String(retryConfig?.timeout_ms || defaults.timeoutMs));
  const [body, setBody] = useState(retryConfig?.body || "");
  const [headers, setHeaders] = useState<HeaderRow[]>(() => {
    if (retryConfig?.headers && Object.keys(retryConfig.headers).length > 0) {
      return Object.entries(retryConfig.headers).map(([key, value], idx) => ({
        id: `h-${idx}`,
        key,
        value,
        enabled: true,
      }));
    }
    return [{ id: "h-1", key: "Accept", value: "application/json", enabled: true }];
  });

  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const [activeTestId, setActiveTestId] = useState<string | null>(null);
  const [liveStatus, setLiveStatus] = useState<TestStatusResponse | null>(null);
  const [testResult, setTestResult] = useState<TestResultRecord | null>(null);
  const [pollError, setPollError] = useState<string | null>(null);

  const [analysis, setAnalysis] = useState<AIAnalysisResponse | null>(null);
  const [analysisLoading, setAnalysisLoading] = useState(false);
  const [analysisError, setAnalysisError] = useState<string | null>(null);

  const [cancelling, setCancelling] = useState(false);

  const pollTimerRef = useRef<number | null>(null);
  const mountedRef = useRef(true);
  const activeTestIdRef = useRef<string | null>(null);
  const pollInFlightRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    getPlatformConfig()
      .then((cfg) => {
        if (mountedRef.current) setConfig(cfg);
      })
      .catch(() => {
        // Fallback limits shown until gateway reachable
      });
    return () => {
      mountedRef.current = false;
      if (pollTimerRef.current !== null) {
        window.clearInterval(pollTimerRef.current);
        pollTimerRef.current = null;
      }
    };
  }, []);

  const stopPolling = () => {
    if (pollTimerRef.current !== null) {
      window.clearInterval(pollTimerRef.current);
      pollTimerRef.current = null;
    }
    pollInFlightRef.current = false;
  };

  const fetchCompletedData = async (testId: string) => {
    try {
      const res = await getTestResults(testId);
      if (mountedRef.current && activeTestIdRef.current === testId) {
        setTestResult(res);
      }
    } catch {
      // Results might not exist for failed/cancelled tests
    }
    try {
      const existingAI = await getAIAnalysis(testId);
      if (mountedRef.current && activeTestIdRef.current === testId) {
        setAnalysis(existingAI);
      }
    } catch {
      // Not generated yet
    }
  };

  const startPolling = (testId: string) => {
    stopPolling();
    activeTestIdRef.current = testId;

    const pollOnce = async () => {
      if (pollInFlightRef.current || !mountedRef.current || activeTestIdRef.current !== testId) {
        return;
      }
      pollInFlightRef.current = true;
      try {
        const st = await getTestStatus(testId);
        if (!mountedRef.current || activeTestIdRef.current !== testId) return;
        setLiveStatus(st);
        setPollError(null);
        if (TERMINAL_STATUSES.has(st.status)) {
          stopPolling();
          await fetchCompletedData(testId);
        }
      } catch (err) {
        if (mountedRef.current && activeTestIdRef.current === testId) {
          setPollError(err instanceof Error ? err.message : "Failed polling test status");
        }
      } finally {
        pollInFlightRef.current = false;
      }
    };

    pollOnce();
    pollTimerRef.current = window.setInterval(pollOnce, 1500);
  };

  const validateForm = (): string | null => {
    const trimmedUrl = url.trim();
    if (!trimmedUrl) return "Target URL is required.";
    try {
      const parsed = new URL(trimmedUrl);
      if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
        return "URL must start with http:// or https://.";
      }
    } catch {
      return "Enter a valid URL (e.g. https://api.example.com/health).";
    }

    const reqNum = Number(requests);
    const concNum = Number(concurrency);
    const toNum = Number(timeoutMs);

    if (!Number.isInteger(reqNum) || reqNum <= 0) return "Total requests must be a positive integer.";
    if (config && reqNum > config.max_requests) {
      return `Total requests cannot exceed ${config.max_requests.toLocaleString()}.`;
    }
    if (!Number.isInteger(concNum) || concNum <= 0) return "Concurrency must be a positive integer.";
    if (config && concNum > config.max_concurrency) {
      return `Concurrency cannot exceed ${config.max_concurrency.toLocaleString()}.`;
    }
    if (!Number.isInteger(toNum) || toNum < 100) return "Timeout must be at least 100 ms.";
    if (config && toNum > config.max_timeout_ms) {
      return `Timeout cannot exceed ${config.max_timeout_ms.toLocaleString()} ms.`;
    }
    return null;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setFormError(null);

    const validationErr = validateForm();
    if (validationErr) {
      setFormError(validationErr);
      return;
    }

    const headerMap: Record<string, string> = {};
    for (const h of headers) {
      if (h.enabled && h.key.trim()) {
        headerMap[h.key.trim()] = h.value;
      }
    }

    setSubmitting(true);
    setTestResult(null);
    setAnalysis(null);
    setAnalysisError(null);
    setPollError(null);

    try {
      const created = await createLoadTest({
        test_name: testName.trim() || undefined,
        url: url.trim(),
        method,
        requests: Number(requests),
        concurrency: Number(concurrency),
        timeout_ms: Number(timeoutMs),
        headers: Object.keys(headerMap).length > 0 ? headerMap : undefined,
        body: method !== "GET" && body.trim() ? body : undefined,
      });

      setActiveTestId(created.test_id);
      setLiveStatus({
        test_id: created.test_id,
        status: created.status,
        total_requests: Number(requests),
        successful_requests: 0,
        failed_requests: 0,
        elapsed_ms: 0,
        cache_source: "redis",
      });
      startPolling(created.test_id);
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed to submit load test");
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async () => {
    if (!activeTestId || cancelling) return;
    setCancelling(true);
    try {
      await cancelTest(activeTestId);
      const st = await getTestStatus(activeTestId);
      if (mountedRef.current) {
        setLiveStatus(st);
        if (TERMINAL_STATUSES.has(st.status)) {
          stopPolling();
          await fetchCompletedData(activeTestId);
        }
      }
    } catch (err) {
      if (mountedRef.current) {
        setPollError(err instanceof Error ? err.message : "Failed to cancel test");
      }
    } finally {
      if (mountedRef.current) setCancelling(false);
    }
  };

  const handleAnalyze = async (force = false) => {
    if (!activeTestId) return;
    setAnalysisLoading(true);
    setAnalysisError(null);
    try {
      const res = await triggerAIAnalysis(activeTestId, force);
      setAnalysis(res);
    } catch (err) {
      setAnalysisError(err instanceof Error ? err.message : "AI analysis failed");
    } finally {
      setAnalysisLoading(false);
    }
  };

  const completedSoFar = (liveStatus?.successful_requests || 0) + (liveStatus?.failed_requests || 0);
  const progressPct =
    liveStatus && liveStatus.total_requests > 0
      ? Math.min(100, Math.round((completedSoFar / liveStatus.total_requests) * 100))
      : 0;

  return (
    <MainLayout>
      <div className="space-y-6 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h1 className="text-lg font-bold text-zinc-100">Load Test Configuration</h1>
            <p className="text-xs text-zinc-500">
              Queue a distributed HTTP load test via Kafka workers with real-time status polling.
            </p>
          </div>
          {config && (
            <div className="rounded border border-[#2a2a2a] bg-[#161616] px-3 py-1.5 text-[11px] text-zinc-400">
              Limits: max {config.max_requests.toLocaleString()} reqs · {config.max_concurrency} concurrency · {config.max_timeout_ms / 1000}s timeout ·{" "}
              {config.anonymous_max_active_tests ?? 1} active / {config.anonymous_max_tests_per_hour ?? 10} hourly
              {config.allow_private_targets ? " · local targets allowed" : " · private IPs blocked"}
            </div>
          )}
        </div>

        <form onSubmit={handleSubmit} className="space-y-5 rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
          {formError && <ErrorState title="Validation / Submission Error" message={formError} />}

          <div className="grid gap-4 md:grid-cols-3">
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Test Name (optional)</span>
              <input
                value={testName}
                onChange={(e) => setTestName(e.target.value)}
                placeholder="e.g. Users API Baseline"
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
              />
            </label>

            <label className="flex flex-col gap-1.5 text-xs text-zinc-400 md:col-span-2">
              <span>Target URL *</span>
              <div className="flex gap-2">
                <select
                  value={method}
                  onChange={(e) => setMethod(e.target.value as HttpMethod)}
                  className="h-9 rounded border border-[#303030] bg-[#1e1e1e] px-2.5 text-xs font-bold text-[#F4793A] focus:border-[#F4793A] focus:outline-none"
                >
                  {METHODS.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
                <input
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                  placeholder="https://api.example.com/v1/health"
                  className="h-9 min-w-0 flex-1 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
                />
              </div>
            </label>
          </div>

          <div className="grid gap-4 sm:grid-cols-3">
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Total Requests *</span>
              <input
                type="number"
                min={1}
                max={config?.max_requests || 100000}
                value={requests}
                onChange={(e) => setRequests(e.target.value)}
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
              />
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Concurrency *</span>
              <input
                type="number"
                min={1}
                max={config?.max_concurrency || 500}
                value={concurrency}
                onChange={(e) => setConcurrency(e.target.value)}
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
              />
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-zinc-400">
              <span>Request Timeout (ms) *</span>
              <input
                type="number"
                min={100}
                max={config?.max_timeout_ms || 60000}
                value={timeoutMs}
                onChange={(e) => setTimeoutMs(e.target.value)}
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
              />
            </label>
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <div>
              <div className="mb-2 flex items-center justify-between">
                <span className="text-xs font-semibold text-zinc-300">Request Headers</span>
                <button
                  type="button"
                  onClick={() =>
                    setHeaders((prev) => [...prev, { id: `h-${Date.now()}`, key: "", value: "", enabled: true }])
                  }
                  className="inline-flex items-center gap-1 rounded border border-[#333] px-2 py-1 text-[11px] text-zinc-300 hover:bg-[#222]"
                >
                  <Plus className="h-3 w-3" /> Add Header
                </button>
              </div>
              <div className="space-y-2 rounded border border-[#252525] bg-[#121212] p-2.5">
                {headers.map((h) => (
                  <div key={h.id} className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={h.enabled}
                      onChange={(e) =>
                        setHeaders((prev) =>
                          prev.map((row) => (row.id === h.id ? { ...row, enabled: e.target.checked } : row))
                        )
                      }
                      className="accent-[#F4793A]"
                    />
                    <input
                      value={h.key}
                      onChange={(e) =>
                        setHeaders((prev) =>
                          prev.map((row) => (row.id === h.id ? { ...row, key: e.target.value } : row))
                        )
                      }
                      placeholder="Header name"
                      className="h-8 min-w-0 flex-1 rounded border border-[#2a2a2a] bg-[#181818] px-2 text-xs text-zinc-200 focus:outline-none"
                    />
                    <input
                      value={h.value}
                      onChange={(e) =>
                        setHeaders((prev) =>
                          prev.map((row) => (row.id === h.id ? { ...row, value: e.target.value } : row))
                        )
                      }
                      placeholder="Value"
                      className="h-8 min-w-0 flex-1 rounded border border-[#2a2a2a] bg-[#181818] px-2 text-xs text-zinc-200 focus:outline-none"
                    />
                    <button
                      type="button"
                      onClick={() => setHeaders((prev) => prev.filter((row) => row.id !== h.id))}
                      className="rounded p-1 text-zinc-500 hover:text-red-400"
                      aria-label="Remove header"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ))}
                {headers.length === 0 && (
                  <p className="py-2 text-center text-[11px] text-zinc-600">No custom headers</p>
                )}
              </div>
            </div>

            <div>
              <div className="mb-2 flex items-center justify-between">
                <span className="text-xs font-semibold text-zinc-300">
                  Request Body {method === "GET" ? "(disabled for GET)" : "(JSON / Raw)"}
                </span>
              </div>
              <textarea
                value={body}
                onChange={(e) => setBody(e.target.value)}
                disabled={method === "GET"}
                rows={4}
                placeholder='{"example": true}'
                className="w-full rounded border border-[#2a2a2a] bg-[#121212] p-3 font-mono text-xs text-zinc-200 focus:border-[#F4793A] focus:outline-none disabled:opacity-40"
              />
            </div>
          </div>

          <div className="flex justify-end">
            <button
              type="submit"
              disabled={submitting || !sessionReady}
              className="inline-flex items-center gap-2 rounded bg-[#F4793A] px-5 py-2.5 text-xs font-bold text-white shadow hover:bg-[#e5682e] disabled:opacity-50"
            >
              <Play className="h-3.5 w-3.5" />
              {submitting ? "Queueing Load Test…" : !sessionReady ? "Initializing Session…" : "Start Load Test"}
            </button>
          </div>
        </form>

        {activeTestId && liveStatus && (
          <section className="space-y-4 rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <div className="flex items-center gap-2.5">
                  <h2 className="text-sm font-bold text-zinc-100">Live Test Execution</h2>
                  <StatusBadge status={liveStatus.status} />
                  <span className="rounded border border-[#2b2b2b] bg-[#1f1f1f] px-2 py-0.5 text-[10px] text-zinc-400">
                    via {liveStatus.cache_source}
                  </span>
                </div>
                <p className="mt-1 text-[11px] text-zinc-400">
                  Test ID: <span className="text-zinc-200">{activeTestId}</span> · Target: {url}
                </p>
              </div>

              <div className="flex items-center gap-2">
                {!TERMINAL_STATUSES.has(liveStatus.status) && (
                  <button
                    type="button"
                    disabled={cancelling}
                    onClick={handleCancel}
                    className="inline-flex items-center gap-1.5 rounded border border-red-500/40 bg-red-950/30 px-3 py-1.5 text-xs text-red-300 hover:bg-red-900/40 disabled:opacity-50"
                  >
                    <Square className="h-3 w-3" />
                    {cancelling ? "Cancelling…" : "Cancel"}
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => navigate(`/tests/${activeTestId}`)}
                  className="inline-flex items-center gap-1.5 rounded border border-[#333] bg-[#222] px-3 py-1.5 text-xs text-zinc-200 hover:bg-[#2a2a2a]"
                >
                  Full Report <ExternalLink className="h-3 w-3" />
                </button>
              </div>
            </div>

            {pollError && <ErrorState title="Status polling warning" message={pollError} />}

            {liveStatus.error_message && (
              <ErrorState title="Execution Notice" message={liveStatus.error_message} />
            )}

            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <div className="rounded border border-[#252525] bg-[#121212] p-3">
                <div className="text-[10px] uppercase text-zinc-500">Total Requests</div>
                <div className="mt-1 text-base font-semibold text-zinc-100">
                  {liveStatus.total_requests.toLocaleString()}
                </div>
              </div>
              <div className="rounded border border-[#252525] bg-[#121212] p-3">
                <div className="text-[10px] uppercase text-zinc-500">Successful</div>
                <div className="mt-1 text-base font-semibold text-emerald-400">
                  {liveStatus.successful_requests.toLocaleString()}
                </div>
              </div>
              <div className="rounded border border-[#252525] bg-[#121212] p-3">
                <div className="text-[10px] uppercase text-zinc-500">Failed</div>
                <div className="mt-1 text-base font-semibold text-red-400">
                  {liveStatus.failed_requests.toLocaleString()}
                </div>
              </div>
              <div className="rounded border border-[#252525] bg-[#121212] p-3">
                <div className="text-[10px] uppercase text-zinc-500">Elapsed Time</div>
                <div className="mt-1 text-base font-semibold text-zinc-100">
                  {formatMs(liveStatus.elapsed_ms)}
                </div>
              </div>
            </div>

            {(completedSoFar > 0 || liveStatus.status === "completed") && (
              <div>
                <div className="mb-1 flex justify-between text-[11px] text-zinc-400">
                  <span>Observed Progress</span>
                  <span>{liveStatus.status === "completed" ? 100 : progressPct}%</span>
                </div>
                <div className="h-2 w-full overflow-hidden rounded bg-[#242424]">
                  <div
                    className="h-full bg-[#F4793A] transition-all duration-300"
                    style={{ width: `${liveStatus.status === "completed" ? 100 : progressPct}%` }}
                  />
                </div>
              </div>
            )}

            {testResult && (
              <div className="grid gap-4 lg:grid-cols-2">
                <MetricsList result={testResult} />
                <AIInsightPanel
                  analysis={analysis}
                  loading={analysisLoading}
                  error={analysisError}
                  onAnalyze={handleAnalyze}
                  analyzeDisabled={liveStatus.status !== "completed"}
                />
              </div>
            )}
          </section>
        )}
      </div>
    </MainLayout>
  );
}
