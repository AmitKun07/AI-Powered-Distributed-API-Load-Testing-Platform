import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { Plus, Send, ShieldCheck, Trash2, Zap } from "lucide-react";
import MainLayout from "@/components/layout/MainLayout";
import { ErrorState } from "@/components/ui/States";
import { formatMs } from "@/lib/utils";
import { executeWorkspaceRequest } from "@/services/api";
import type { HttpMethod, WorkspaceResponsePayload } from "@/types/api";

type HeaderRow = { id: string; key: string; value: string; enabled: boolean };
const METHODS: HttpMethod[] = ["GET", "POST", "PUT", "PATCH", "DELETE"];

export default function Requests() {
  const navigate = useNavigate();
  const [method, setMethod] = useState<HttpMethod>("GET");
  const [url, setUrl] = useState("https://httpbin.org/get");
  const [timeoutMs, setTimeoutMs] = useState("10000");
  const [headers, setHeaders] = useState<HeaderRow[]>([
    { id: "1", key: "Accept", value: "application/json", enabled: true },
  ]);
  const [body, setBody] = useState("");
  const [reqTab, setReqTab] = useState<"headers" | "body">("headers");
  const [resTab, setResTab] = useState<"body" | "headers">("body");

  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [response, setResponse] = useState<WorkspaceResponsePayload | null>(null);

  const buildHeaderMap = () => {
    const out: Record<string, string> = {};
    for (const h of headers) {
      if (h.enabled && h.key.trim()) {
        out[h.key.trim()] = h.value;
      }
    }
    return out;
  };

  const handleSend = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    setLoading(true);
    try {
      const res = await executeWorkspaceRequest({
        method,
        url: url.trim(),
        headers: buildHeaderMap(),
        body: method !== "GET" ? body : "",
        timeout_ms: Number(timeoutMs) || 10000,
      });
      setResponse(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed executing request");
    } finally {
      setLoading(false);
    }
  };

  const formatJsonBody = () => {
    try {
      setBody(JSON.stringify(JSON.parse(body), null, 2));
      setError(null);
    } catch {
      setError("Request body is not valid JSON");
    }
  };

  const prettyResponseBody = (raw: string) => {
    try {
      return JSON.stringify(JSON.parse(raw), null, 2);
    } catch {
      return raw;
    }
  };

  return (
    <MainLayout>
      <div className="space-y-5 font-mono">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-lg font-bold text-zinc-100">API Request Workspace</h1>
              <span className="inline-flex items-center gap-1 rounded-full border border-sky-500/30 bg-sky-500/10 px-2.5 py-0.5 text-[10px] font-semibold text-sky-300">
                <ShieldCheck className="h-3 w-3" /> Single Request (Not Load Test)
              </span>
            </div>
            <p className="mt-0.5 text-xs text-zinc-500">
              Inspect a single API endpoint safely through the Gateway SSRF-validated proxy before running a load test.
            </p>
          </div>
          <button
            type="button"
            onClick={() =>
              navigate("/load-test", {
                state: {
                  retryConfig: {
                    url,
                    method,
                    headers: buildHeaderMap(),
                    body: method !== "GET" ? body : "",
                    timeout_ms: Number(timeoutMs) || 10000,
                    requests: 100,
                    concurrency: 10,
                  },
                },
              })
            }
            className="inline-flex items-center gap-1.5 rounded border border-[#F4793A]/50 bg-[#221a16] px-3 py-1.5 text-xs font-semibold text-[#F4793A] hover:bg-[#2d211b]"
          >
            <Zap className="h-3.5 w-3.5" /> Promote to Load Test
          </button>
        </div>

        <form onSubmit={handleSend} className="space-y-4 rounded-lg border border-[#2a2a2a] bg-[#161616] p-4">
          <div className="flex flex-wrap gap-2">
            <select
              value={method}
              onChange={(e) => setMethod(e.target.value as HttpMethod)}
              className="h-9 rounded border border-[#303030] bg-[#1e1e1e] px-3 text-xs font-bold text-[#F4793A] focus:outline-none"
            >
              {METHODS.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
            <input
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://api.example.com/v1/resource"
              className="h-9 min-w-[220px] flex-1 rounded border border-[#303030] bg-[#121212] px-3 text-xs text-zinc-100 focus:border-[#F4793A] focus:outline-none"
            />
            <input
              type="number"
              min={100}
              max={60000}
              value={timeoutMs}
              onChange={(e) => setTimeoutMs(e.target.value)}
              title="Timeout (ms)"
              className="h-9 w-28 rounded border border-[#303030] bg-[#121212] px-2.5 text-xs text-zinc-200 focus:outline-none"
            />
            <button
              type="submit"
              disabled={loading}
              className="inline-flex h-9 items-center gap-1.5 rounded bg-[#3B82F6] px-5 text-xs font-semibold text-white hover:bg-[#2563EB] disabled:opacity-50"
            >
              <Send className="h-3.5 w-3.5" />
              {loading ? "Sending…" : "Send Request"}
            </button>
          </div>

          <div className="flex items-center gap-4 border-b border-[#252525] text-xs">
            <button
              type="button"
              onClick={() => setReqTab("headers")}
              className={`border-b-2 pb-2 ${
                reqTab === "headers" ? "border-[#F4793A] text-zinc-100" : "border-transparent text-zinc-500"
              }`}
            >
              Headers ({headers.filter((h) => h.enabled && h.key.trim()).length})
            </button>
            <button
              type="button"
              onClick={() => setReqTab("body")}
              className={`border-b-2 pb-2 ${
                reqTab === "body" ? "border-[#F4793A] text-zinc-100" : "border-transparent text-zinc-500"
              }`}
            >
              JSON Body
            </button>
          </div>

          {reqTab === "headers" ? (
            <div className="space-y-2">
              {headers.map((h) => (
                <div key={h.id} className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={h.enabled}
                    onChange={(e) =>
                      setHeaders((prev) =>
                        prev.map((row) => (row.id === h.id ? { ...row, enabled: e.target.checked } : row))
                      )
                    }
                    className="accent-[#F4793A]"
                  />
                  <input
                    value={h.key}
                    onChange={(e) =>
                      setHeaders((prev) =>
                        prev.map((row) => (row.id === h.id ? { ...row, key: e.target.value } : row))
                      )
                    }
                    placeholder="Key"
                    className="h-8 flex-1 rounded border border-[#2a2a2a] bg-[#121212] px-2.5 text-xs text-zinc-200 focus:outline-none"
                  />
                  <input
                    value={h.value}
                    onChange={(e) =>
                      setHeaders((prev) =>
                        prev.map((row) => (row.id === h.id ? { ...row, value: e.target.value } : row))
                      )
                    }
                    placeholder="Value"
                    className="h-8 flex-1 rounded border border-[#2a2a2a] bg-[#121212] px-2.5 text-xs text-zinc-200 focus:outline-none"
                  />
                  <button
                    type="button"
                    onClick={() => setHeaders((prev) => prev.filter((row) => row.id !== h.id))}
                    className="p-1 text-zinc-500 hover:text-red-400"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
              <button
                type="button"
                onClick={() =>
                  setHeaders((prev) => [...prev, { id: String(Date.now()), key: "", value: "", enabled: true }])
                }
                className="inline-flex items-center gap-1 rounded border border-[#333] px-2.5 py-1 text-[11px] text-zinc-300 hover:bg-[#222]"
              >
                <Plus className="h-3 w-3" /> Add Header
              </button>
            </div>
          ) : (
            <div className="space-y-2">
              <div className="flex justify-end">
                <button
                  type="button"
                  onClick={formatJsonBody}
                  className="rounded border border-[#333] px-2.5 py-1 text-[11px] text-zinc-300 hover:bg-[#222]"
                >
                  Format JSON
                </button>
              </div>
              <textarea
                value={body}
                onChange={(e) => setBody(e.target.value)}
                rows={6}
                disabled={method === "GET"}
                placeholder='{"key": "value"}'
                className="w-full rounded border border-[#2a2a2a] bg-[#121212] p-3 text-xs text-zinc-200 focus:border-[#F4793A] focus:outline-none disabled:opacity-40"
              />
            </div>
          )}
        </form>

        {error && <ErrorState title="Request Error" message={error} />}

        {response && (
          <section className="space-y-3 rounded-lg border border-[#2a2a2a] bg-[#161616] p-4">
            <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[#242424] pb-3 text-xs">
              <div className="flex items-center gap-4">
                <span>
                  Status:{" "}
                  <strong
                    className={
                      response.status_code < 300
                        ? "text-emerald-400"
                        : response.status_code < 400
                          ? "text-sky-400"
                          : "text-red-400"
                    }
                  >
                    {response.status_text}
                  </strong>
                </span>
                <span className="text-zinc-400">
                  Time: <strong className="text-zinc-200">{formatMs(response.duration_ms)}</strong>
                </span>
                <span className="text-zinc-400">
                  Size: <strong className="text-zinc-200">{response.size_bytes} B</strong>
                  {response.truncated ? " (truncated)" : ""}
                </span>
              </div>

              <div className="flex items-center gap-3">
                <button
                  type="button"
                  onClick={() => setResTab("body")}
                  className={resTab === "body" ? "font-semibold text-[#F4793A]" : "text-zinc-500"}
                >
                  Body
                </button>
                <button
                  type="button"
                  onClick={() => setResTab("headers")}
                  className={resTab === "headers" ? "font-semibold text-[#F4793A]" : "text-zinc-500"}
                >
                  Headers ({Object.keys(response.headers).length})
                </button>
              </div>
            </div>

            {resTab === "body" ? (
              <pre className="max-h-[420px] overflow-auto rounded border border-[#242424] bg-[#101010] p-3 text-xs leading-relaxed text-zinc-300">
                {prettyResponseBody(response.body) || "(empty response body)"}
              </pre>
            ) : (
              <div className="max-h-[420px] overflow-auto rounded border border-[#242424] bg-[#101010] p-3 text-xs">
                {Object.entries(response.headers).map(([k, v]) => (
                  <div key={k} className="flex gap-3 border-b border-[#1c1c1c] py-1.5">
                    <span className="w-48 shrink-0 font-semibold text-zinc-400">{k}</span>
                    <span className="break-all text-zinc-200">{v}</span>
                  </div>
                ))}
              </div>
            )}
          </section>
        )}
      </div>
    </MainLayout>
  );
}
