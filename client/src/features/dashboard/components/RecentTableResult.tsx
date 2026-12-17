import { useNavigate } from "react-router-dom";
import { Info } from "lucide-react";
import { EmptyState, StatusBadge } from "@/components/ui/States";
import { formatMs } from "@/lib/utils";
import type { TestRecord } from "@/types/api";

export default function RecentTestResults({ results }: { results: TestRecord[] }) {
  const navigate = useNavigate();

  if (results.length === 0) {
    return (
      <EmptyState
        title="No load tests recorded yet"
        description="Submit a load test to see live execution status, latency percentiles, throughput, and AI insights."
        action={
          <button
            type="button"
            onClick={() => navigate("/load-test")}
            className="rounded bg-[#F4793A] px-4 py-2 text-xs font-semibold text-white hover:bg-[#e5682e]"
          >
            Create First Load Test
          </button>
        }
      />
    );
  }

  return (
    <div className="overflow-hidden rounded-lg border border-[#2a2a2a] bg-[#161616] font-mono text-zinc-200">
      <div className="flex items-center justify-between border-b border-[#252525] bg-[#1c1c1c] px-4 py-3">
        <h2 className="text-xs font-bold uppercase tracking-wide text-zinc-200">
          Recent Test Executions
        </h2>
        <button
          type="button"
          onClick={() => navigate("/results")}
          className="text-xs text-[#F4793A] hover:underline"
        >
          View all →
        </button>
      </div>

      <div className="overflow-x-auto">
        <table className="w-full min-w-[780px] border-collapse text-left text-xs">
          <thead>
            <tr className="border-b border-[#252525] bg-[#181818] text-[11px] uppercase tracking-wider text-zinc-500">
              <th className="px-4 py-2.5">Test</th>
              <th className="px-4 py-2.5">URL</th>
              <th className="px-4 py-2.5 text-right">RPS</th>
              <th className="px-4 py-2.5 text-right">Avg Latency</th>
              <th className="px-4 py-2.5 text-right">P95 Latency</th>
              <th className="px-4 py-2.5">Status</th>
              <th className="px-4 py-2.5">Created</th>
              <th className="px-4 py-2.5 text-right">Details</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[#222]">
            {results.map((r) => (
              <tr
                key={r.test_id}
                onClick={() => navigate(`/tests/${r.test_id}`)}
                className="cursor-pointer transition hover:bg-[#1f1f1f]"
              >
                <td className="px-4 py-3">
                  <div className="font-medium text-zinc-100">
                    {r.test_name || r.test_id.slice(0, 8)}
                  </div>
                  <div className="text-[10px] text-zinc-500">{r.method} · {r.total_requests} reqs</div>
                </td>
                <td className="max-w-[240px] truncate px-4 py-3 text-zinc-300" title={r.url}>
                  {r.url}
                </td>
                <td className="px-4 py-3 text-right text-zinc-200">
                  {r.result ? r.result.rps.toFixed(2) : "—"}
                </td>
                <td className="px-4 py-3 text-right text-zinc-300">
                  {r.result ? formatMs(r.result.average_latency_ms) : "—"}
                </td>
                <td className="px-4 py-3 text-right text-zinc-300">
                  {r.result ? formatMs(r.result.p95_latency_ms) : "—"}
                </td>
                <td className="px-4 py-3">
                  <StatusBadge status={r.status} />
                </td>
                <td className="px-4 py-3 text-[11px] text-zinc-500">
                  {new Date(r.created_at).toLocaleString()}
                </td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      navigate(`/tests/${r.test_id}`);
                    }}
                    title="View Test Details"
                    className="inline-flex items-center justify-center rounded border border-[#333] p-1.5 text-zinc-400 hover:bg-[#252525] hover:text-zinc-100"
                  >
                    <Info className="h-3.5 w-3.5" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
