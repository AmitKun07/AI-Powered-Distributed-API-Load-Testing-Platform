import { useCallback, useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { RotateCcw, Search, Sparkles, ChevronLeft, ChevronRight, ExternalLink, Trash2 } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import { EmptyState, ErrorState, LoadingState, StatusBadge } from "@/components/ui/States";
import { formatMs } from "@/lib/utils";
import { deleteTest, listTests } from "@/services/api";
import { useSession } from "@/contexts/useSession";
import type { ListTestsResponse, TestRecord } from "@/types/api";

export default function ResultsPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const navigate = useNavigate();
  const { ready: sessionReady, initializing: sessionLoading, session } = useSession();
  const sessionId = session?.sessionId || null;

  const [search, setSearch] = useState(searchParams.get("search") || "");
  const [status, setStatus] = useState(searchParams.get("status") || "all");
  const [sort, setSort] = useState(searchParams.get("sort") || "newest");
  const [page, setPage] = useState(Number(searchParams.get("page") || 1));

  const [data, setData] = useState<ListTestsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const fetchList = useCallback(async () => {
    if (!sessionReady || !sessionId) return;
    setLoading(true);
    setError(null);
    try {
      const res = await listTests({ search, status, sort, page, limit: 15 });
      setData(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load test history");
    } finally {
      setLoading(false);
    }
  }, [sessionReady, sessionId, search, status, sort, page]);

  useEffect(() => {
    setData(null);
    if (sessionReady && sessionId) {
      fetchList();
    } else if (!sessionLoading) {
      setLoading(false);
    }
  }, [sessionReady, sessionId, sessionLoading, fetchList]);

  const handleDeleteTest = async (testId: string) => {
    if (deletingId) return;
    setDeletingId(testId);
    setError(null);
    try {
      await deleteTest(testId);
      await fetchList();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete test");
    } finally {
      setDeletingId(null);
    }
  };

  const applyFilterSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setPage(1);
    const next = new URLSearchParams();
    if (search.trim()) next.set("search", search.trim());
    if (status !== "all") next.set("status", status);
    if (sort !== "newest") next.set("sort", sort);
    setSearchParams(next);
  };

  const handleRetryTest = (t: TestRecord) => {
    navigate("/load-test", {
      state: {
        retryConfig: {
          test_name: t.test_name,
          url: t.url,
          method: t.method,
          requests: t.total_requests,
          concurrency: t.concurrency,
          timeout_ms: t.timeout_ms,
          headers: t.headers,
          body: t.body,
        },
      },
    });
  };

  return (
    <MainLayout>
      <div className="space-y-5 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-lg font-bold text-zinc-100">Test History & Results</h1>
            <p className="text-xs text-zinc-500">
              Search, filter, inspect detailed metrics, retry configurations, or open Gemini AI insights.
            </p>
          </div>
          <button
            type="button"
            onClick={() => navigate("/load-test")}
            className="rounded bg-[#F4793A] px-4 py-2 text-xs font-semibold text-white hover:bg-[#e5682e]"
          >
            + New Load Test
          </button>
        </div>

        <form
          onSubmit={applyFilterSubmit}
          className="flex flex-wrap items-center gap-3 rounded-lg border border-[#2a2a2a] bg-[#161616] p-3"
        >
          <div className="flex min-w-[220px] flex-1 items-center gap-2 rounded border border-[#2c2c2c] bg-[#121212] px-3 py-1.5">
            <Search className="h-3.5 w-3.5 text-zinc-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search by URL or test name…"
              className="w-full bg-transparent text-xs text-zinc-200 placeholder:text-zinc-600 focus:outline-none"
            />
          </div>

          <select
            value={status}
            onChange={(e) => {
              setStatus(e.target.value);
              setPage(1);
            }}
            className="h-8 rounded border border-[#2c2c2c] bg-[#121212] px-2.5 text-xs text-zinc-200 focus:outline-none"
          >
            <option value="all">All statuses</option>
            <option value="completed">Completed</option>
            <option value="running">Running</option>
            <option value="queued">Queued</option>
            <option value="failed">Failed</option>
            <option value="cancelled">Cancelled</option>
          </select>

          <select
            value={sort}
            onChange={(e) => {
              setSort(e.target.value);
              setPage(1);
            }}
            className="h-8 rounded border border-[#2c2c2c] bg-[#121212] px-2.5 text-xs text-zinc-200 focus:outline-none"
          >
            <option value="newest">Newest first</option>
            <option value="oldest">Oldest first</option>
            <option value="rps_desc">Highest RPS</option>
            <option value="latency_asc">Lowest Avg Latency</option>
          </select>

          <button
            type="submit"
            className="rounded border border-[#333] bg-[#222] px-3 py-1.5 text-xs text-zinc-200 hover:bg-[#2c2c2c]"
          >
            Apply
          </button>
        </form>

        {error && <ErrorState message={error} onRetry={fetchList} />}

        {loading && !data ? (
          <LoadingState message="Loading test history…" />
        ) : data && data.items.length === 0 ? (
          <EmptyState
            title="No matching tests found"
            description="Adjust your search or status filter, or launch a new load test."
          />
        ) : data ? (
          <div className="overflow-hidden rounded-lg border border-[#2a2a2a] bg-[#161616]">
            <div className="overflow-x-auto">
              <table className="w-full min-w-[860px] border-collapse text-left text-xs">
                <thead>
                  <tr className="border-b border-[#252525] bg-[#1c1c1c] text-[11px] uppercase tracking-wider text-zinc-500">
                    <th className="px-4 py-3">Test</th>
                    <th className="px-4 py-3">Target URL</th>
                    <th className="px-4 py-3 text-right">Requests</th>
                    <th className="px-4 py-3 text-right">RPS</th>
                    <th className="px-4 py-3 text-right">Avg</th>
                    <th className="px-4 py-3 text-right">P95</th>
                    <th className="px-4 py-3 text-right">Err %</th>
                    <th className="px-4 py-3">Status</th>
                    <th className="px-4 py-3 text-right">Actions</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[#222]">
                  {data.items.map((item) => (
                    <tr
                      key={item.test_id}
                      onClick={() => navigate(`/tests/${item.test_id}`)}
                      className="cursor-pointer transition hover:bg-[#1f1f1f]"
                    >
                      <td className="px-4 py-3">
                        <div className="font-semibold text-zinc-100">
                          {item.test_name || item.test_id.slice(0, 8)}
                        </div>
                        <div className="text-[10px] text-zinc-500">
                          {new Date(item.created_at).toLocaleString()}
                        </div>
                      </td>
                      <td className="max-w-[220px] truncate px-4 py-3 text-zinc-300" title={item.url}>
                        <span className="mr-1.5 rounded bg-[#252525] px-1.5 py-0.5 text-[10px] text-zinc-400">
                          {item.method}
                        </span>
                        {item.url}
                      </td>
                      <td className="px-4 py-3 text-right text-zinc-300">
                        {item.total_requests.toLocaleString()}
                      </td>
                      <td className="px-4 py-3 text-right text-zinc-200">
                        {item.result ? item.result.rps.toFixed(2) : "—"}
                      </td>
                      <td className="px-4 py-3 text-right text-zinc-300">
                        {item.result ? formatMs(item.result.average_latency_ms) : "—"}
                      </td>
                      <td className="px-4 py-3 text-right text-zinc-300">
                        {item.result ? formatMs(item.result.p95_latency_ms) : "—"}
                      </td>
                      <td className="px-4 py-3 text-right text-zinc-300">
                        {item.result ? `${item.result.error_rate.toFixed(1)}%` : "—"}
                      </td>
                      <td className="px-4 py-3">
                        <StatusBadge status={item.status} />
                      </td>
                      <td
                        className="px-4 py-3 text-right"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => handleRetryTest(item)}
                            title="Retry with this configuration"
                            className="rounded border border-[#333] p-1.5 text-zinc-400 hover:bg-[#252525] hover:text-zinc-100"
                          >
                            <RotateCcw className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => navigate(`/tests/${item.test_id}#ai`)}
                            title="Open AI Analysis"
                            className="rounded border border-[#333] p-1.5 text-[#F4793A] hover:bg-[#252525]"
                          >
                            <Sparkles className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => navigate(`/tests/${item.test_id}`)}
                            title="Open Details"
                            className="rounded border border-[#333] p-1.5 text-zinc-400 hover:bg-[#252525] hover:text-zinc-100"
                          >
                            <ExternalLink className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            disabled={deletingId === item.test_id}
                            onClick={() => handleDeleteTest(item.test_id)}
                            title="Delete Test"
                            className="rounded border border-[#333] p-1.5 text-zinc-500 hover:border-red-500/40 hover:bg-red-950/30 hover:text-red-400 disabled:opacity-40"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="flex items-center justify-between border-t border-[#252525] bg-[#191919] px-4 py-2.5 text-xs text-zinc-400">
              <span>
                Showing page {data.page} of {data.total_pages} ({data.total} total)
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  disabled={data.page <= 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                  className="inline-flex items-center gap-1 rounded border border-[#333] px-2.5 py-1 hover:bg-[#252525] disabled:opacity-40"
                >
                  <ChevronLeft className="h-3.5 w-3.5" /> Prev
                </button>
                <button
                  type="button"
                  disabled={data.page >= data.total_pages}
                  onClick={() => setPage((p) => p + 1)}
                  className="inline-flex items-center gap-1 rounded border border-[#333] px-2.5 py-1 hover:bg-[#252525] disabled:opacity-40"
                >
                  Next <ChevronRight className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          </div>
        ) : null}
      </div>
    </MainLayout>
  );
}
