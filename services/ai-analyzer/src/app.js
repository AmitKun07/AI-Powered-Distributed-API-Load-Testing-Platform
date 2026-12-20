import express from "express";
import crypto from "node:crypto";

function createInternalAuthMiddleware(secret) {
  const expected = secret ? Buffer.from(String(secret), "utf8") : null;
  return function requireInternalServiceKey(req, res, next) {
    if (!expected || expected.length === 0) {
      return next();
    }
    const providedRaw = req.get("x-internal-service-key") || "";
    const provided = Buffer.from(providedRaw, "utf8");
    if (provided.length !== expected.length || !crypto.timingSafeEqual(provided, expected)) {
      return res.status(403).json({
        error: "Forbidden: direct unauthenticated access to AI analyzer is not permitted",
      });
    }
    return next();
  };
}

function createRateLimiter({ windowMs, max }) {
  const hits = new Map();
  let lastSweep = Date.now();
  return function rateLimit(req, res, next) {
    const key = req.ip || "local";
    const now = Date.now();
    // Periodically prune expired IP buckets to avoid unbounded memory growth.
    if (now - lastSweep > windowMs || hits.size > 5000) {
      for (const [k, timestamps] of hits.entries()) {
        const active = timestamps.filter((ts) => now - ts < windowMs);
        if (active.length === 0) {
          hits.delete(k);
        } else {
          hits.set(k, active);
        }
      }
      lastSweep = now;
    }
    const entry = hits.get(key) || [];
    const recent = entry.filter((ts) => now - ts < windowMs);
    if (recent.length >= max) {
      return res.status(429).json({
        error: "Rate limit exceeded for AI analysis; please retry shortly",
      });
    }
    recent.push(now);
    hits.set(key, recent);
    next();
  };
}

export function createApp({ pool, service, metrics, config }) {
  const app = express();
  app.use(express.json({ limit: "32kb" }));

  app.use((req, res, next) => {
    res.on("finish", () => {
      if (req.path !== "/metrics" && metrics?.requestsTotal) {
        metrics.requestsTotal.inc({ method: req.method, status: String(res.statusCode) });
      }
    });
    next();
  });

  app.get("/health", (_req, res) => {
    res.json({
      status: "alive",
      gemini_configured: Boolean(config.geminiApiKey),
      model: config.geminiModel,
    });
  });

  app.get("/ready", async (_req, res) => {
    try {
      await pool.query("SELECT 1");
      res.json({
        status: "ready",
        postgres: "up",
        gemini_configured: Boolean(config.geminiApiKey),
        model: config.geminiModel,
      });
    } catch {
      res.status(503).json({ status: "not_ready", postgres: "down" });
    }
  });

  app.get("/metrics", async (_req, res) => {
    if (!metrics?.register) {
      return res.status(200).send("");
    }
    res.set("Content-Type", metrics.register.contentType);
    res.send(await metrics.register.metrics());
  });

  const limiter = createRateLimiter({
    windowMs: config.rateLimitWindowMs || 60000,
    max: config.rateLimitMax || 15,
  });
  const requireInternal = createInternalAuthMiddleware(config.internalServiceSecret);

  app.get("/api/v1/analyze/:test_id", requireInternal, async (req, res) => {
    try {
      const data = await service.getAnalysis(req.params.test_id);
      res.json(data);
    } catch (err) {
      const code = err.statusCode || 500;
      res.status(code).json({
        error: code >= 500 ? "Failed to retrieve analysis" : err.message,
      });
    }
  });

  app.post("/api/v1/analyze/:test_id", requireInternal, limiter, async (req, res) => {
    try {
      const force = Boolean(req.body?.force) || req.query.refresh === "true";
      const data = await service.analyzeTest(req.params.test_id, { force });
      res.json(data);
    } catch (err) {
      const code = err.statusCode || 502;
      if (code >= 500) {
        console.error("AI analysis failed:", err.message);
      }
      res.status(code).json({
        error:
          code === 503
            ? "AI analysis service is temporarily unavailable"
            : code >= 500
              ? "AI analysis failed due to an upstream error"
              : err.message,
      });
    }
  });

  // Legacy route alias (rate-limited to protect Gemini quota)
  app.get("/analyze/:test_id", requireInternal, limiter, async (req, res) => {
    try {
      const data = await service.analyzeTest(req.params.test_id, { force: false });
      res.json(data);
    } catch (err) {
      const code = err.statusCode || 502;
      if (code >= 500) {
        console.error("AI analysis failed:", err.message);
      }
      res.status(code).json({
        error:
          code === 503
            ? "AI analysis service is temporarily unavailable"
            : code >= 500
              ? "AI analysis failed due to an upstream error"
              : err.message,
      });
    }
  });

  return app;
}
