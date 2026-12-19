export type HttpMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

export type TestStatus = "queued" | "running" | "completed" | "failed" | "cancelled";

export interface TestResultRecord {
  id: number;
  test_id: string;
  url: string;
  total_requests: number;
  successful_requests: number;
  failed_requests: number;
  average_latency_ms: number;
  p50_latency_ms: number;
  p90_latency_ms: number;
  p95_latency_ms: number;
  p99_latency_ms: number;
  min_latency_ms: number;
  max_latency_ms: number;
  rps: number;
  error_rate: number;
  duration_ms: number;
  status_code_distribution: Record<string, number>;
  error_distribution: Record<string, number>;
  created_at: string;
}

export interface TestRecord {
  test_id: string;
  bulk_test_id?: string;
  test_name: string;
  url: string;
  method: HttpMethod;
  headers: Record<string, string>;
  body?: string;
  timeout_ms: number;
  total_requests: number;
  concurrency: number;
  status: TestStatus;
  successful_requests: number;
  failed_requests: number;
  error_message?: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  result?: TestResultRecord;
}

export interface CreateTestRequest {
  test_name?: string;
  url: string;
  method: HttpMethod;
  requests: number;
  concurrency: number;
  timeout_ms?: number;
  headers?: Record<string, string>;
  body?: string;
}

export interface CreateTestResponse {
  test_id: string;
  status: TestStatus;
  message: string;
  created_at: string;
  outbox_pending?: boolean;
}

export interface TestStatusResponse {
  test_id: string;
  status: TestStatus;
  total_requests: number;
  successful_requests: number;
  failed_requests: number;
  error_message?: string;
  started_at?: string;
  completed_at?: string;
  updated_at?: string;
  elapsed_ms: number;
  cache_source: "redis" | "postgres";
}

export interface ListTestsResponse {
  items: TestRecord[];
  total: number;
  page: number;
  limit: number;
  total_pages: number;
}

export interface SummaryPoint {
  test_id: string;
  test_name: string;
  url: string;
  status: TestStatus;
  rps: number;
  average_latency_ms: number;
  p95_latency_ms: number;
  successful_requests: number;
  failed_requests: number;
  error_rate: number;
  created_at: string;
}

export interface DashboardSummary {
  total_tests: number;
  queued_tests: number;
  running_tests: number;
  completed_tests: number;
  failed_tests: number;
  cancelled_tests: number;
  total_requests_executed?: number;
  average_latency_ms: number;
  p95_latency_ms?: number;
  average_rps: number;
  average_error_rate: number;
  recent_tests: TestRecord[];
  time_series: SummaryPoint[];
}

export interface PlatformConfig {
  max_requests: number;
  max_concurrency: number;
  default_timeout_ms: number;
  max_timeout_ms: number;
  max_body_bytes: number;
  allow_private_targets: boolean;
  allow_3xx_success: boolean;
  supported_methods: HttpMethod[];
  anonymous_max_active_tests?: number;
  anonymous_max_tests_per_hour?: number;
  anonymous_max_bulk_tests_per_hour?: number;
  anonymous_max_bulk_items?: number;
  anonymous_max_requests_per_test?: number;
  anonymous_max_concurrency?: number;
  anonymous_max_test_duration_seconds?: number;
}

export interface AnonymousSessionMetadata {
  valid?: boolean;
  sessionId: string;
  createdAt?: string;
  expiresAt: string;
  lastSeenAt?: string;
  reused?: boolean;
}

export interface CreateBulkTestRequest {
  name?: string;
  tests: CreateTestRequest[];
}

export interface CreateBulkTestResponse {
  bulk_test_id: string;
  name: string;
  status: string;
  total_items: number;
  test_ids: string[];
  created_at: string;
}

export interface BulkTestRecord {
  bulk_test_id: string;
  name: string;
  status: "queued" | "running" | "completed" | "partial" | "failed" | "cancelled";
  total_items: number;
  queued_items: number;
  running_items: number;
  completed_items: number;
  failed_items: number;
  cancelled_items: number;
  created_at: string;
  updated_at: string;
  tests?: TestRecord[];
}

export interface ListBulkTestsResponse {
  items: BulkTestRecord[];
  total: number;
  page: number;
  limit: number;
  total_pages: number;
}

export interface DependencyHealth {
  status: "up" | "down";
}

export interface HealthResponse {
  status: string;
  dependencies: {
    postgres: DependencyHealth;
    redis: DependencyHealth;
    kafka: DependencyHealth;
    ai_analyzer?: DependencyHealth;
  };
}

export interface AIAnalysisFinding {
  category: string;
  severity: string;
  detail: string;
}

export interface AIAnalysisRecommendation {
  priority: string;
  action: string;
  expected_impact: string;
}

export interface AIAnalysisResponse {
  test_id: string;
  summary: string;
  performance_rating: "excellent" | "good" | "fair" | "poor" | "critical";
  priority_level?: string;
  latency_analysis?: string;
  tail_latency_analysis?: string;
  throughput_analysis?: string;
  error_analysis?: string;
  findings: AIAnalysisFinding[];
  bottleneck_hypotheses: string[];
  recommendations: AIAnalysisRecommendation[];
  next_experiments: string[];
  model_used?: string;
  configured_model?: string;
  fallback_used?: boolean;
  cached?: boolean;
  analyzed_at?: string;
}

export interface WorkspaceRequestPayload {
  method: HttpMethod;
  url: string;
  headers?: Record<string, string>;
  body?: string;
  timeout_ms?: number;
}

export interface WorkspaceResponsePayload {
  status_code: number;
  status_text: string;
  duration_ms: number;
  headers: Record<string, string>;
  body: string;
  size_bytes: number;
  truncated: boolean;
}
