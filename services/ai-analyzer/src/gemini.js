import { GoogleGenAI } from "@google/genai";

const VALID_RATINGS = new Set(["excellent", "good", "fair", "poor", "critical"]);
const VALID_PRIORITIES = new Set(["low", "medium", "high", "critical"]);

export function buildSafeMetricsInput(row) {
  return {
    test_id: row.test_id,
    url: row.url,
    method: row.method || "GET",
    concurrency: Number(row.concurrency || 0),
    timeout_ms: Number(row.timeout_ms || 10000),
    total_requests: Number(row.total_requests || 0),
    successful_requests: Number(row.successful_requests || 0),
    failed_requests: Number(row.failed_requests || 0),
    average_latency_ms: Number(row.average_latency || 0),
    p50_latency_ms: Number(row.p50_latency || 0),
    p90_latency_ms: Number(row.p90_latency || 0),
    p95_latency_ms: Number(row.p95_latency || 0),
    p99_latency_ms: Number(row.p99_latency || 0),
    min_latency_ms: Number(row.min_latency || 0),
    max_latency_ms: Number(row.max_latency || 0),
    rps: Number(row.rps || 0),
    error_rate: Number(row.error_rate || 0),
    duration_ms: Number(row.duration_ms || 0),
    status_code_distribution: row.status_code_distribution || {},
    error_distribution: row.error_distribution || {},
  };
}

export function buildPrompt(safeMetrics) {
  return `You are a senior distributed systems and API performance engineer.
Analyze the following completed HTTP load test metrics strictly using the provided numbers. Do NOT fabricate or assume any measurements not present in the input. All latency values are in milliseconds (ms) and error_rate is a percentage (0-100).

METRICS INPUT (JSON):
${JSON.stringify(safeMetrics, null, 2)}

Return ONLY a valid JSON object matching this exact schema:
{
  "summary": "2-3 sentence executive summary citing the actual metrics",
  "performance_rating": "excellent | good | fair | poor | critical",
  "priority_level": "low | medium | high | critical",
  "latency_analysis": "Analysis of avg, min, max, and P50 latency",
  "tail_latency_analysis": "Analysis of P90, P95, and P99 tail latency spread",
  "throughput_analysis": "Analysis of RPS vs concurrency and test duration",
  "error_analysis": "Analysis of error_rate, status_code_distribution, and error_distribution",
  "findings": [
    { "category": "latency|throughput|reliability|saturation", "severity": "info|warning|critical", "detail": "..." }
  ],
  "bottleneck_hypotheses": ["Specific bottleneck hypothesis grounded in the metrics"],
  "recommendations": [
    { "priority": "high|medium|low", "action": "...", "expected_impact": "..." }
  ],
  "next_experiments": ["Concrete follow-up load test experiment to run next"]
}`;
}

export function validateAnalysisPayload(parsed) {
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("Gemini returned non-object JSON payload");
  }
  if (typeof parsed.summary !== "string" || parsed.summary.trim().length < 10) {
    throw new Error("Gemini response missing valid executive summary");
  }

  const rating = String(parsed.performance_rating || "").toLowerCase().trim();
  if (!VALID_RATINGS.has(rating)) {
    throw new Error(`Invalid performance_rating from Gemini: ${parsed.performance_rating}`);
  }

  const priority = String(parsed.priority_level || "medium").toLowerCase().trim();
  const normalizedPriority = VALID_PRIORITIES.has(priority) ? priority : "medium";

  return {
    summary: parsed.summary.trim(),
    performance_rating: rating,
    priority_level: normalizedPriority,
    latency_analysis: String(parsed.latency_analysis || "").trim(),
    tail_latency_analysis: String(parsed.tail_latency_analysis || "").trim(),
    throughput_analysis: String(parsed.throughput_analysis || "").trim(),
    error_analysis: String(parsed.error_analysis || "").trim(),
    findings: Array.isArray(parsed.findings) ? parsed.findings : [],
    bottleneck_hypotheses: Array.isArray(parsed.bottleneck_hypotheses) ? parsed.bottleneck_hypotheses.map(String) : [],
    recommendations: Array.isArray(parsed.recommendations) ? parsed.recommendations : [],
    next_experiments: Array.isArray(parsed.next_experiments) ? parsed.next_experiments.map(String) : [],
  };
}

function stripMarkdownFences(text) {
  return text
    .trim()
    .replace(/^```(?:json)?\s*/i, "")
    .replace(/\s*```$/i, "")
    .trim();
}

function isModelUnavailableError(err) {
  const msg = String(err?.message || "").toLowerCase();
  const status = err?.status || err?.statusCode;
  return status === 404 || msg.includes("not found") || msg.includes("is not supported");
}

function isTransientError(err) {
  const status = err?.status || err?.statusCode;
  const msg = String(err?.message || "").toLowerCase();
  return status === 429 || status === 500 || status === 503 || msg.includes("timeout") || msg.includes("rate limit");
}

export function createGeminiClient(config) {
  const ai = config.geminiApiKey ? new GoogleGenAI({ apiKey: config.geminiApiKey }) : null;

  async function callModel(model, prompt) {
    if (!ai) {
      const err = new Error("GEMINI_API_KEY is not configured");
      err.statusCode = 503;
      throw err;
    }

    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), config.geminiTimeoutMs);

    try {
      const responsePromise = ai.models.generateContent({
        model,
        contents: prompt,
        config: {
          responseMimeType: "application/json",
          temperature: 0.2,
        },
      });

      const timeoutPromise = new Promise((_, reject) => {
        controller.signal.addEventListener("abort", () => {
          reject(new Error(`Gemini request timed out after ${config.geminiTimeoutMs}ms`));
        });
      });

      const response = await Promise.race([responsePromise, timeoutPromise]);
      const rawText = typeof response?.text === "string" ? response.text : "";
      if (!rawText.trim()) {
        throw new Error("Gemini returned an empty response");
      }

      const parsed = JSON.parse(stripMarkdownFences(rawText));
      return validateAnalysisPayload(parsed);
    } finally {
      clearTimeout(timer);
    }
  }

  return async function generateAnalysis(safeMetrics) {
    const prompt = buildPrompt(safeMetrics);
    const primary = config.geminiModel;
    const fallback = config.geminiFallbackModel;

    let activeModel = primary;
    let fallbackUsed = false;
    let lastError;

    for (let attempt = 1; attempt <= 3; attempt++) {
      try {
        const analysis = await callModel(activeModel, prompt);
        return {
          ...analysis,
          model_used: activeModel,
          configured_model: primary,
          fallback_used: fallbackUsed,
        };
      } catch (err) {
        lastError = err;
        if (!fallbackUsed && fallback && fallback !== activeModel && isModelUnavailableError(err)) {
          activeModel = fallback;
          fallbackUsed = true;
          continue;
        }
        if (attempt < 3 && isTransientError(err)) {
          await new Promise((r) => setTimeout(r, attempt * 1000));
          continue;
        }
        break;
      }
    }
    throw lastError;
  };
}
