import client from "prom-client";

export function createMetricsRegistry() {
  const register = new client.Registry();
  client.collectDefaultMetrics({ register });

  const requestsTotal = new client.Counter({
    name: "ai_analyzer_requests_total",
    help: "Total HTTP requests received by AI analyzer",
    labelNames: ["method", "status"],
    registers: [register],
  });

  const geminiErrors = new client.Counter({
    name: "ai_analyzer_gemini_errors_total",
    help: "Total Gemini API errors encountered",
    labelNames: ["reason"],
    registers: [register],
  });

  const analysisDuration = new client.Histogram({
    name: "ai_analyzer_duration_seconds",
    help: "Duration of Gemini analysis generation in seconds",
    buckets: [0.25, 0.5, 1, 2, 5, 10, 20, 30],
    registers: [register],
  });

  return { register, requestsTotal, geminiErrors, analysisDuration };
}
