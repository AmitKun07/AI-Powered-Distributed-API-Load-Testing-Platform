import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { ArrowLeft, ExternalLink, Square, Trash2 } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import StatsCard from "@/features/dashboard/components/StatsCards";
import { ErrorState, LoadingState, StatusBadge } from "@/components/ui/States";
import { useSession } from "@/contexts/useSession";
import { formatMs } from "@/lib/utils";
import { cancelBulkTest, deleteBulkTest, getBulkTestById } from "@/services/api";
import type { BulkTestRecord } from "@/types/api";

const TERMINAL_BULK = new Set(["completed", "partial", "failed", "cancelled"]);

export default function BulkTestDetailPage() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const { ready: sessionReady, initializing: sessionLoading } = useSession();

  const [bulk, setBulk] = useState<BulkTestRecord | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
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

  const fetchBulk = useCallback(async () => {
    if (!id || !sessionReady || inFlightRef.current) return;
    inFlightRef.current = true;
    try {
      const rec = await getBulkTestById(id);
      if (!mountedRef.current) return;
      setBulk(rec);
      setError(null);
    } catch (err) {
      if (mountedRef.current) {
        setError(err instanceof Error ? err.message : "Failed to load bulk suite details");
      }
    } finally {
      inFlightRef.current = false;
      if (mountedRef.current) setLoading(false);
    }
  }, [id, sessionReady]);

  useEffect(() => {
    if (sessionReady) {
      setLoading(true);
      fetchBulk();
    } else if (!sessionLoading) {
      setLoading(false);
    }
  }, [sessionReady, sessionLoading, fetchBulk]);

  useEffect(() => {
    if (!bulk || TERMINAL_BULK.has(bulk.status)) return;
    const timer = window.setInterval(fetchBulk, 2000);
    return () => window.clearInterval(timer);
  }, [bulk, fetchBulk]);

  const handleCancel = async () => {
    if (!id || cancelling) return;
    setCancelling(true);
    try {
      const updated = await cancelBulkTest(id);
      if (mountedRef.current) setBulk(updated);
    } catch (err) {
      if (mountedRef.current) setError(err instanceof Error ? err.message : "Failed to cancel bulk suite");
    } finally {
      if (mountedRef.current) setCancelling(false);
    }
  };

  const handleDelete = async () => {
    if (!id || deleting) return;
    setDeleting(true);
    try {
      await deleteBulkTest(id);
      navigate("/bulk-tests");
    } catch (err) {
      if (mountedRef.current) {
        setError(err instanceof Error ? err.message : "Failed to delete bulk suite");
        setDeleting(false);
      }
    }
  };

  return (
    <MainLayout>
      <div className="space-y-6 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <button
              type="button"
              onClick={() => navigate("/bulk-tests")}
              className="rounded border border-[#2f2f2f] bg-[#161616] p-2 text-zinc-400 hover:bg-[#222] hover:text-zinc-100"
            >
              <ArrowLeft className="h-4 w-4" />
            </button>
            <div>
              <div className="flex items-center gap-2.5">
                <h1 className="text-lg font-bold text-zinc-100">{bulk?.name || "Bulk Test Suite"}</h1>
                {bulk && <StatusBadge status={bulk.status === "partial" ? "failed" : bulk.status} />}
              </div>
              <p className="mt-0.5 text-xs text-zinc-500">Bulk ID: {id}</p>
            </div>
          </div>

          {bulk && (
            <div className="flex items-center gap-2">
              {!TERMINAL_BULK.has(bulk.status) && (
                <button
                  type="button"
                  disabled={cancelling}
                  onClick={handleCancel}
                  className="inline-flex items-center gap-1.5 rounded border border-red-500/40 bg-red-950/30 px-3 py-1.5 text-xs text-red-300 hover:bg-red-900/40 disabled:opacity-50"
                >
                  <Square className="h-3 w-3" /> {cancelling ? "Cancelling…" : "Cancel Remaining"}
                </button>
              )}
              <button
                type="button"
                disabled={deleting}
                onClick={handleDelete}
                className="inline-flex items-center gap-1.5 rounded border border-red-500/30 bg-[#202020] px-3 py-1.5 text-xs text-red-300 hover:bg-red-950/30 disabled:opacity-40"
              >
                <Trash2 className="h-3.5 w-3.5" /> {deleting ? "Deleting…" : "Delete Suite"}
              </button>
            </div>
          )}
        </div>

        {(loading || sessionLoading) && !bulk && <LoadingState message="Loading bulk suite runs…" />}
        {error && <ErrorState message={error} onRetry={fetchBulk} />}

        {bulk && (
          <>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
              <StatsCard title="Total Targets" value={String(bulk.total_items)} />
              <StatsCard title="Queued" value={String(bulk.queued_items)} />
              <StatsCard title="Running" value={String(bulk.running_items)} accent="text-sky-400" />
              <StatsCard title="Completed" value={String(bulk.completed_items)} accent="text-emerald-400" />
              <StatsCard
                title="Failed / Cancelled"
                value={`${bulk.failed_items} / ${bulk.cancelled_items}`}
                accent={bulk.failed_items > 0 ? "text-red-400" : "text-zinc-200"}
              />
            </div>

            <div className="overflow-hidden rounded-lg border border-[#2a2a2a] bg-[#161616]">
              <div className="border-b border-[#252525] bg-[#1c1c1c] px-4 py-3 text-xs font-bold uppercase tracking-wider text-zinc-300">
                Child Test Executions
              </div>
              <div className="overflow-x-auto">
                <table className="w-full min-w-[780px] border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b border-[#252525] bg-[#181818] text-[11px] uppercase tracking-wider text-zinc-500">
                      <th className="px-4 py-2.5">Child Test</th>
                      <th className="px-4 py-2.5">Target URL</th>
                      <th className="px-4 py-2.5">Status</th>
                      <th className="px-4 py-2.5 text-right">RPS</th>
                      <th className="px-4 py-2.5 text-right">Avg</th>
                      <th className="px-4 py-2.5 text-right">P95</th>
                      <th className="px-4 py-2.5 text-right">Err %</th>
                      <th className="px-4 py-2.5 text-right">Report</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[#222]">
                    {(bulk.tests || []).map((child) => (
                      <tr
                        key={child.test_id}
                        onClick={() => navigate(`/tests/${child.test_id}`)}
                        className="cursor-pointer hover:bg-[#1f1f1f]"
                      >
                        <td className="px-4 py-3 font-semibold text-zinc-100">
                          {child.test_name || child.test_id.slice(0, 8)}
                        </td>
                        <td className="max-w-[260px] truncate px-4 py-3 text-zinc-300" title={child.url}>
                          <span className="mr-1.5 rounded bg-[#252525] px-1.5 py-0.5 text-[10px] text-zinc-400">
                            {child.method}
                          </span>
                          {child.url}
                        </td>
                        <td className="px-4 py-3">
                          <StatusBadge status={child.status} />
                        </td>
                        <td className="px-4 py-3 text-right text-zinc-200">
                          {child.result ? child.result.rps.toFixed(2) : "—"}
                        </td>
                        <td className="px-4 py-3 text-right text-zinc-300">
                          {child.result ? formatMs(child.result.average_latency_ms) : "—"}
                        </td>
                        <td className="px-4 py-3 text-right text-zinc-300">
                          {child.result ? formatMs(child.result.p95_latency_ms) : "—"}
                        </td>
                        <td className="px-4 py-3 text-right text-zinc-300">
                          {child.result ? `${child.result.error_rate.toFixed(1)}%` : "—"}
                        </td>
                        <td className="px-4 py-3 text-right">
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              navigate(`/tests/${child.test_id}`);
                            }}
                            className="rounded border border-[#333] p-1.5 text-zinc-400 hover:bg-[#252525] hover:text-zinc-100"
                          >
                            <ExternalLink className="h-3.5 w-3.5" />
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          </>
        )}
      </div>
    </MainLayout>
  );
}
