import type { TestResult } from "@/services/api";

export default function MetricsList({ result }: { result: TestResult | null }) {
  const metrics = result ? [
    ["Successful requests", result.total_requests.toLocaleString()],
    ["Average latency", `${(result.avg_latency * 1000).toFixed(2)} ms`],
    ["P95 latency", `${(result.p95_latency * 1000).toFixed(2)} ms`],
    ["Requests per second", result.rps.toFixed(2)],
  ] : [];

  return (
    <section className="rounded border border-[#2d2d2d] bg-[#1c1c1c] p-4">
      <h3 className="mb-3 text-xs font-semibold text-zinc-300">Metrics</h3>
      {result ? <dl className="space-y-2">{metrics.map(([label, value]) => <div key={label} className="flex justify-between gap-3 text-xs"><dt className="text-zinc-500">{label}</dt><dd className="text-zinc-200">{value}</dd></div>)}</dl> : <p className="text-xs text-zinc-500">Select a result to view its metrics.</p>}
    </section>
  );
}
