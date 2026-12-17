import { EmptyState } from "@/components/ui/States";
import type { SummaryPoint } from "@/types/api";

function LineChart({
  title,
  subtitle,
  points,
  series,
  unit,
}: {
  title: string;
  subtitle: string;
  points: SummaryPoint[];
  series: { label: string; color: string; accessor: (p: SummaryPoint) => number }[];
  unit: string;
}) {
  const width = 460;
  const height = 180;
  const padL = 44;
  const padR = 14;
  const padT = 16;
  const padB = 26;
  const plotW = width - padL - padR;
  const plotH = height - padT - padB;

  const allVals = points.flatMap((p) => series.map((s) => s.accessor(p)));
  const maxVal = Math.max(...allVals, 1);

  const xFor = (idx: number) =>
    points.length === 1 ? padL + plotW / 2 : padL + (idx / (points.length - 1)) * plotW;
  const yFor = (val: number) => padT + plotH - (val / maxVal) * plotH;

  return (
    <div className="rounded-lg border border-[#2a2a2a] bg-[#161616] p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-xs font-semibold text-zinc-100">{title}</h3>
          <p className="text-[11px] text-zinc-500">{subtitle}</p>
        </div>
        <div className="flex items-center gap-3 text-[11px]">
          {series.map((s) => (
            <span key={s.label} className="inline-flex items-center gap-1.5 text-zinc-300">
              <span className="h-2 w-2 rounded-full" style={{ backgroundColor: s.color }} />
              {s.label}
            </span>
          ))}
        </div>
      </div>

      <svg viewBox={`0 0 ${width} ${height}`} className="w-full overflow-visible">
        {[0, 0.5, 1].map((frac) => {
          const y = padT + plotH * (1 - frac);
          const v = (maxVal * frac).toFixed(maxVal >= 10 ? 0 : 1);
          return (
            <g key={frac}>
              <line x1={padL} y1={y} x2={width - padR} y2={y} stroke="#262626" strokeDasharray="3 3" />
              <text x={padL - 6} y={y + 3} textAnchor="end" fontSize="9" fill="#71717a">
                {v}
                {unit}
              </text>
            </g>
          );
        })}

        {series.map((s) => {
          const path = points
            .map((p, idx) => `${idx === 0 ? "M" : "L"} ${xFor(idx).toFixed(1)} ${yFor(s.accessor(p)).toFixed(1)}`)
            .join(" ");
          return (
            <g key={s.label}>
              {points.length > 1 && (
                <path d={path} fill="none" stroke={s.color} strokeWidth="2" strokeLinecap="round" />
              )}
              {points.map((p, idx) => (
                <circle
                  key={p.test_id}
                  cx={xFor(idx)}
                  cy={yFor(s.accessor(p))}
                  r="3"
                  fill={s.color}
                >
                  <title>{`${p.test_name || p.url}: ${s.accessor(p).toFixed(2)}${unit}`}</title>
                </circle>
              ))}
            </g>
          );
        })}
      </svg>
    </div>
  );
}

function SuccessFailChart({ points }: { points: SummaryPoint[] }) {
  const recent = points.slice(-10);
  return (
    <div className="rounded-lg border border-[#2a2a2a] bg-[#161616] p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-xs font-semibold text-zinc-100">Successful vs Failed Requests</h3>
          <p className="text-[11px] text-zinc-500">Last {recent.length} completed runs</p>
        </div>
        <div className="flex items-center gap-3 text-[11px]">
          <span className="inline-flex items-center gap-1.5 text-zinc-300">
            <span className="h-2 w-2 rounded-full bg-emerald-400" />
            Successful
          </span>
          <span className="inline-flex items-center gap-1.5 text-zinc-300">
            <span className="h-2 w-2 rounded-full bg-red-400" />
            Failed
          </span>
        </div>
      </div>

      <div className="space-y-2.5">
        {recent.map((p) => {
          const total = Math.max(p.successful_requests + p.failed_requests, 1);
          const okPct = (p.successful_requests / total) * 100;
          const failPct = (p.failed_requests / total) * 100;
          return (
            <div key={p.test_id} className="space-y-1 text-[11px]">
              <div className="flex justify-between gap-2 text-zinc-400">
                <span className="truncate">{p.test_name || p.url}</span>
                <span className="shrink-0 font-mono text-zinc-300">
                  {p.successful_requests}/{total} ok
                </span>
              </div>
              <div className="flex h-2 w-full overflow-hidden rounded bg-[#242424]">
                <div className="bg-emerald-500" style={{ width: `${okPct}%` }} />
                <div className="bg-red-500" style={{ width: `${failPct}%` }} />
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

export default function DashboardCharts({ points }: { points: SummaryPoint[] }) {
  if (!points || points.length === 0) {
    return (
      <EmptyState
        title="No performance chart data yet"
        description="Charts for RPS, average latency, P95 latency, and request success ratios populate automatically after your first completed load test."
      />
    );
  }

  return (
    <div className="grid gap-4 lg:grid-cols-3">
      <LineChart
        title="Throughput (RPS) Over Time"
        subtitle="Requests per second across recent runs"
        points={points}
        unit=""
        series={[{ label: "RPS", color: "#F4793A", accessor: (p) => p.rps }]}
      />
      <LineChart
        title="Latency Over Time (ms)"
        subtitle="Average vs P95 response time"
        points={points}
        unit="ms"
        series={[
          { label: "Avg", color: "#38bdf8", accessor: (p) => p.average_latency_ms },
          { label: "P95", color: "#f59e0b", accessor: (p) => p.p95_latency_ms },
        ]}
      />
      <SuccessFailChart points={points} />
    </div>
  );
}
