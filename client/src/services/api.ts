import type {
  AIAnalysisResponse,
  AnonymousSessionMetadata,
  BulkTestRecord,
  CreateBulkTestRequest,
  CreateBulkTestResponse,
  CreateTestRequest,
  CreateTestResponse,
  DashboardSummary,
  HealthResponse,
  ListBulkTestsResponse,
  ListTestsResponse,
  PlatformConfig,
  TestRecord,
  TestResultRecord,
  TestStatusResponse,
  WorkspaceRequestPayload,
  WorkspaceResponsePayload,
} from "../types/api";

export function resolveApiBaseUrl(envValue?: string): string {
  const raw = (envValue ?? "").trim();
  if (!raw) return "";
  return raw.replace(/\/+$/, "");
}

const BASE_URL = resolveApiBaseUrl(
  typeof import.meta !== "undefined" && import.meta.env
    ? (import.meta.env.VITE_API_BASE_URL as string | undefined)
    : ""
);

export class ApiError extends Error {
  status: number;
  code?: string;
  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

type SessionListener = (notice: string | null, session: AnonymousSessionMetadata | null) => void;
const sessionListeners = new Set<SessionListener>();
let activeSessionMeta: AnonymousSessionMetadata | null = null;
let sessionInitPromise: Promise<AnonymousSessionMetadata> | null = null;

export function subscribeSessionEvents(fn: SessionListener): () => void {
  sessionListeners.add(fn);
  return () => {
    sessionListeners.delete(fn);
  };
}

function notifySessionListeners(notice: string | null) {
  for (const listener of sessionListeners) {
    listener(notice, activeSessionMeta);
  }
}

export function resetSessionClientStateForTests() {
  activeSessionMeta = null;
  sessionInitPromise = null;
}

async function rawFetchJson<T>(
  path: string,
  init?: RequestInit & { timeoutMs?: number }
): Promise<T> {
  const url = `${BASE_URL}${path}`;
  const timeoutMs = init?.timeoutMs ?? 15000;
  const controller = new AbortController();
  let timedOut = false;

  const onExternalAbort = () => controller.abort();
  if (init?.signal) {
    if (init.signal.aborted) {
      controller.abort();
    } else {
      init.signal.addEventListener("abort", onExternalAbort, { once: true });
    }
  }

  const timer = setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, timeoutMs);

  let res: Response;
  try {
    res = await fetch(url, {
      ...init,
      credentials: "include",
      signal: controller.signal,
      headers: {
        "Content-Type": "application/json",
        ...(init?.headers || {}),
      },
    });
  } catch (err) {
    clearTimeout(timer);
    if (init?.signal) {
      init.signal.removeEventListener("abort", onExternalAbort);
    }
    if (timedOut) {
      throw new ApiError("Request timed out while waiting for server", 408, "REQUEST_TIMEOUT");
    }
    if (err instanceof DOMException && err.name === "AbortError") {
      throw new ApiError("Request cancelled", 499, "REQUEST_ABORTED");
    }
    throw new ApiError("Network error: unable to reach API gateway", 0, "NETWORK_ERROR");
  }

  clearTimeout(timer);
  if (init?.signal) {
    init.signal.removeEventListener("abort", onExternalAbort);
  }

  const text = await res.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      if (res.ok) {
        throw new ApiError("Received invalid JSON response from server", res.status, "INVALID_JSON");
      }
      parsed = null;
    }
  }

  if (!res.ok) {
    const errObj = parsed as {
      error?: string | { code?: string; message?: string };
      message?: string;
      code?: string;
    } | null;
    let msg = `Request failed with status ${res.status}`;
    let code = errObj?.code;
    if (typeof errObj?.error === "string") {
      msg = errObj.error;
    } else if (errObj?.error && typeof errObj.error === "object") {
      msg = errObj.error.message || msg;
      code = errObj.error.code || code;
    } else if (errObj?.message) {
      msg = errObj.message;
    }
    throw new ApiError(msg, res.status, code);
  }

  return parsed as T;
}

export async function getSession(): Promise<AnonymousSessionMetadata> {
  const resp = await rawFetchJson<{ success: boolean; data: AnonymousSessionMetadata }>("/api/v1/session");
  activeSessionMeta = resp.data;
  return resp.data;
}

export async function createAnonymousSession(): Promise<AnonymousSessionMetadata> {
  const resp = await rawFetchJson<{ success: boolean; data: AnonymousSessionMetadata }>(
    "/api/v1/session/anonymous",
    { method: "POST" }
  );
  activeSessionMeta = resp.data;
  return resp.data;
}

export async function revokeAnonymousSession(): Promise<void> {
  await rawFetchJson<{ success: boolean }>("/api/v1/session", { method: "DELETE" });
  activeSessionMeta = null;
  sessionInitPromise = null;
}

/**
 * Deduplicates anonymous session bootstrap across React StrictMode double mounts and
 * concurrent initial requests. Reuses an existing valid cookie via GET /api/v1/session
 * before falling back to POST /api/v1/session/anonymous.
 */
export function ensureAnonymousSession(forceRecreate = false): Promise<AnonymousSessionMetadata> {
  if (!forceRecreate && sessionInitPromise) {
    return sessionInitPromise;
  }

  const run = (async () => {
    if (!forceRecreate) {
      try {
        return await getSession();
      } catch (err) {
        if (!(err instanceof ApiError) || err.status !== 401) {
          throw err;
        }
        if (err.code === "SESSION_EXPIRED" || err.code === "SESSION_REVOKED") {
          notifySessionListeners(
            "Your previous anonymous session expired or was reset. A fresh session has been started."
          );
        }
      }
    }
    return await createAnonymousSession();
  })();

  sessionInitPromise = run.finally(() => {
    if (sessionInitPromise === run) {
      sessionInitPromise = null;
    }
  });
  return sessionInitPromise;
}

async function requestJson<T>(
  path: string,
  init?: RequestInit & { timeoutMs?: number; skipSessionRetry?: boolean }
): Promise<T> {
  try {
    return await rawFetchJson<T>(path, init);
  } catch (err) {
    if (
      !init?.skipSessionRetry &&
      err instanceof ApiError &&
      err.status === 401 &&
      (err.code === "SESSION_MISSING" ||
        err.code === "SESSION_EXPIRED" ||
        err.code === "SESSION_REVOKED" ||
        err.code === "SESSION_INVALID")
    ) {
      // Single non-looping recovery attempt when an active session cookie expired mid-session.
      const hadSessionBefore = activeSessionMeta !== null || err.code === "SESSION_EXPIRED" || err.code === "SESSION_REVOKED";
      await ensureAnonymousSession(true);
      if (hadSessionBefore) {
        notifySessionListeners(
          "Your previous anonymous session is no longer available. Created a new session; historical data from expired sessions is isolated."
        );
      }
      return await rawFetchJson<T>(path, init);
    }
    throw err;
  }
}

export function createLoadTest(payload: CreateTestRequest): Promise<CreateTestResponse> {
  return requestJson<CreateTestResponse>("/api/v1/tests", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export function listTests(params: {
  search?: string;
  status?: string;
  sort?: string;
  page?: number;
  limit?: number;
} = {}): Promise<ListTestsResponse> {
  const q = new URLSearchParams();
  if (params.search) q.set("search", params.search);
  if (params.status && params.status !== "all") q.set("status", params.status);
  if (params.sort) q.set("sort", params.sort);
  if (params.page) q.set("page", String(params.page));
  if (params.limit) q.set("limit", String(params.limit));
  const qs = q.toString();
  return requestJson<ListTestsResponse>(`/api/v1/tests${qs ? `?${qs}` : ""}`);
}

export function getTestById(testId: string): Promise<TestRecord> {
  return requestJson<TestRecord>(`/api/v1/tests/${encodeURIComponent(testId)}`);
}

export function getTestStatus(testId: string): Promise<TestStatusResponse> {
  return requestJson<TestStatusResponse>(`/api/v1/tests/${encodeURIComponent(testId)}/status`);
}

export function getTestResults(testId: string): Promise<TestResultRecord> {
  return requestJson<TestResultRecord>(`/api/v1/tests/${encodeURIComponent(testId)}/results`);
}

export function cancelTest(testId: string): Promise<{ test_id: string; status: string; cancelled: boolean }> {
  return requestJson(`/api/v1/tests/${encodeURIComponent(testId)}/cancel`, {
    method: "POST",
  });
}

export function deleteTest(testId: string): Promise<{ deleted: boolean; test_id: string }> {
  return requestJson(`/api/v1/tests/${encodeURIComponent(testId)}`, {
    method: "DELETE",
  });
}

export function createBulkTest(payload: CreateBulkTestRequest): Promise<CreateBulkTestResponse> {
  return requestJson<CreateBulkTestResponse>("/api/v1/bulk-tests", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export function listBulkTests(params: { page?: number; limit?: number } = {}): Promise<ListBulkTestsResponse> {
  const q = new URLSearchParams();
  if (params.page) q.set("page", String(params.page));
  if (params.limit) q.set("limit", String(params.limit));
  const qs = q.toString();
  return requestJson<ListBulkTestsResponse>(`/api/v1/bulk-tests${qs ? `?${qs}` : ""}`);
}

export function getBulkTestById(bulkId: string): Promise<BulkTestRecord> {
  return requestJson<BulkTestRecord>(`/api/v1/bulk-tests/${encodeURIComponent(bulkId)}`);
}

export function cancelBulkTest(bulkId: string): Promise<BulkTestRecord> {
  return requestJson<BulkTestRecord>(`/api/v1/bulk-tests/${encodeURIComponent(bulkId)}/cancel`, {
    method: "POST",
  });
}

export function deleteBulkTest(bulkId: string): Promise<{ deleted: boolean; bulk_test_id: string }> {
  return requestJson(`/api/v1/bulk-tests/${encodeURIComponent(bulkId)}`, {
    method: "DELETE",
  });
}

export function getDashboardSummary(): Promise<DashboardSummary> {
  return requestJson<DashboardSummary>("/api/v1/summary");
}

export function getPlatformConfig(): Promise<PlatformConfig> {
  return rawFetchJson<PlatformConfig>("/api/v1/config");
}

export function getHealth(): Promise<HealthResponse> {
  return rawFetchJson<HealthResponse>("/health");
}

export function getAIAnalysis(testId: string): Promise<AIAnalysisResponse> {
  return requestJson<AIAnalysisResponse>(`/api/v1/analyze/${encodeURIComponent(testId)}`);
}

export function triggerAIAnalysis(testId: string, force = false): Promise<AIAnalysisResponse> {
  return requestJson<AIAnalysisResponse>(`/api/v1/analyze/${encodeURIComponent(testId)}`, {
    method: "POST",
    body: JSON.stringify({ force }),
    timeoutMs: 40000,
  });
}

export function executeWorkspaceRequest(payload: WorkspaceRequestPayload): Promise<WorkspaceResponsePayload> {
  return requestJson<WorkspaceResponsePayload>("/api/v1/request", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export function getBaseUrl(): string {
  return BASE_URL || window.location.origin;
}
