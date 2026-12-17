import { Sparkles, RefreshCw, AlertTriangle, CheckCircle2, FlaskConical } from "lucide-react";
import type { AIAnalysisResponse } from "@/types/api";

type Props = {
  analysis: AIAnalysisResponse | null;
  loading: boolean;
  error: string | null;
  onAnalyze: (force?: boolean) => void;
  analyzeDisabled?: boolean;
};

const RATING_STYLE: Record<string, string> = {
  excellent: "border-emerald-500/30 bg-emerald-500/10 text-emerald-300",
  good: "border-teal-500/30 bg-teal-500/10 text-teal-300",
  fair: "border-amber-500/30 bg-amber-500/10 text-amber-300",
  poor: "border-orange-500/30 bg-orange-500/10 text-orange-300",
  critical: "border-red-500/30 bg-red-500/10 text-red-300",
};

export default function AIInsightPanel({
  analysis,
  loading,
  error,
  onAnalyze,
  analyzeDisabled = false,
}: Props) {
  return (
    <section className="rounded-lg border border-[#2a2a2a] bg-[#181818] p-5">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <Sparkles className="h-4 w-4 text-[#F4793A]" />
          <h3 className="text-sm font-semibold text-zinc-100">Gemini AI Performance Insights</h3>
          {analysis?.cached && (
            <span className="rounded border border-zinc-700 bg-zinc-800/80 px-2 py-0.5 text-[10px] text-zinc-400">
              Cached
            </span>
          )}
          {analysis?.model_used && (
            <span className="rounded border border-[#2e2e2e] bg-[#1f1f1f] px-2 py-0.5 font-mono text-[10px] text-zinc-400">
              {analysis.model_used}
            </span>
          )}
        </div>

        <div className="flex items-center gap-2">
          {analysis && (
            <button
              type="button"
              disabled={analyzeDisabled || loading}
              onClick={() => onAnalyze(true)}
              className="inline-flex items-center gap-1.5 rounded border border-[#333] bg-[#222] px-2.5 py-1.5 text-xs text-zinc-300 hover:bg-[#2a2a2a] disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
              Re-analyze
            </button>
          )}
          {!analysis && (
            <button
              type="button"
              disabled={analyzeDisabled || loading}
              onClick={() => onAnalyze(false)}
              className="inline-flex items-center gap-1.5 rounded bg-[#F4793A] px-3 py-1.5 text-xs font-semibold text-white hover:bg-[#e5682e] disabled:cursor-not-allowed disabled:opacity-50"
            >
              <Sparkles className="h-3.5 w-3.5" />
              {loading ? "Analyzing…" : "Run AI Analysis"}
            </button>
          )}
        </div>
      </div>

      {error && (
        <div role="alert" className="mb-3 flex items-start justify-between gap-3 rounded border border-red-500/30 bg-red-950/20 p-3 text-xs text-red-300">
          <div className="flex items-start gap-2">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-red-400" />
            <span>{error}</span>
          </div>
          <button
            type="button"
            disabled={analyzeDisabled || loading}
            onClick={() => onAnalyze(true)}
            className="shrink-0 rounded border border-red-500/40 px-2.5 py-1 text-[11px] hover:bg-red-900/40"
          >
            Retry
          </button>
        </div>
      )}

      {loading && !analysis && (
        <p className="py-6 text-center text-xs text-zinc-400">
          Sending structured metrics to Gemini and generating performance analysis…
        </p>
      )}

      {!loading && !error && !analysis && (
        <p className="py-4 text-xs text-zinc-500">
          {analyzeDisabled
            ? "AI insights are available once the load test completes."
            : "Click Run AI Analysis to generate bottleneck hypotheses and optimization recommendations using Gemini."}
        </p>
      )}

      {analysis && (
        <div className="space-y-4 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <span
              className={`rounded-full border px-2.5 py-0.5 text-[11px] font-semibold uppercase ${
                RATING_STYLE[analysis.performance_rating] || "border-zinc-700 text-zinc-300"
              }`}
            >
              Rating: {analysis.performance_rating}
            </span>
            {analysis.priority_level && (
              <span className="rounded-full border border-[#333] bg-[#222] px-2.5 py-0.5 text-[11px] text-zinc-300">
                Priority: {analysis.priority_level}
              </span>
            )}
            {analysis.fallback_used && (
              <span className="rounded border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[10px] text-amber-300">
                Fallback model used
              </span>
            )}
          </div>

          <div className="rounded border border-[#262626] bg-[#141414] p-3.5">
            <div className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-zinc-500">
              Executive Summary
            </div>
            <p className="leading-relaxed text-zinc-200">{analysis.summary}</p>
          </div>

          <div className="grid gap-3 md:grid-cols-2">
            {analysis.latency_analysis && (
              <div className="rounded border border-[#262626] bg-[#141414] p-3">
                <div className="mb-1 font-semibold text-zinc-300">Latency Analysis</div>
                <p className="leading-relaxed text-zinc-400">{analysis.latency_analysis}</p>
              </div>
            )}
            {analysis.tail_latency_analysis && (
              <div className="rounded border border-[#262626] bg-[#141414] p-3">
                <div className="mb-1 font-semibold text-zinc-300">P95 / P99 Tail Latency</div>
                <p className="leading-relaxed text-zinc-400">{analysis.tail_latency_analysis}</p>
              </div>
            )}
            {analysis.throughput_analysis && (
              <div className="rounded border border-[#262626] bg-[#141414] p-3">
                <div className="mb-1 font-semibold text-zinc-300">Throughput Analysis</div>
                <p className="leading-relaxed text-zinc-400">{analysis.throughput_analysis}</p>
              </div>
            )}
            {analysis.error_analysis && (
              <div className="rounded border border-[#262626] bg-[#141414] p-3">
                <div className="mb-1 font-semibold text-zinc-300">Error Analysis</div>
                <p className="leading-relaxed text-zinc-400">{analysis.error_analysis}</p>
              </div>
            )}
          </div>

          {analysis.findings?.length > 0 && (
            <div>
              <h4 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-zinc-500">
                Findings
              </h4>
              <ul className="space-y-1.5">
                {analysis.findings.map((f, idx) => (
                  <li key={idx} className="flex items-start gap-2 rounded border border-[#242424] bg-[#141414] px-3 py-2">
                    <span className="rounded bg-[#252525] px-1.5 py-0.5 font-mono text-[10px] uppercase text-zinc-300">
                      {f.severity || "info"}
                    </span>
                    <span className="text-zinc-300">{f.detail}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {analysis.bottleneck_hypotheses?.length > 0 && (
            <div>
              <h4 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-zinc-500">
                Bottleneck Hypotheses
              </h4>
              <ul className="list-disc space-y-1 pl-5 text-zinc-300">
                {analysis.bottleneck_hypotheses.map((h, idx) => (
                  <li key={idx}>{h}</li>
                ))}
              </ul>
            </div>
          )}

          {analysis.recommendations?.length > 0 && (
            <div>
              <h4 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-zinc-500">
                Recommended Optimizations
              </h4>
              <div className="space-y-2">
                {analysis.recommendations.map((rec, idx) => (
                  <div key={idx} className="flex items-start gap-2.5 rounded border border-[#242424] bg-[#141414] p-3">
                    <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-400" />
                    <div>
                      <div className="font-medium text-zinc-200">
                        <span className="mr-2 rounded bg-[#252525] px-1.5 py-0.5 text-[10px] uppercase text-[#F4793A]">
                          {rec.priority}
                        </span>
                        {rec.action}
                      </div>
                      {rec.expected_impact && (
                        <p className="mt-1 text-zinc-400">Impact: {rec.expected_impact}</p>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {analysis.next_experiments?.length > 0 && (
            <div>
              <h4 className="mb-2 flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-zinc-500">
                <FlaskConical className="h-3.5 w-3.5" />
                Suggested Next Experiments
              </h4>
              <ul className="list-disc space-y-1 pl-5 text-zinc-300">
                {analysis.next_experiments.map((exp, idx) => (
                  <li key={idx}>{exp}</li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
