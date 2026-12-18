import type {
  AIAnalysisResponse,
  CreateTestRequest,
  CreateTestResponse,
  DashboardSummary,
  HealthResponse,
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
  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

async function requestJson<T>(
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
      throw new ApiError("Request timed out while waiting for server", 408);
    }
    if (err instanceof DOMException && err.name === "AbortError") {
      throw new ApiError("Request cancelled", 499);
    }
    throw new ApiError("Network error: unable to reach API gateway", 0);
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
        throw new ApiError("Received invalid JSON response from server", res.status);
      }
      parsed = null;
    }
  }

  if (!res.ok) {
    const errObj = parsed as { error?: string; message?: string } | null;
    const msg = errObj?.error || errObj?.message || `Request failed with status ${res.status}`;
    throw new ApiError(msg, res.status);
  }

  return parsed as T;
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

export function getDashboardSummary(): Promise<DashboardSummary> {
  return requestJson<DashboardSummary>("/api/v1/summary");
}

export function getPlatformConfig(): Promise<PlatformConfig> {
  return requestJson<PlatformConfig>("/api/v1/config");
}

export function getHealth(): Promise<HealthResponse> {
  return requestJson<HealthResponse>("/health");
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
