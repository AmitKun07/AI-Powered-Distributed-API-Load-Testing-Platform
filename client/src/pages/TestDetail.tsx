import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { ArrowLeft, RotateCcw, Square, Trash2 } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import StatsCard from "@/features/dashboard/components/StatsCards";
import MetricsList from "@/features/load-test/components/MetricsList";
import AIInsightPanel from "@/features/load-test/components/AIInsightPanel";
import { ErrorState, LoadingState, StatusBadge } from "@/components/ui/States";
import { formatMs } from "@/lib/utils";
import {
  cancelTest,
  deleteTest,
  getAIAnalysis,
  getTestById,
  triggerAIAnalysis,
} from "@/services/api";
import { useSession } from "@/contexts/useSession";
import type { AIAnalysisResponse, TestRecord } from "@/types/api";

const TERMINAL_STATUSES = new Set(["completed", "failed", "cancelled"]);

export default function TestDetailPage() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const { ready: sessionReady, initializing: sessionLoading, session } = useSession();
  const sessionId = session?.sessionId || null;

  const [test, setTest] = useState<TestRecord | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [analysis, setAnalysis] = useState<AIAnalysisResponse | null>(null);
  const [analysisLoading, setAnalysisLoading] = useState(false);
  const [analysisError, setAnalysisError] = useState<string | null>(null);
  const [cancelling, setCancelling] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const mountedRef = useRef(true);
  const inFlightRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const fetchDetail = useCallback(async () => {
    if (!id || !sessionReady || !sessionId || inFlightRef.current) return;
    inFlightRef.current = true;
    try {
      const rec = await getTestById(id);
      if (!mountedRef.current) return;
      setTest(rec);
      setError(null);
      if (rec.status === "completed") {
        try {
          const cached = await getAIAnalysis(id);
          if (mountedRef.current) setAnalysis(cached);
        } catch {
          // Analysis not yet generated
        }
      }
    } catch (err) {
      if (mountedRef.current) {
        setError(err instanceof Error ? err.message : "Failed to load test details");
      }
    } finally {
      inFlightRef.current = false;
      if (mountedRef.current) setLoading(false);
    }
  }, [id, sessionReady, sessionId]);

  useEffect(() => {
    setTest(null);
    setAnalysis(null);
    if (sessionReady && sessionId) {
      setLoading(true);
      fetchDetail();
    } else if (!sessionLoading) {
      setLoading(false);
    }
  }, [sessionReady, sessionId, sessionLoading, fetchDetail]);

  useEffect(() => {
    if (!test || TERMINAL_STATUSES.has(test.status)) return;
    const timer = window.setInterval(fetchDetail, 2000);
    return () => window.clearInterval(timer);
  }, [test, fetchDetail]);

  const handleAnalyze = async (force = false) => {
    if (!id) return;
    setAnalysisLoading(true);
    setAnalysisError(null);
    try {
      const res = await triggerAIAnalysis(id, force);
      setAnalysis(res);
    } catch (err) {
      setAnalysisError(err instanceof Error ? err.message : "AI analysis failed");
    } finally {
      setAnalysisLoading(false);
    }
  };

  const handleCancel = async () => {
    if (!id || cancelling) return;
    setCancelling(true);
    try {
      await cancelTest(id);
      await fetchDetail();
    } catch (err) {
      if (mountedRef.current) {
        setError(err instanceof Error ? err.message : "Failed to cancel test");
      }
    } finally {
      if (mountedRef.current) setCancelling(false);
    }
  };

  const handleRetry = () => {
    if (!test) return;
    navigate("/load-test", {
      state: {
        retryConfig: {
          test_name: test.test_name,
          url: test.url,
          method: test.method,
          requests: test.total_requests,
          concurrency: test.concurrency,
          timeout_ms: test.timeout_ms,
          headers: test.headers,
          body: test.body,
        },
      },
    });
  };

  const handleDelete = async () => {
    if (!id || deleting) return;
    setDeleting(true);
    try {
      await deleteTest(id);
      navigate("/results");
    } catch (err) {
      if (mountedRef.current) {
        setError(err instanceof Error ? err.message : "Failed to delete test");
        setDeleting(false);
      }
    }
  };

  const statusDistEntries = test?.result
    ? Object.entries(test.result.status_code_distribution || {})
    : [];
  const totalStatusCount = statusDistEntries.reduce((acc, [, v]) => acc + v, 0);

  return (
    <MainLayout>
      <div className="space-y-6 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <button
              type="button"
              onClick={() => navigate("/results")}
              className="rounded border border-[#2f2f2f] bg-[#161616] p-2 text-zinc-400 hover:bg-[#222] hover:text-zinc-100"
            >
              <ArrowLeft className="h-4 w-4" />
            </button>
            <div>
              <div className="flex flex-wrap items-center gap-2.5">
                <h1 className="text-lg font-bold text-zinc-100">
                  {test?.test_name || "Load Test Report"}
                </h1>
                {test && <StatusBadge status={test.status} />}
              </div>
              <p className="mt-0.5 text-xs text-zinc-500">
                ID: {id} {test ? `· ${test.method} ${test.url}` : ""}
              </p>
            </div>
          </div>

          {test && (
            <div className="flex items-center gap-2">
              {!TERMINAL_STATUSES.has(test.status) && (
                <button
                  type="button"
                  disabled={cancelling}
                  onClick={handleCancel}
                  className="inline-flex items-center gap-1.5 rounded border border-red-500/40 bg-red-950/30 px-3 py-1.5 text-xs text-red-300 hover:bg-red-900/40 disabled:opacity-50"
                >
                  <Square className="h-3 w-3" /> {cancelling ? "Cancelling…" : "Cancel"}
                </button>
              )}
              <button
                type="button"
                onClick={handleRetry}
                className="inline-flex items-center gap-1.5 rounded border border-[#333] bg-[#202020] px-3 py-1.5 text-xs text-zinc-200 hover:bg-[#2a2a2a]"
              >
                <RotateCcw className="h-3.5 w-3.5" /> Retry Config
              </button>
              <button
                type="button"
                disabled={deleting}
                onClick={handleDelete}
                className="inline-flex items-center gap-1.5 rounded border border-red-500/30 bg-[#202020] px-3 py-1.5 text-xs text-red-300 hover:bg-red-950/30 disabled:opacity-40"
              >
                <Trash2 className="h-3.5 w-3.5" /> {deleting ? "Deleting…" : "Delete"}
              </button>
            </div>
          )}
        </div>

        {loading && !test && <LoadingState message="Loading test details…" />}
        {error && <ErrorState message={error} onRetry={fetchDetail} />}

        {test && (
          <>
            {test.error_message && (
              <ErrorState title="Test Notice" message={test.error_message} />
            )}

            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
              <StatsCard title="Total Requests" value={test.total_requests.toLocaleString()} />
              <StatsCard
                title="Successful"
                value={(test.result?.successful_requests ?? test.successful_requests).toLocaleString()}
                accent="text-emerald-400"
              />
              <StatsCard
                title="Failed"
                value={(test.result?.failed_requests ?? test.failed_requests).toLocaleString()}
                accent={(test.result?.failed_requests ?? test.failed_requests) > 0 ? "text-red-400" : "text-zinc-100"}
              />
              <StatsCard
                title="RPS"
                value={test.result ? test.result.rps.toFixed(2) : "—"}
                accent="text-[#F4793A]"
              />
              <StatsCard
                title="P95 Latency"
                value={test.result ? formatMs(test.result.p95_latency_ms) : "—"}
              />
              <StatsCard
                title="Error Rate"
                value={test.result ? `${test.result.error_rate.toFixed(2)}%` : "—"}
              />
            </div>

            {test.result && (
              <div className="grid gap-4 lg:grid-cols-2">
                <MetricsList result={test.result} />

                <section className="space-y-4 rounded-lg border border-[#2a2a2a] bg-[#181818] p-5">
                  <div>
                    <h3 className="mb-3 text-sm font-semibold text-zinc-100">
                      HTTP Status Code Distribution
                    </h3>
                    {statusDistEntries.length === 0 ? (
                      <p className="text-xs text-zinc-500">No HTTP responses received (transport failures only).</p>
                    ) : (
                      <div className="space-y-2.5">
                        {statusDistEntries.map(([code, count]) => {
                          const pct = totalStatusCount > 0 ? (count / totalStatusCount) * 100 : 0;
                          const color = code.startsWith("2")
                            ? "bg-emerald-500"
                            : code.startsWith("3")
                              ? "bg-sky-500"
                              : code.startsWith("4")
                                ? "bg-amber-500"
                                : "bg-red-500";
                          return (
                            <div key={code} className="space-y-1 text-xs">
                              <div className="flex justify-between text-zinc-300">
                                <span className="font-semibold">HTTP {code}</span>
                                <span>
                                  {count.toLocaleString()} ({pct.toFixed(1)}%)
                                </span>
                              </div>
                              <div className="h-2 w-full overflow-hidden rounded bg-[#242424]">
                                <div className={`h-full ${color}`} style={{ width: `${pct}%` }} />
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>

                  {Object.keys(test.result.error_distribution || {}).length > 0 && (
                    <div className="border-t border-[#262626] pt-4">
                      <h4 className="mb-2 text-xs font-semibold text-zinc-300">Error Breakdown</h4>
                      <div className="space-y-1.5 text-xs">
                        {Object.entries(test.result.error_distribution).map(([reason, count]) => (
                          <div key={reason} className="flex justify-between rounded bg-[#141414] px-3 py-1.5">
                            <span className="text-red-300">{reason}</span>
                            <span className="text-zinc-300">{count}</span>
                          </div>
                        ))}
                      </div>
                    </div>
                  )}
                </section>
              </div>
            )}

            <div id="ai">
              <AIInsightPanel
                analysis={analysis}
                loading={analysisLoading}
                error={analysisError}
                onAnalyze={handleAnalyze}
                analyzeDisabled={test.status !== "completed"}
              />
            </div>
          </>
        )}
      </div>
    </MainLayout>
  );
}
