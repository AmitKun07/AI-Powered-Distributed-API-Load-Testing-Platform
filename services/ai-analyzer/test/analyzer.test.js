import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { loadConfig } from "../src/config.js";
import { validateAnalysisPayload, buildSafeMetricsInput } from "../src/gemini.js";
import { createAnalyzerService } from "../src/analyzerService.js";
import { createApp } from "../src/app.js";

const VALID_UUID = "11111111-1111-4111-8111-111111111111";

function createFakePool({ testRow = null, cachedRow = null } = {}) {
  let savedAnalysis = cachedRow;
  return {
    async query(sql, params) {
      if (sql.includes("SELECT 1")) {
        return { rows: [{ "?column?": 1 }] };
      }
      if (sql.includes("FROM load_tests lt")) {
        return { rows: testRow ? [testRow] : [] };
      }
      if (sql.includes("FROM test_analyses")) {
        return { rows: savedAnalysis ? [savedAnalysis] : [] };
      }
      if (sql.includes("INSERT INTO test_analyses")) {
        savedAnalysis = {
          test_id: params[0],
          model: params[1],
          performance_rating: params[2],
          summary: params[3],
          analysis: JSON.parse(params[4]),
          created_at: "2026-01-01T00:00:00.000Z",
          updated_at: "2026-01-01T00:00:00.000Z",
        };
        return { rows: [{ updated_at: savedAnalysis.updated_at }] };
      }
      throw new Error("Unexpected SQL in test: " + sql);
    },
  };
}

function startTestServer(app) {
  return new Promise((resolve) => {
    const server = http.createServer(app);
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      resolve({ server, baseUrl: `http://127.0.0.1:${addr.port}` });
    });
  });
}

test("loadConfig normalizes localhost inside Docker and preserves external URLs", () => {
  const dockerCfg = loadConfig({
    DATABASE_URL: "postgres://admin:pass@localhost:5432/loadtest",
    RUNNING_IN_DOCKER: "true",
    GEMINI_API_KEY: "test-key",
  });
  assert.equal(dockerCfg.databaseUrl, "postgres://admin:pass@postgres:5432/loadtest");

  const extCfg = loadConfig({
    DATABASE_URL: "postgres://admin:pass@db.external.io:5432/prod",
    RUNNING_IN_DOCKER: "true",
  });
  assert.equal(extCfg.databaseUrl, "postgres://admin:pass@db.external.io:5432/prod");

  assert.throws(() =>
    loadConfig({
      APP_ENV: "production",
      DATABASE_URL: "postgres://loadtest_prod:secret@postgres:5432/loadtest",
      GEMINI_API_KEY: "your_gemini_api_key_here",
      INTERNAL_SERVICE_SECRET: "strong-secret",
    })
  );
});

test("validateAnalysisPayload rejects invalid payloads and accepts structured JSON", () => {
  assert.throws(() => validateAnalysisPayload({ summary: "short", performance_rating: "good" }));
  assert.throws(() => validateAnalysisPayload({ summary: "Valid long summary here.", performance_rating: "unknown" }));

  const valid = validateAnalysisPayload({
    summary: "API handled 150 RPS with low P95 latency of 120ms and 0% error rate.",
    performance_rating: "GOOD",
    priority_level: "low",
    latency_analysis: "Average latency is 80ms.",
    tail_latency_analysis: "P99 stays under 180ms.",
    throughput_analysis: "Consistent throughput.",
    error_analysis: "Zero errors observed.",
    findings: [{ category: "latency", severity: "info", detail: "Healthy baseline" }],
    bottleneck_hypotheses: ["None observed at current concurrency"],
    recommendations: [{ priority: "low", action: "Test higher concurrency", expected_impact: "Find saturation point" }],
    next_experiments: ["Double concurrency to 100"],
  });
  assert.equal(valid.performance_rating, "good");
  assert.equal(valid.findings.length, 1);
});

test("buildSafeMetricsInput strips sensitive fields and preserves metrics", () => {
  const input = buildSafeMetricsInput({
    test_id: VALID_UUID,
    url: "https://api.example.com/users",
    method: "GET",
    headers: { Authorization: "Bearer secret-should-not-appear" },
    concurrency: 25,
    total_requests: 500,
    successful_requests: 495,
    failed_requests: 5,
    average_latency: 42.5,
    p95_latency: 110.2,
    rps: 120.4,
    error_rate: 1.0,
  });
  assert.equal(input.headers, undefined);
  assert.equal(input.rps, 120.4);
});

test("AI analyzer HTTP routes handle validation, missing test, caching, and Gemini errors", async () => {
  let geminiCalls = 0;
  const fakeRow = {
    test_id: VALID_UUID,
    url: "https://api.example.com",
    method: "GET",
    concurrency: 10,
    timeout_ms: 5000,
    status: "completed",
    total_requests: 100,
    successful_requests: 98,
    failed_requests: 2,
    average_latency: 45,
    p50_latency: 40,
    p90_latency: 75,
    p95_latency: 90,
    p99_latency: 120,
    min_latency: 15,
    max_latency: 150,
    rps: 50,
    error_rate: 2,
    duration_ms: 2000,
    status_code_distribution: { "200": 98, "500": 2 },
    error_distribution: { http_500: 2 },
  };

  const pool = createFakePool({ testRow: fakeRow });
  const service = createAnalyzerService({
    pool,
    generateAnalysis: async () => {
      geminiCalls += 1;
      return {
        summary: "Test achieved 50 RPS with 45ms average latency and 2% 5xx error rate.",
        performance_rating: "fair",
        priority_level: "medium",
        latency_analysis: "Avg 45ms, P50 40ms.",
        tail_latency_analysis: "P95 90ms, P99 120ms.",
        throughput_analysis: "50 RPS over 2s.",
        error_analysis: "2 HTTP 500 responses.",
        findings: [],
        bottleneck_hypotheses: ["Upstream 500 errors"],
        recommendations: [],
        next_experiments: [],
        model_used: "gemini-2.5-flash",
        fallback_used: false,
      };
    },
  });

  const app = createApp({ pool, service, config: { geminiApiKey: "k", geminiModel: "gemini-2.5-flash" } });
  const { server, baseUrl } = await startTestServer(app);

  try {
    // 1. Invalid UUID -> 400
    const badRes = await fetch(`${baseUrl}/api/v1/analyze/bad-id`, { method: "POST" });
    assert.equal(badRes.status, 400);

    // 2. GET before analysis exists -> 404
    const getMissing = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`);
    assert.equal(getMissing.status, 404);

    // 3. POST generates and persists analysis
    const postRes = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`, { method: "POST" });
    assert.equal(postRes.status, 200);
    const postBody = await postRes.json();
    assert.equal(postBody.cached, false);
    assert.equal(postBody.performance_rating, "fair");
    assert.equal(geminiCalls, 1);

    // 4. Subsequent POST uses cached analysis without calling Gemini
    const cachedRes = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`, { method: "POST" });
    assert.equal(cachedRes.status, 200);
    const cachedBody = await cachedRes.json();
    assert.equal(cachedBody.cached, true);
    assert.equal(geminiCalls, 1);

    // 5. GET returns cached analysis
    const getCached = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`);
    assert.equal(getCached.status, 200);
  } finally {
    server.close();
  }
});

test("AI analyzer returns error when Gemini fails and when test is missing", async () => {
  const pool = createFakePool({ testRow: null });
  const service = createAnalyzerService({
    pool,
    generateAnalysis: async () => {
      throw new Error("Gemini upstream 503");
    },
  });
  const app = createApp({ pool, service, config: { geminiApiKey: "k", geminiModel: "gemini-2.5-flash" } });
  const { server, baseUrl } = await startTestServer(app);

  try {
    const missing = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`, { method: "POST" });
    assert.equal(missing.status, 404);
  } finally {
    server.close();
  }

  // Now with existing test row but Gemini failing
  const pool2 = createFakePool({
    testRow: { test_id: VALID_UUID, url: "https://example.com", total_requests: 10 },
  });
  const service2 = createAnalyzerService({
    pool: pool2,
    generateAnalysis: async () => {
      throw new Error("Gemini quota exceeded");
    },
  });
  const app2 = createApp({ pool: pool2, service: service2, config: { geminiApiKey: "k", geminiModel: "gemini-2.5-flash" } });
  const srv2 = await startTestServer(app2);
  try {
    const failRes = await fetch(`${srv2.baseUrl}/api/v1/analyze/${VALID_UUID}`, { method: "POST" });
    assert.equal(failRes.status, 502);
    const body = await failRes.json();
    assert.match(body.error, /upstream error/i);
    assert.doesNotMatch(body.error, /quota exceeded/i);
  } finally {
    srv2.server.close();
  }
});

test("AI analyzer blocks unauthenticated direct access when internalServiceSecret is configured", async () => {
  const pool = createFakePool({ testRow: null });
  const service = createAnalyzerService({
    pool,
    generateAnalysis: async () => ({}),
  });
  const app = createApp({
    pool,
    service,
    config: { geminiApiKey: "k", geminiModel: "gemini-2.5-flash", internalServiceSecret: "super-internal-secret" },
  });
  const { server, baseUrl } = await startTestServer(app);
  try {
    const noKey = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`);
    assert.equal(noKey.status, 403);

    const wrongKey = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`, {
      headers: { "X-Internal-Service-Key": "wrong-key" },
    });
    assert.equal(wrongKey.status, 403);

    // Passes internal auth (reaches service validation -> 404 test not found)
    const validKey = await fetch(`${baseUrl}/api/v1/analyze/${VALID_UUID}`, {
      headers: { "X-Internal-Service-Key": "super-internal-secret" },
    });
    assert.equal(validKey.status, 404);
  } finally {
    server.close();
  }
});
