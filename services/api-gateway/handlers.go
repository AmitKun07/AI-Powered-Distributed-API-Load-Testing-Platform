package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"

	"shared/cache"
	"shared/config"
	"shared/contracts"
	"shared/db"
	"shared/kafkautil"
	"shared/validate"
)

type Server struct {
	cfg         *config.Config
	store       *Store
	cache       *cache.Client
	kafkaWriter *kafka.Writer
	rateLimiter *SessionRateLimiter
	httpClient  *http.Client
	aiClient    *http.Client
	log         *slog.Logger
	metrics     *GatewayMetrics
}

type GatewayMetrics struct {
	RequestsTotal         *prometheus.CounterVec
	RequestDuration       *prometheus.HistogramVec
	ErrorsTotal           *prometheus.CounterVec
	ActiveRequests        prometheus.Gauge
	TestSubmissionsTotal  prometheus.Counter
	TestSubmissionsFailed *prometheus.CounterVec
	RateLimiterFallback   prometheus.Counter
}

func NewGatewayMetrics(reg prometheus.Registerer) *GatewayMetrics {
	m := &GatewayMetrics{
		RequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_http_requests_total",
				Help: "Total HTTP requests processed by the API gateway",
			},
			[]string{"method", "path", "status"},
		),
		RequestDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "gateway_http_request_duration_seconds",
				Help:    "HTTP request latency distribution in seconds",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"method", "path"},
		),
		ErrorsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_http_errors_total",
				Help: "Total 4xx and 5xx HTTP responses from the API gateway",
			},
			[]string{"method", "path", "status_class"},
		),
		ActiveRequests: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "gateway_http_active_requests",
				Help: "Number of HTTP requests currently in flight",
			},
		),
		TestSubmissionsTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "gateway_test_submissions_total",
				Help: "Total load tests submitted",
			},
		),
		TestSubmissionsFailed: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_test_submissions_failed_total",
				Help: "Total failed load test submissions",
			},
			[]string{"reason"},
		),
		RateLimiterFallback: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "gateway_rate_limiter_fallback_total",
				Help: "Total requests evaluated using local in-memory rate limiter fallback because Redis was unavailable",
			},
		),
	}
	reg.MustRegister(
		m.RequestsTotal,
		m.RequestDuration,
		m.ErrorsTotal,
		m.ActiveRequests,
		m.TestSubmissionsTotal,
		m.TestSubmissionsFailed,
		m.RateLimiterFallback,
	)
	return m
}

func (s *Server) MetricsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		if path == "/metrics" {
			c.Next()
			return
		}
		s.metrics.ActiveRequests.Inc()
		defer s.metrics.ActiveRequests.Dec()

		start := time.Now()
		c.Next()
		if path == "" {
			path = "/unmatched"
		}
		code := c.Writer.Status()
		status := strconv.Itoa(code)
		s.metrics.RequestsTotal.WithLabelValues(c.Request.Method, path, status).Inc()
		s.metrics.RequestDuration.WithLabelValues(c.Request.Method, path).Observe(time.Since(start).Seconds())
		if code >= 400 {
			class := "4xx"
			if code >= 500 {
				class = "5xx"
			}
			s.metrics.ErrorsTotal.WithLabelValues(c.Request.Method, path, class).Inc()
		}
	}
}

func minPositive(a, b int) int {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func (s *Server) effectiveTestValidationLimits() validate.Limits {
	cfg := ensureConfigDefaults(s.cfg)
	maxReq := minPositive(cfg.MaxRequests, cfg.AnonymousMaxRequestsPerTest)
	maxConc := minPositive(cfg.MaxConcurrency, cfg.AnonymousMaxConcurrency)
	maxTimeoutMs := minPositive(cfg.MaxTimeoutMs, cfg.AnonymousMaxTestDurationSecs*1000)
	defTimeoutMs := minPositive(cfg.DefaultTimeoutMs, maxTimeoutMs)

	return validate.Limits{
		MaxRequests:         maxReq,
		MaxConcurrency:      maxConc,
		DefaultTimeoutMs:    defTimeoutMs,
		MaxTimeoutMs:        maxTimeoutMs,
		MaxBodyBytes:        cfg.MaxBodyBytes,
		AllowPrivateTargets: cfg.AllowPrivateTargets,
	}
}

func (s *Server) quotaPolicy() QuotaPolicy {
	cfg := ensureConfigDefaults(s.cfg)
	maxActive := cfg.AnonymousMaxActiveTests
	if maxActive <= 0 {
		maxActive = 1
	}
	maxHourly := cfg.AnonymousMaxTestsPerHour
	if maxHourly <= 0 {
		maxHourly = 10
	}
	maxBulkHourly := cfg.AnonymousMaxBulkTestsPerHour
	if maxBulkHourly <= 0 {
		maxBulkHourly = 3
	}
	maxBulkItems := cfg.AnonymousMaxBulkItems
	if maxBulkItems <= 0 {
		maxBulkItems = 5
	}
	globalMaxActive := cfg.GlobalMaxActiveTests
	if globalMaxActive <= 0 {
		globalMaxActive = 10
	}
	return QuotaPolicy{
		MaxActiveTests:       maxActive,
		MaxTestsPerHour:      maxHourly,
		MaxBulkTestsHour:     maxBulkHourly,
		MaxBulkItems:         maxBulkItems,
		GlobalMaxActiveTests: globalMaxActive,
		StaleRunningAfter:    15 * time.Minute,
	}
}

func (s *Server) rateLimitPerMin() int {
	if s != nil && s.cfg != nil && s.cfg.AnonymousRateLimitPerMin > 0 {
		return s.cfg.AnonymousRateLimitPerMin
	}
	return 30
}

func (s *Server) sessionCreateRateLimitPerMin() int {
	if s != nil && s.cfg != nil && s.cfg.AnonymousSessionCreateRatePerMin > 0 {
		return s.cfg.AnonymousSessionCreateRatePerMin
	}
	return 10
}

func (s *Server) ipRateLimitPerMin() int {
	if s != nil && s.cfg != nil && s.cfg.IPRateLimitPerMin > 0 {
		return s.cfg.IPRateLimitPerMin
	}
	return 60
}

type createTestPayload struct {
	TestName      string            `json:"test_name"`
	URL           string            `json:"url"`
	Method        string            `json:"method"`
	Headers       map[string]string `json:"headers"`
	Body          string            `json:"body"`
	Requests      int               `json:"requests"`
	TotalRequests int               `json:"total_requests"`
	Concurrency   int               `json:"concurrency"`
	TimeoutMs     int               `json:"timeout_ms"`
}

func (s *Server) CreateTest(c *gin.Context) {
	if s.cfg != nil && s.cfg.DisableNewTests {
		writeAPIError(c, http.StatusServiceUnavailable, "TESTS_TEMPORARILY_DISABLED", "New load tests are temporarily paused for maintenance. Existing history remains available.")
		return
	}
	s.metrics.TestSubmissionsTotal.Inc()

	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		s.metrics.TestSubmissionsFailed.WithLabelValues("unauthorized").Inc()
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}

	var raw createTestPayload
	if err := c.ShouldBindJSON(&raw); err != nil {
		s.metrics.TestSubmissionsFailed.WithLabelValues("invalid_json").Inc()
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON request body"})
		return
	}

	reqCount := raw.Requests
	if reqCount == 0 && raw.TotalRequests > 0 {
		reqCount = raw.TotalRequests
	}

	clean, err := validate.ValidateTestInput(c.Request.Context(), validate.TestInput{
		TestName:    raw.TestName,
		URL:         raw.URL,
		Method:      raw.Method,
		Headers:     raw.Headers,
		Body:        raw.Body,
		Requests:    reqCount,
		Concurrency: raw.Concurrency,
		TimeoutMs:   raw.TimeoutMs,
	}, s.effectiveTestValidationLimits())
	if err != nil {
		s.metrics.TestSubmissionsFailed.WithLabelValues("validation_error").Inc()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	testID, err := contracts.NewUUID()
	if err != nil {
		s.metrics.TestSubmissionsFailed.WithLabelValues("internal_error").Inc()
		s.log.Error("failed to generate UUID", "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to initialize test"})
		return
	}

	now := time.Now().UTC()
	job := contracts.LoadTestJob{
		Version:     contracts.ContractVersion,
		TestID:      testID,
		SessionID:   sessionID,
		TestName:    clean.TestName,
		URL:         clean.URL,
		Method:      clean.Method,
		Headers:     clean.Headers,
		Body:        clean.Body,
		Requests:    clean.Requests,
		Concurrency: clean.Concurrency,
		TimeoutMs:   clean.TimeoutMs,
		CreatedAt:   now,
	}

	payloadBytes, err := contracts.MarshalJob(job)
	if err != nil {
		s.metrics.TestSubmissionsFailed.WithLabelValues("serialization_error").Inc()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ownerID := "req-" + testID[:8]
	if err := s.store.CreateTestWithQuotaAndOutbox(c.Request.Context(), sessionID, s.quotaPolicy(), job, s.cfg.KafkaJobsTopic, payloadBytes, ownerID); err != nil {
		var qErr *QuotaError
		if errors.As(err, &qErr) {
			s.metrics.TestSubmissionsFailed.WithLabelValues("quota_exceeded").Inc()
			status := http.StatusTooManyRequests
			if qErr.Code == "SESSION_INVALID" {
				status = http.StatusUnauthorized
			}
			writeAPIError(c, status, qErr.Code, qErr.Message)
			return
		}
		s.metrics.TestSubmissionsFailed.WithLabelValues("db_error").Inc()
		s.log.Error("failed to persist test in postgres", "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to store test"})
		return
	}

	// Cache initial status & metadata in Redis (best-effort)
	s.cache.SetStatus(c.Request.Context(), cache.TestStatusCache{
		TestID:        testID,
		Status:        contracts.StatusQueued,
		TotalRequests: clean.Requests,
		UpdatedAt:     now,
	})
	s.cache.SetJSON(c.Request.Context(), cache.MetadataKey(testID), map[string]any{
		"test_id":     testID,
		"test_name":   clean.TestName,
		"url":         clean.URL,
		"method":      clean.Method,
		"requests":    clean.Requests,
		"concurrency": clean.Concurrency,
		"timeout_ms":  clean.TimeoutMs,
		"created_at":  now,
	}, cache.MetadataTTL)

	// Publish to Kafka under our initial outbox lease; on error release to pending for relay retry.
	queuedViaOutbox := false
	if s.kafkaWriter != nil {
		pubCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		err = s.kafkaWriter.WriteMessages(pubCtx, kafka.Message{
			Key:   []byte(testID),
			Value: payloadBytes,
		})
		cancel()

		if err != nil {
			queuedViaOutbox = true
			_ = s.store.ReleaseOutboxOnError(c.Request.Context(), testID, ownerID, err.Error(), 2*time.Second)
			s.log.Warn("initial kafka publish failed; outbox relay will retry", "test_id", testID, "error", err.Error())
		} else {
			_ = s.store.MarkOutboxPublished(c.Request.Context(), testID, ownerID)
		}
	}

	c.JSON(http.StatusAccepted, gin.H{
		"test_id":        testID,
		"status":         contracts.StatusQueued,
		"message":        "Load test queued",
		"created_at":     now,
		"outbox_pending": queuedViaOutbox,
	})
}

func (s *Server) ListTests(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	resp, err := s.store.ListTests(c.Request.Context(), sessionID, ListTestsQuery{
		Search: c.Query("search"),
		Status: c.Query("status"),
		Sort:   c.DefaultQuery("sort", "newest"),
		Page:   page,
		Limit:  limit,
	})
	if err != nil {
		s.log.Error("list tests failed", "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load tests"})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *Server) GetTest(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid test id"})
		return
	}
	rec, err := s.store.GetTestByID(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("get test failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve test"})
		return
	}
	if rec == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}
	c.JSON(http.StatusOK, rec)
}

func (s *Server) GetTestStatus(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid test id"})
		return
	}

	// PostgreSQL is authoritative for ownership; verify ownership BEFORE touching Redis.
	owned, err := s.store.TestBelongsToSession(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("get test ownership check failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve test status"})
		return
	}
	if !owned {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}

	if cached, ok := s.cache.GetStatus(c.Request.Context(), id); ok {
		c.JSON(http.StatusOK, gin.H{
			"test_id":             cached.TestID,
			"status":              cached.Status,
			"total_requests":      cached.TotalRequests,
			"successful_requests": cached.SuccessfulRequests,
			"failed_requests":     cached.FailedRequests,
			"error_message":       cached.ErrorMessage,
			"started_at":          cached.StartedAt,
			"completed_at":        cached.CompletedAt,
			"updated_at":          cached.UpdatedAt,
			"elapsed_ms":          computeElapsedMs(cached.StartedAt, cached.CompletedAt),
			"cache_source":        "redis",
		})
		return
	}

	rec, err := s.store.GetTestByID(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("get test status fallback failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve test status"})
		return
	}
	if rec == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}

	st := cache.TestStatusCache{
		TestID:             rec.TestID,
		Status:             rec.Status,
		TotalRequests:      rec.TotalRequests,
		SuccessfulRequests: rec.SuccessfulRequests,
		FailedRequests:     rec.FailedRequests,
		ErrorMessage:       rec.ErrorMessage,
		StartedAt:          rec.StartedAt,
		CompletedAt:        rec.CompletedAt,
		UpdatedAt:          time.Now().UTC(),
	}
	s.cache.SetStatus(c.Request.Context(), st)

	c.JSON(http.StatusOK, gin.H{
		"test_id":             rec.TestID,
		"status":              rec.Status,
		"total_requests":      rec.TotalRequests,
		"successful_requests": rec.SuccessfulRequests,
		"failed_requests":     rec.FailedRequests,
		"error_message":       rec.ErrorMessage,
		"started_at":          rec.StartedAt,
		"completed_at":        rec.CompletedAt,
		"updated_at":          st.UpdatedAt,
		"elapsed_ms":          computeElapsedMs(rec.StartedAt, rec.CompletedAt),
		"cache_source":        "postgres",
	})
}

func (s *Server) GetTestResults(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid test id"})
		return
	}

	owned, err := s.store.TestBelongsToSession(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("get test results ownership check failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve test results"})
		return
	}
	if !owned {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}

	var cached TestResultRecord
	if s.cache.GetJSON(c.Request.Context(), cache.ResultKey(id), &cached) {
		c.JSON(http.StatusOK, cached)
		return
	}

	res, err := s.store.GetResultByTestID(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("get test results failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve test results"})
		return
	}
	if res == nil {
		rec, err := s.store.GetTestByID(c.Request.Context(), id, sessionID)
		if err != nil || rec == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "results not available yet", "status": rec.Status})
		return
	}

	s.cache.SetJSON(c.Request.Context(), cache.ResultKey(id), res, cache.ResultTTL)
	c.JSON(http.StatusOK, res)
}

func (s *Server) CancelTest(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid test id"})
		return
	}

	rec, updated, err := s.store.CancelTest(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("cancel test failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to cancel test"})
		return
	}
	if rec == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}

	if updated {
		s.cache.SetStatus(c.Request.Context(), cache.TestStatusCache{
			TestID:        rec.TestID,
			Status:        contracts.StatusCancelled,
			TotalRequests: rec.TotalRequests,
			ErrorMessage:  rec.ErrorMessage,
			StartedAt:     rec.StartedAt,
			CompletedAt:   rec.CompletedAt,
			UpdatedAt:     time.Now().UTC(),
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"test_id":   rec.TestID,
		"status":    rec.Status,
		"cancelled": updated,
	})
}

func (s *Server) DeleteTest(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid test id"})
		return
	}

	deleted, err := s.store.DeleteTest(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("delete test failed", "test_id", id, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete test"})
		return
	}
	if !deleted {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}

	s.cache.InvalidateTest(c.Request.Context(), id)
	c.JSON(http.StatusOK, gin.H{
		"deleted": true,
		"test_id": id,
	})
}

func (s *Server) GetSummary(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	summary, err := s.store.GetSummary(c.Request.Context(), sessionID)
	if err != nil {
		s.log.Error("get summary failed", "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load dashboard summary"})
		return
	}
	c.JSON(http.StatusOK, summary)
}

func (s *Server) GetConfig(c *gin.Context) {
	limits := s.effectiveTestValidationLimits()
	quota := s.quotaPolicy()
	c.JSON(http.StatusOK, gin.H{
		"max_requests":                        limits.MaxRequests,
		"max_concurrency":                     limits.MaxConcurrency,
		"default_timeout_ms":                  limits.DefaultTimeoutMs,
		"max_timeout_ms":                      limits.MaxTimeoutMs,
		"max_body_bytes":                      limits.MaxBodyBytes,
		"allow_private_targets":               limits.AllowPrivateTargets,
		"allow_3xx_success":                   s.cfg.Allow3xxSuccess,
		"supported_methods":                   []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
		"anonymous_max_active_tests":          quota.MaxActiveTests,
		"anonymous_max_tests_per_hour":        quota.MaxTestsPerHour,
		"anonymous_max_bulk_tests_per_hour":   quota.MaxBulkTestsHour,
		"anonymous_max_bulk_items":            quota.MaxBulkItems,
		"anonymous_max_requests_per_test":     limits.MaxRequests,
		"anonymous_max_concurrency":           limits.MaxConcurrency,
		"anonymous_max_test_duration_seconds": limits.MaxTimeoutMs / 1000,
		"global_max_active_tests":             quota.GlobalMaxActiveTests,
		"disable_new_tests":                   s.cfg.DisableNewTests,
		"disable_ai_analysis":                 s.cfg.DisableAIAnalysis,
	})
}

func (s *Server) GetLegacyResults(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	items, err := s.store.GetLegacyResults(c.Request.Context(), sessionID, 50)
	if err != nil {
		s.log.Error("get legacy results failed", "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}
	c.JSON(http.StatusOK, items)
}

type workspaceRequestPayload struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body"`
	TimeoutMs int               `json:"timeout_ms"`
}

func (s *Server) ExecuteWorkspaceRequest(c *gin.Context) {
	if _, ok := sessionIDFromContext(c); !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	var req workspaceRequestPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON request body"})
		return
	}

	limits := s.effectiveTestValidationLimits()
	clean, err := validate.ValidateTestInput(c.Request.Context(), validate.TestInput{
		URL:         req.URL,
		Method:      req.Method,
		Headers:     req.Headers,
		Body:        req.Body,
		Requests:    1,
		Concurrency: 1,
		TimeoutMs:   req.TimeoutMs,
	}, validate.Limits{
		MaxRequests:         1,
		MaxConcurrency:      1,
		DefaultTimeoutMs:    limits.DefaultTimeoutMs,
		MaxTimeoutMs:        limits.MaxTimeoutMs,
		MaxBodyBytes:        limits.MaxBodyBytes,
		AllowPrivateTargets: limits.AllowPrivateTargets,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Duration(clean.TimeoutMs)*time.Millisecond)
	defer cancel()

	var bodyReader io.Reader
	if clean.Body != "" && (clean.Method == "POST" || clean.Method == "PUT" || clean.Method == "PATCH" || clean.Method == "DELETE") {
		bodyReader = strings.NewReader(clean.Body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, clean.Method, clean.URL, bodyReader)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to build request"})
		return
	}
	for k, v := range clean.Headers {
		httpReq.Header.Set(k, v)
	}

	start := time.Now()
	resp, err := s.httpClient.Do(httpReq)
	elapsedMs := float64(time.Since(start).Nanoseconds()) / 1e6
	if err != nil {
		if errors.Is(err, validate.ErrSSRFBlocked) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":       "target or redirect blocked by SSRF policy",
				"duration_ms": elapsedMs,
			})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{
			"error":       "upstream request failed",
			"duration_ms": elapsedMs,
		})
		return
	}
	defer resp.Body.Close()

	const maxPreviewBytes = 512 * 1024
	limited := io.LimitReader(resp.Body, maxPreviewBytes+1)
	rawBody, err := io.ReadAll(limited)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed reading upstream response"})
		return
	}

	truncated := false
	if len(rawBody) > maxPreviewBytes {
		rawBody = rawBody[:maxPreviewBytes]
		truncated = true
	}

	respHeaders := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		respHeaders[k] = strings.Join(vals, ", ")
	}

	c.JSON(http.StatusOK, gin.H{
		"status_code": resp.StatusCode,
		"status_text": resp.Status,
		"duration_ms": elapsedMs,
		"headers":     respHeaders,
		"body":        string(rawBody),
		"size_bytes":  len(rawBody),
		"truncated":   truncated,
	})
}

func (s *Server) ProxyAnalyze(c *gin.Context) {
	if c.Request.Method == http.MethodPost && s.cfg != nil && s.cfg.DisableAIAnalysis {
		writeAPIError(c, http.StatusServiceUnavailable, "AI_ANALYSIS_TEMPORARILY_DISABLED", "AI analysis is temporarily paused for maintenance. Existing test results remain available.")
		return
	}
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	testID := c.Param("test_id")
	if !contracts.IsValidUUID(testID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid test id"})
		return
	}

	// Enforce anonymous session ownership BEFORE invoking the internal AI Analyzer service.
	owned, err := s.store.TestBelongsToSession(c.Request.Context(), testID, sessionID)
	if err != nil {
		s.log.Error("analyze ownership check failed", "test_id", testID, "error", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to verify test ownership"})
		return
	}
	if !owned {
		c.JSON(http.StatusNotFound, gin.H{"error": "test not found"})
		return
	}

	target := s.cfg.AIAnalyzerURL + "/api/v1/analyze/" + testID
	var reqBody io.Reader
	if c.Request.Method == http.MethodPost {
		raw, _ := io.ReadAll(io.LimitReader(c.Request.Body, 16*1024))
		reqBody = bytes.NewReader(raw)
	}

	proxyReq, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, target, reqBody)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build analyzer request"})
		return
	}
	proxyReq.Header.Set("Content-Type", "application/json")
	if s.cfg.InternalServiceSecret != "" {
		proxyReq.Header.Set("X-Internal-Service-Key", s.cfg.InternalServiceSecret)
	}

	resp, err := s.aiClient.Do(proxyReq)
	if err != nil {
		s.log.Warn("ai-analyzer unreachable", "test_id", testID, "error", err.Error())
		c.JSON(http.StatusBadGateway, gin.H{"error": "AI analyzer service unavailable"})
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed to read AI analyzer response"})
		return
	}

	c.Data(resp.StatusCode, "application/json", body)
}

// Live is a fast process liveness probe independent of downstream dependencies.
func (s *Server) Live(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "alive"})
}

func (s *Server) Health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()

	var pgErr, redisErr, kafkaErr, aiErr error
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); pgErr = db.HealthCheck(ctx, s.store.db) }()
	go func() { defer wg.Done(); redisErr = s.cache.HealthCheck(ctx) }()
	go func() { defer wg.Done(); kafkaErr = s.checkKafka(ctx) }()
	go func() { defer wg.Done(); aiErr = s.checkAIAnalyzer(ctx) }()
	wg.Wait()

	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
		"dependencies": gin.H{
			"postgres":    statusObj(pgErr),
			"redis":       statusObj(redisErr),
			"kafka":       statusObj(kafkaErr),
			"ai_analyzer": statusObj(aiErr),
		},
	})
}

func (s *Server) Ready(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()

	var pgErr, redisErr, kafkaErr error
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); pgErr = db.HealthCheck(ctx, s.store.db) }()
	go func() { defer wg.Done(); redisErr = s.cache.HealthCheck(ctx) }()
	go func() {
		defer wg.Done()
		kafkaErr = kafkautil.CheckReady(ctx, s.cfg.KafkaBrokers, s.cfg.KafkaJobsTopic)
	}()
	wg.Wait()

	ready := pgErr == nil && kafkaErr == nil
	code := http.StatusOK
	status := "ready"
	if !ready {
		code = http.StatusServiceUnavailable
		status = "not_ready"
	}

	redisStatus := statusObj(redisErr)
	if redisErr != nil {
		redisStatus = gin.H{"status": "degraded"}
	}

	c.JSON(code, gin.H{
		"status": status,
		"dependencies": gin.H{
			"postgres": statusObj(pgErr),
			"redis":    redisStatus,
			"kafka":    statusObj(kafkaErr),
		},
	})
}

func (s *Server) checkKafka(ctx context.Context) error {
	return kafkautil.CheckTCP(ctx, s.cfg.KafkaBrokers)
}

func (s *Server) checkAIAnalyzer(ctx context.Context) error {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, s.cfg.AIAnalyzerURL+"/ready", nil)
	if err != nil {
		return err
	}
	resp, err := s.aiClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("ai-analyzer returned status %d", resp.StatusCode)
	}
	return nil
}

func statusObj(err error) gin.H {
	if err == nil {
		return gin.H{"status": "up"}
	}
	return gin.H{"status": "down"}
}

func computeElapsedMs(started, completed *time.Time) int64 {
	if started == nil {
		return 0
	}
	end := time.Now().UTC()
	if completed != nil {
		end = *completed
	}
	ms := end.Sub(*started).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}
