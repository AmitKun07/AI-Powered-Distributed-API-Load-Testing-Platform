import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { ExternalLink, Layers, Play, Plus, Trash2 } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import { EmptyState, ErrorState, LoadingState, StatusBadge } from "@/components/ui/States";
import { useSession } from "@/contexts/useSession";
import {
  createBulkTest,
  deleteBulkTest,
  getPlatformConfig,
  listBulkTests,
} from "@/services/api";
import type {
  CreateTestRequest,
  HttpMethod,
  ListBulkTestsResponse,
  PlatformConfig,
} from "@/types/api";

type BulkDraftRow = {
  id: string;
  test_name: string;
  method: HttpMethod;
  url: string;
  requests: string;
  concurrency: string;
  timeout_ms: string;
};

const METHODS: HttpMethod[] = ["GET", "POST", "PUT", "PATCH", "DELETE"];

export default function BulkTestsPage() {
  const navigate = useNavigate();
  const { ready: sessionReady, initializing: sessionLoading, session } = useSession();
  const sessionId = session?.sessionId || null;

  const [config, setConfig] = useState<PlatformConfig | null>(null);
  const [suiteName, setSuiteName] = useState("");
  const [rows, setRows] = useState<BulkDraftRow[]>([
    {
      id: "row-1",
      test_name: "Health Endpoint",
      method: "GET",
      url: "https://httpbin.org/get",
      requests: "25",
      concurrency: "5",
      timeout_ms: "10000",
    },
    {
      id: "row-2",
      test_name: "JSON Status Endpoint",
      method: "GET",
      url: "https://httpbin.org/status/200",
      requests: "25",
      concurrency: "5",
      timeout_ms: "10000",
    },
  ]);

  const [history, setHistory] = useState<ListBulkTestsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [historyError, setHistoryError] = useState<string | null>(null);

  const loadHistory = useCallback(async () => {
    if (!sessionReady || !sessionId) return;
    setLoading(true);
    setHistoryError(null);
    try {
      const res = await listBulkTests({ page: 1, limit: 15 });
      setHistory(res);
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : "Failed to load bulk test history");
    } finally {
      setLoading(false);
    }
  }, [sessionReady, sessionId]);

  useEffect(() => {
    getPlatformConfig().then(setConfig).catch(() => {});
  }, []);

  useEffect(() => {
    setHistory(null);
    if (sessionReady && sessionId) {
      loadHistory();
    } else if (!sessionLoading) {
      setLoading(false);
    }
  }, [sessionReady, sessionId, sessionLoading, loadHistory]);

  const maxBulkItems = config?.anonymous_max_bulk_items ?? 5;

  const handleAddRow = () => {
    if (rows.length >= maxBulkItems) return;
    setRows((prev) => [
      ...prev,
      {
        id: `row-${Date.now()}`,
        test_name: `Target #${prev.length + 1}`,
        method: "GET",
        url: "https://httpbin.org/get",
        requests: "25",
        concurrency: "5",
        timeout_ms: "10000",
      },
    ]);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setFormError(null);

    if (rows.length === 0) {
      setFormError("Add at least one test item to run a bulk suite.");
      return;
    }

    const payloadTests: CreateTestRequest[] = [];
    for (let i = 0; i < rows.length; i++) {
      const r = rows[i];
      try {
        const parsed = new URL(r.url.trim());
        if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
          setFormError(`Row #${i + 1}: URL must start with http:// or https://`);
          return;
        }
      } catch {
        setFormError(`Row #${i + 1}: enter a valid URL`);
        return;
      }

      const reqCount = Number(r.requests);
      const conc = Number(r.concurrency);
      const toMs = Number(r.timeout_ms);
      if (!Number.isInteger(reqCount) || reqCount <= 0) {
        setFormError(`Row #${i + 1}: requests must be a positive integer`);
        return;
      }
      if (!Number.isInteger(conc) || conc <= 0) {
        setFormError(`Row #${i + 1}: concurrency must be a positive integer`);
        return;
      }
      payloadTests.push({
        test_name: r.test_name.trim() || undefined,
        method: r.method,
        url: r.url.trim(),
        requests: reqCount,
        concurrency: conc,
        timeout_ms: Number.isInteger(toMs) && toMs >= 100 ? toMs : 10000,
      });
    }

    setSubmitting(true);
    try {
      const created = await createBulkTest({
        name: suiteName.trim() || undefined,
        tests: payloadTests,
      });
      navigate(`/bulk-tests/${created.bulk_test_id}`);
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed to submit bulk test suite");
    } finally {
      setSubmitting(false);
    }
  };

  const handleDelete = async (bulkId: string) => {
    if (deletingId) return;
    setDeletingId(bulkId);
    try {
      await deleteBulkTest(bulkId);
      await loadHistory();
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : "Failed to delete bulk suite");
    } finally {
      setDeletingId(null);
    }
  };

  return (
    <MainLayout>
      <div className="space-y-6 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="flex items-center gap-2 text-lg font-bold text-zinc-100">
              <Layers className="h-4 w-4 text-[#F4793A]" /> Bulk Test Suites
            </h1>
            <p className="text-xs text-zinc-500">
              Launch multiple load test targets under your anonymous session and inspect child runs.
            </p>
          </div>
          {config && (
            <div className="rounded border border-[#2a2a2a] bg-[#161616] px-3 py-1.5 text-[11px] text-zinc-400">
              Max {maxBulkItems} items/suite · {config.anonymous_max_bulk_tests_per_hour ?? 3} suites/hr ·{" "}
              {config.max_requests} reqs & {config.max_concurrency} concurrency per child
            </div>
          )}
        </div>

        <form onSubmit={handleSubmit} className="space-y-4 rounded-lg border border-[#2a2a2a] bg-[#161616] p-5">
          {formError && <ErrorState title="Bulk Suite Error" message={formError} />}

          <div className="flex flex-wrap items-end justify-between gap-3">
            <label className="flex min-w-[260px] flex-1 flex-col gap-1.5 text-xs text-zinc-400">
              <span>Bulk Suite Name (optional)</span>
              <input
                value={suiteName}
                onChange={(e) => setSuiteName(e.target.value)}
                placeholder="e.g. Core API Regression Suite"
                className="h-9 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
              />
            </label>
            <button
              type="button"
              disabled={rows.length >= maxBulkItems}
              onClick={handleAddRow}
              className="inline-flex h-9 items-center gap-1.5 rounded border border-[#333] bg-[#202020] px-3 text-xs text-zinc-200 hover:bg-[#2a2a2a] disabled:opacity-40"
            >
              <Plus className="h-3.5 w-3.5" /> Add Target ({rows.length}/{maxBulkItems})
            </button>
          </div>

          <div className="space-y-2.5">
            {rows.map((r, idx) => (
              <div
                key={r.id}
                className="grid gap-2 rounded border border-[#252525] bg-[#121212] p-3 lg:grid-cols-12"
              >
                <input
                  value={r.test_name}
                  onChange={(e) =>
                    setRows((prev) =>
                      prev.map((item) => (item.id === r.id ? { ...item, test_name: e.target.value } : item))
                    )
                  }
                  placeholder={`Target #${idx + 1}`}
                  className="h-8 rounded border border-[#2b2b2b] bg-[#181818] px-2.5 text-xs text-zinc-200 lg:col-span-3"
                />
                <div className="flex gap-2 lg:col-span-5">
                  <select
                    value={r.method}
                    onChange={(e) =>
                      setRows((prev) =>
                        prev.map((item) =>
                          item.id === r.id ? { ...item, method: e.target.value as HttpMethod } : item
                        )
                      )
                    }
                    className="h-8 rounded border border-[#2b2b2b] bg-[#1f1f1f] px-2 text-xs font-bold text-[#F4793A]"
                  >
                    {METHODS.map((m) => (
                      <option key={m} value={m}>
                        {m}
                      </option>
                    ))}
                  </select>
                  <input
                    value={r.url}
                    onChange={(e) =>
                      setRows((prev) =>
                        prev.map((item) => (item.id === r.id ? { ...item, url: e.target.value } : item))
                      )
                    }
                    placeholder="https://api.example.com/health"
                    className="h-8 min-w-0 flex-1 rounded border border-[#2b2b2b] bg-[#181818] px-2.5 text-xs text-zinc-100"
                  />
                </div>
                <input
                  type="number"
                  min={1}
                  max={config?.max_requests ?? 1000}
                  value={r.requests}
                  onChange={(e) =>
                    setRows((prev) =>
                      prev.map((item) => (item.id === r.id ? { ...item, requests: e.target.value } : item))
                    )
                  }
                  title="Total requests"
                  placeholder="Reqs"
                  className="h-8 rounded border border-[#2b2b2b] bg-[#181818] px-2 text-xs text-zinc-200 lg:col-span-1"
                />
                <input
                  type="number"
                  min={1}
                  max={config?.max_concurrency ?? 10}
                  value={r.concurrency}
                  onChange={(e) =>
                    setRows((prev) =>
                      prev.map((item) => (item.id === r.id ? { ...item, concurrency: e.target.value } : item))
                    )
                  }
                  title="Concurrency"
                  placeholder="Conc"
                  className="h-8 rounded border border-[#2b2b2b] bg-[#181818] px-2 text-xs text-zinc-200 lg:col-span-1"
                />
                <div className="flex items-center justify-end gap-2 lg:col-span-2">
                  <input
                    type="number"
                    min={100}
                    max={config?.max_timeout_ms ?? 60000}
                    value={r.timeout_ms}
                    onChange={(e) =>
                      setRows((prev) =>
                        prev.map((item) => (item.id === r.id ? { ...item, timeout_ms: e.target.value } : item))
                      )
                    }
                    title="Timeout (ms)"
                    className="h-8 w-full rounded border border-[#2b2b2b] bg-[#181818] px-2 text-xs text-zinc-200"
                  />
                  <button
                    type="button"
                    disabled={rows.length <= 1}
                    onClick={() => setRows((prev) => prev.filter((item) => item.id !== r.id))}
                    className="rounded p-1.5 text-zinc-500 hover:text-red-400 disabled:opacity-30"
                    aria-label="Remove target"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            ))}
          </div>

          <div className="flex justify-end">
            <button
              type="submit"
              disabled={submitting || !sessionReady}
              className="inline-flex items-center gap-2 rounded bg-[#F4793A] px-5 py-2 text-xs font-bold text-white hover:bg-[#e5682e] disabled:opacity-50"
            >
              <Play className="h-3.5 w-3.5" />
              {submitting ? "Queueing Bulk Suite…" : !sessionReady ? "Initializing Session…" : "Run Bulk Suite"}
            </button>
          </div>
        </form>

        <section className="space-y-3">
          <h2 className="text-sm font-bold text-zinc-100">Session Bulk Suite History</h2>
          {historyError && <ErrorState message={historyError} onRetry={loadHistory} />}

          {(loading || sessionLoading) && !history ? (
            <LoadingState message="Loading bulk test suites…" />
          ) : history && history.items.length === 0 ? (
            <EmptyState
              title="No bulk suites yet"
              description="Run a batch above to execute multiple targets together under this anonymous session."
            />
          ) : history ? (
            <div className="overflow-hidden rounded-lg border border-[#2a2a2a] bg-[#161616]">
              <div className="overflow-x-auto">
                <table className="w-full min-w-[700px] border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b border-[#252525] bg-[#1c1c1c] text-[11px] uppercase tracking-wider text-zinc-500">
                      <th className="px-4 py-3">Suite Name</th>
                      <th className="px-4 py-3">Status</th>
                      <th className="px-4 py-3 text-right">Targets</th>
                      <th className="px-4 py-3 text-right">Completed</th>
                      <th className="px-4 py-3 text-right">Failed</th>
                      <th className="px-4 py-3">Created</th>
                      <th className="px-4 py-3 text-right">Actions</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[#222]">
                    {history.items.map((item) => (
                      <tr
                        key={item.bulk_test_id}
                        onClick={() => navigate(`/bulk-tests/${item.bulk_test_id}`)}
                        className="cursor-pointer hover:bg-[#1f1f1f]"
                      >
                        <td className="px-4 py-3 font-semibold text-zinc-100">
                          {item.name || item.bulk_test_id.slice(0, 8)}
                        </td>
                        <td className="px-4 py-3">
                          <StatusBadge status={item.status === "partial" ? "failed" : item.status} />
                          {item.status === "partial" && (
                            <span className="ml-1.5 text-[10px] text-amber-400">partial</span>
                          )}
                        </td>
                        <td className="px-4 py-3 text-right text-zinc-300">{item.total_items}</td>
                        <td className="px-4 py-3 text-right text-emerald-400">{item.completed_items}</td>
                        <td className="px-4 py-3 text-right text-red-400">{item.failed_items}</td>
                        <td className="px-4 py-3 text-[11px] text-zinc-500">
                          {new Date(item.created_at).toLocaleString()}
                        </td>
                        <td
                          className="px-4 py-3 text-right"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <div className="inline-flex items-center gap-1.5">
                            <button
                              type="button"
                              onClick={() => navigate(`/bulk-tests/${item.bulk_test_id}`)}
                              className="rounded border border-[#333] p-1.5 text-zinc-400 hover:bg-[#252525] hover:text-zinc-100"
                              title="Open Bulk Suite"
                            >
                              <ExternalLink className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              disabled={deletingId === item.bulk_test_id}
                              onClick={() => handleDelete(item.bulk_test_id)}
                              className="rounded border border-[#333] p-1.5 text-zinc-500 hover:border-red-500/40 hover:text-red-400 disabled:opacity-40"
                              title="Delete Bulk Suite"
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
            </div>
          ) : null}
        </section>
      </div>
    </MainLayout>
  );
}
