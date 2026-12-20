import pkg from "pg";
import { loadConfig } from "./src/config.js";
import { createGeminiClient } from "./src/gemini.js";
import { createAnalyzerService } from "./src/analyzerService.js";
import { createMetricsRegistry } from "./src/metrics.js";
import { createApp } from "./src/app.js";

const { Pool } = pkg;

let config;
try {
  config = loadConfig(process.env);
} catch (err) {
  console.error("AI Analyzer configuration error:", err.message);
  process.exit(1);
}

const pool = new Pool({
  connectionString: config.databaseUrl,
  max: 10,
  idleTimeoutMillis: 30000,
  connectionTimeoutMillis: 5000,
});

const metrics = createMetricsRegistry();
const generateAnalysis = createGeminiClient(config);
const service = createAnalyzerService({ pool, generateAnalysis, metrics });
const app = createApp({ pool, service, metrics, config });

const server = app.listen(config.port, () => {
  console.log(
    JSON.stringify({
      level: "info",
      service: "ai-analyzer",
      msg: "ai-analyzer listening",
      port: config.port,
      model: config.geminiModel,
      gemini_configured: Boolean(config.geminiApiKey),
    })
  );
});

async function shutdown() {
  console.log(JSON.stringify({ level: "info", service: "ai-analyzer", msg: "shutting down" }));
  const forceTimer = setTimeout(() => {
    console.error(JSON.stringify({ level: "error", service: "ai-analyzer", msg: "forced shutdown after timeout" }));
    process.exit(1);
  }, 10000);
  forceTimer.unref();
  server.close(async () => {
    await pool.end();
    clearTimeout(forceTimer);
    process.exit(0);
  });
}

process.on("SIGINT", shutdown);
process.on("SIGTERM", shutdown);
