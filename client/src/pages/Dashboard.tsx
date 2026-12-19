import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { RefreshCw, Zap } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import StatsCard from "@/features/dashboard/components/StatsCards";
import RecentTestResults from "@/features/dashboard/components/RecentTableResult";
import DashboardCharts from "@/features/dashboard/components/DashboardCharts";
import { ErrorState, LoadingState } from "@/components/ui/States";
import { formatMs } from "@/lib/utils";
import { getDashboardSummary } from "@/services/api";
import { useSession } from "@/contexts/useSession";
import type { DashboardSummary } from "@/types/api";

export default function Dashboard() {
  const navigate = useNavigate();
  const { ready: sessionReady, initializing: sessionLoading, session } = useSession();
  const [summary, setSummary] = useState<DashboardSummary | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const sessionId = session?.sessionId || null;

  const loadSummary = useCallback(async () => {
    if (!sessionReady || !sessionId) return;
    setLoading(true);
    setError(null);
    try {
      const data = await getDashboardSummary();
      setSummary(data);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load dashboard metrics");
    } finally {
      setLoading(false);
    }
  }, [sessionReady, sessionId]);

  useEffect(() => {
    setSummary(null);
    if (sessionReady && sessionId) {
      loadSummary();
    } else if (!sessionLoading) {
      setLoading(false);
    }
  }, [sessionReady, sessionId, sessionLoading, loadSummary]);

  return (
    <MainLayout>
      <div className="space-y-6 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-lg font-bold text-zinc-100">Session Telemetry Dashboard</h1>
            <p className="text-xs text-zinc-500">
              Persistent performance overview isolated to your anonymous browser session
              {session?.sessionId ? ` (${session.sessionId.slice(0, 8)})` : ""}.
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={loadSummary}
              disabled={loading || !sessionReady}
              className="inline-flex items-center gap-1.5 rounded border border-[#2f2f2f] bg-[#161616] px-3 py-2 text-xs text-zinc-300 hover:bg-[#222] disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
              Refresh
            </button>
            <button
              type="button"
              onClick={() => navigate("/load-test")}
              className="inline-flex items-center gap-1.5 rounded bg-[#F4793A] px-4 py-2 text-xs font-semibold text-white hover:bg-[#e5682e]"
            >
              <Zap className="h-3.5 w-3.5" />
              New Load Test
            </button>
          </div>
        </div>

        {error && (
          <ErrorState
            title="Unable to load session metrics"
            message={error}
            onRetry={loadSummary}
          />
        )}

        {(loading || sessionLoading) && !summary ? (
          <LoadingState message="Loading your session telemetry from PostgreSQL…" />
        ) : summary ? (
          <>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-8">
              <StatsCard
                title="Total Tests"
                value={String(summary.total_tests)}
                subtitle={`${summary.queued_tests} queued`}
              />
              <StatsCard
                title="Running"
                value={String(summary.running_tests)}
                accent={summary.running_tests > 0 ? "text-sky-400" : "text-zinc-100"}
              />
              <StatsCard
                title="Completed"
                value={String(summary.completed_tests)}
                accent="text-emerald-400"
              />
              <StatsCard
                title="Failed"
                value={String(summary.failed_tests)}
                accent={summary.failed_tests > 0 ? "text-red-400" : "text-zinc-100"}
              />
              <StatsCard
                title="Total Requests"
                value={(summary.total_requests_executed ?? 0).toLocaleString()}
              />
              <StatsCard
                title="Avg Latency"
                value={formatMs(summary.average_latency_ms)}
              />
              <StatsCard
                title="P95 Latency"
                value={formatMs(summary.p95_latency_ms ?? 0)}
              />
              <StatsCard
                title="Avg Throughput"
                value={`${summary.average_rps.toFixed(1)} rps`}
                subtitle={`${summary.average_error_rate.toFixed(2)}% err`}
                accent="text-[#F4793A]"
              />
            </div>

            <DashboardCharts points={summary.time_series} />

            <RecentTestResults results={summary.recent_tests} />
          </>
        ) : null}
      </div>
    </MainLayout>
  );
}
