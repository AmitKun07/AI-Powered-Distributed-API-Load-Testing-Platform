import { formatMs } from "@/lib/utils";
import type { TestResultRecord } from "@/types/api";

export default function MetricsList({ result }: { result: TestResultRecord | null }) {
  if (!result) {
    return (
      <section className="rounded-lg border border-[#2a2a2a] bg-[#181818] p-5">
        <h3 className="mb-2 text-sm font-semibold text-zinc-200">Metrics</h3>
        <p className="text-xs text-zinc-500">Select or wait for a completed test to view metrics.</p>
      </section>
    );
  }

  const rows: [string, string][] = [
    ["Total requests", result.total_requests.toLocaleString()],
    ["Successful requests", result.successful_requests.toLocaleString()],
    ["Failed requests", result.failed_requests.toLocaleString()],
    ["Requests per second (RPS)", `${result.rps.toFixed(2)} req/s`],
    ["Error rate", `${result.error_rate.toFixed(2)}%`],
    ["Test duration", formatMs(result.duration_ms)],
    ["Average latency", formatMs(result.average_latency_ms)],
    ["Minimum latency", formatMs(result.min_latency_ms)],
    ["P50 (Median) latency", formatMs(result.p50_latency_ms)],
    ["P90 latency", formatMs(result.p90_latency_ms)],
    ["P95 latency", formatMs(result.p95_latency_ms)],
    ["P99 latency", formatMs(result.p99_latency_ms)],
    ["Maximum latency", formatMs(result.max_latency_ms)],
  ];

  const tailRatio =
    result.p50_latency_ms > 0 ? result.p95_latency_ms / result.p50_latency_ms : 0;

  let interpretation = "Healthy baseline with consistent response times.";
  if (result.error_rate > 10) {
    interpretation = `High error rate (${result.error_rate.toFixed(1)}%) detected — check upstream capacity, timeouts, or rate limits.`;
  } else if (tailRatio > 3) {
    interpretation = `Noticeable tail latency spread (P95 is ${tailRatio.toFixed(1)}x median) — suggests queueing, GC pauses, or lock contention under load.`;
  } else if (result.error_rate > 0) {
    interpretation = `Low-to-moderate errors (${result.error_rate.toFixed(1)}%) with stable median latency.`;
  }

  return (
    <section className="rounded-lg border border-[#2a2a2a] bg-[#181818] p-5">
      <h3 className="mb-3 text-sm font-semibold text-zinc-100">Performance Metrics</h3>
      <dl className="divide-y divide-[#242424]">
        {rows.map(([label, value]) => (
          <div key={label} className="flex items-center justify-between gap-3 py-2 text-xs">
            <dt className="text-zinc-400">{label}</dt>
            <dd className="font-mono font-medium text-zinc-100">{value}</dd>
          </div>
        ))}
      </dl>
      <div className="mt-4 rounded border border-[#262626] bg-[#141414] p-3 text-xs text-zinc-300">
        <span className="font-semibold text-[#F4793A]">Interpretation: </span>
        {interpretation}
      </div>
    </section>
  );
}
