type Props = {
  insight: string | null;
  loading: boolean;
  error: string | null;
  onAnalyze: () => void;
  analyzeDisabled?: boolean;
};

export default function AIInsightPanel({ insight, loading, error, onAnalyze, analyzeDisabled = false }: Props) {
  return (
    <section className="rounded border border-[#2d2d2d] bg-[#1c1c1c] p-4">
      <div className="mb-3 flex items-center justify-between gap-3">
        <h3 className="text-xs font-semibold text-zinc-300">AI insights</h3>
        <button type="button" disabled={analyzeDisabled || loading} onClick={onAnalyze} className="rounded border border-[#3a3a3a] px-2.5 py-1 text-xs text-zinc-300 hover:bg-[#2d2d2d] disabled:opacity-50">{loading ? "Analyzing…" : "Analyze"}</button>
      </div>
      {error && <p role="alert" className="text-xs text-red-400">{error}</p>}
      {!error && <p className="whitespace-pre-wrap text-xs leading-5 text-zinc-400">{insight || "Choose a result and run an analysis to see recommendations."}</p>}
    </section>
  );
}
