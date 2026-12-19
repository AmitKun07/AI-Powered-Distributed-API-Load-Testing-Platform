import "dotenv/config";

export function normalizeDockerDatabaseUrl(rawUrl, inDocker = false, dockerDbHost = "postgres") {
  if (!rawUrl) return "";
  let parsed;
  try {
    parsed = new URL(rawUrl);
  } catch {
    throw new Error("DATABASE_URL is not a valid URL");
  }
  if (parsed.protocol !== "postgres:" && parsed.protocol !== "postgresql:") {
    throw new Error("DATABASE_URL protocol must be postgres: or postgresql:");
  }
  if (!inDocker) {
    return rawUrl;
  }
  const host = parsed.hostname.toLowerCase();
  if (host === "localhost" || host === "127.0.0.1" || host === "::1") {
    parsed.hostname = dockerDbHost || "postgres";
    return parsed.toString();
  }
  return rawUrl;
}

export function loadConfig(env = process.env) {
  const inDocker = String(env.RUNNING_IN_DOCKER || "false").toLowerCase() === "true";
  const dockerDbHost = (env.DOCKER_DB_HOST || "postgres").trim();

  let databaseUrl = (env.DATABASE_URL || "").trim();
  if (databaseUrl) {
    databaseUrl = normalizeDockerDatabaseUrl(databaseUrl, inDocker, dockerDbHost);
  } else if (env.DB_HOST || env.DB_USER || env.DB_NAME) {
    let host = (env.DB_HOST || (inDocker ? "postgres" : "localhost")).trim();
    if (inDocker && (host === "localhost" || host === "127.0.0.1")) {
      host = dockerDbHost;
    }
    const port = (env.DB_PORT || "5432").trim();
    const user = encodeURIComponent((env.DB_USER || "").trim());
    const pass = encodeURIComponent(env.DB_PASSWORD || "");
    const name = (env.DB_NAME || "").trim();
    if (!user || !name) {
      throw new Error("Incomplete DB_* configuration: DB_USER and DB_NAME are required");
    }
    databaseUrl = `postgres://${user}:${pass}@${host}:${port}/${name}`;
  } else {
    throw new Error("Missing database configuration: set DATABASE_URL or DB_HOST/DB_USER/DB_NAME");
  }

  return {
    port: Number(env.AI_ANALYZER_PORT || env.PORT || 5000),
    databaseUrl,
    geminiApiKey: (env.GEMINI_API_KEY || "").trim(),
    geminiModel: (env.GEMINI_MODEL || "gemini-3.5-flash-lite").trim(),
    geminiFallbackModel: (env.GEMINI_FALLBACK_MODEL || "gemini-3.5-flash").trim(),
    geminiTimeoutMs: Number(env.GEMINI_TIMEOUT_MS || 25000),
    rateLimitWindowMs: Number(env.AI_RATE_LIMIT_WINDOW_MS || 60000),
    rateLimitMax: Number(env.AI_RATE_LIMIT_MAX || 15),
    internalServiceSecret: (env.INTERNAL_SERVICE_SECRET || "").trim(),
  };
}
