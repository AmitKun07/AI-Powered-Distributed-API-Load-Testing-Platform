import { buildSafeMetricsInput } from "./gemini.js";

const UUID_REGEX = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isValidUUID(id) {
  return typeof id === "string" && UUID_REGEX.test(id);
}

export function createAnalyzerService({ pool, generateAnalysis, metrics }) {
  async function loadTestAndResult(testId) {
    const { rows } = await pool.query(
      `
      SELECT
        lt.id::text AS test_id,
        lt.test_name,
        lt.url,
        lt.method,
        lt.concurrency,
        lt.timeout_ms,
        lt.status,
        tr.total_requests,
        tr.successful_requests,
        tr.failed_requests,
        tr.average_latency,
        tr.p50_latency,
        tr.p90_latency,
        tr.p95_latency,
        tr.p99_latency,
        tr.min_latency,
        tr.max_latency,
        tr.rps,
        tr.error_rate,
        tr.duration_ms,
        tr.status_code_distribution,
        tr.error_distribution
      FROM load_tests lt
      LEFT JOIN test_results tr ON tr.test_id = lt.id
      WHERE lt.id = $1
      `,
      [testId]
    );
    return rows[0] || null;
  }

  async function getCachedAnalysis(testId) {
    const { rows } = await pool.query(
      `SELECT test_id::text, model, performance_rating, summary, analysis, created_at, updated_at
       FROM test_analyses
       WHERE test_id = $1`,
      [testId]
    );
    if (!rows[0]) return null;
    const row = rows[0];
    return {
      test_id: row.test_id,
      model_used: row.model,
      performance_rating: row.performance_rating,
      summary: row.summary,
      ...(typeof row.analysis === "object" && row.analysis !== null ? row.analysis : {}),
      cached: true,
      analyzed_at: row.updated_at || row.created_at,
    };
  }

  async function saveAnalysis(testId, result) {
    const { model_used, performance_rating, summary, ...rest } = result;
    const { rows } = await pool.query(
      `
      INSERT INTO test_analyses (test_id, model, performance_rating, summary, analysis, created_at, updated_at)
      VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
      ON CONFLICT (test_id) DO UPDATE SET
        model = EXCLUDED.model,
        performance_rating = EXCLUDED.performance_rating,
        summary = EXCLUDED.summary,
        analysis = EXCLUDED.analysis,
        updated_at = NOW()
      RETURNING updated_at
      `,
      [testId, model_used, performance_rating, summary, JSON.stringify(rest)]
    );
    return rows[0]?.updated_at || new Date().toISOString();
  }

  async function getAnalysis(testId) {
    if (!isValidUUID(testId)) {
      const err = new Error("Invalid test_id format; expected UUID");
      err.statusCode = 400;
      throw err;
    }

    const cached = await getCachedAnalysis(testId);
    if (cached) {
      return cached;
    }

    const row = await loadTestAndResult(testId);
    if (!row) {
      const err = new Error("Test not found");
      err.statusCode = 404;
      throw err;
    }

    const err = new Error("Analysis has not been generated yet; trigger POST /api/v1/analyze/:test_id");
    err.statusCode = 404;
    throw err;
  }

  async function analyzeTest(testId, { force = false } = {}) {
    if (!isValidUUID(testId)) {
      const err = new Error("Invalid test_id format; expected UUID");
      err.statusCode = 400;
      throw err;
    }

    const row = await loadTestAndResult(testId);
    if (!row) {
      const err = new Error("Test not found");
      err.statusCode = 404;
      throw err;
    }

    if (row.total_requests === null || row.total_requests === undefined) {
      const err = new Error(`Test is currently ${row.status} and has no completed results yet`);
      err.statusCode = 409;
      throw err;
    }

    if (!force) {
      const cached = await getCachedAnalysis(testId);
      if (cached) {
        return cached;
      }
    }

    const safeMetrics = buildSafeMetricsInput(row);
    const start = Date.now();
    let generated;
    try {
      generated = await generateAnalysis(safeMetrics);
    } catch (err) {
      if (metrics?.geminiErrors) {
        metrics.geminiErrors.inc({ reason: err.statusCode === 503 ? "missing_key" : "api_error" });
      }
      throw err;
    } finally {
      if (metrics?.analysisDuration) {
        metrics.analysisDuration.observe((Date.now() - start) / 1000);
      }
    }

    const analyzedAt = await saveAnalysis(testId, generated);
    return {
      test_id: testId,
      ...generated,
      cached: false,
      analyzed_at: analyzedAt,
    };
  }

  return { getAnalysis, analyzeTest };
}
