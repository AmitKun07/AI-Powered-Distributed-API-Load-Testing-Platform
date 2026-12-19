package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"shared/config"
	"shared/contracts"
	"shared/logging"
)

func newTestServer() *Server {
	reg := prometheus.NewRegistry()
	return &Server{
		cfg: &config.Config{
			MaxRequests:                  1000,
			MaxConcurrency:               100,
			DefaultTimeoutMs:             5000,
			MaxTimeoutMs:                 30000,
			MaxBodyBytes:                 1024,
			AllowPrivateTargets:          false,
			Allow3xxSuccess:              false,
			FrontendOrigins:              []string{"http://localhost:5173"},
			AnonymousSessionTTLDays:      30,
			CookieName:                   "anonymous_session",
			CookieSecure:                 false,
			CookieSameSite:               "lax",
			AnonymousMaxActiveTests:      2,
			AnonymousMaxTestsPerHour:     10,
			AnonymousMaxBulkTestsPerHour: 3,
			AnonymousMaxRequestsPerTest:  1000,
			AnonymousMaxConcurrency:      10,
			AnonymousMaxTestDurationSecs: 30,
			AnonymousMaxBulkItems:        5,
			AnonymousRateLimitPerMin:     30,
		},
		log:     logging.New("api-gateway-test", "error"),
		metrics: NewGatewayMetrics(reg),
	}
}

func TestGetConfigEndpoint(t *testing.T) {
	srv := newTestServer()
	router := buildRouter(srv)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if int(body["max_requests"].(float64)) != 1000 {
		t.Errorf("expected max_requests 1000, got %v", body["max_requests"])
	}
	if int(body["anonymous_max_bulk_items"].(float64)) != 5 {
		t.Errorf("expected anonymous_max_bulk_items 5, got %v", body["anonymous_max_bulk_items"])
	}
}

func TestCreateTestValidationRejectsSSRFAndInvalidInputs(t *testing.T) {
	srv := newTestServer()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/v1/tests", func(c *gin.Context) {
		sid, _ := contracts.NewUUID()
		c.Set(sessionContextKey, sid)
		srv.CreateTest(c)
	})

	cases := []struct {
		name    string
		payload string
	}{
		{"invalid json", `{`},
		{"localhost blocked", `{"url":"http://localhost:8080/test","requests":10,"concurrency":2}`},
		{"metadata ip blocked", `{"url":"http://169.254.169.254/latest/meta-data","requests":10,"concurrency":2}`},
		{"zero concurrency", `{"url":"https://example.com","requests":10,"concurrency":0}`},
		{"exceeds max requests", `{"url":"https://example.com","requests":50000,"concurrency":10}`},
		{"invalid method", `{"url":"https://example.com","method":"CONNECT","requests":10,"concurrency":2}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewBufferString(tc.payload))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("case %s: expected 400, got %d (%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCSRFOriginMiddlewareRejectsCrossSiteRequests(t *testing.T) {
	srv := newTestServer()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/mutate", srv.RequireCSRFOrigin(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// Disallowed Origin
	reqBadOrigin := httptest.NewRequest(http.MethodPost, "http://localhost:8080/mutate", nil)
	reqBadOrigin.Header.Set("Origin", "https://evil.example.com")
	recBadOrigin := httptest.NewRecorder()
	r.ServeHTTP(recBadOrigin, reqBadOrigin)
	if recBadOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", recBadOrigin.Code)
	}

	// Disallowed Sec-Fetch-Site
	reqCrossSite := httptest.NewRequest(http.MethodPost, "http://localhost:8080/mutate", nil)
	reqCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	recCrossSite := httptest.NewRecorder()
	r.ServeHTTP(recCrossSite, reqCrossSite)
	if recCrossSite.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Sec-Fetch-Site, got %d", recCrossSite.Code)
	}

	// Allowed Frontend Origin
	reqGoodOrigin := httptest.NewRequest(http.MethodPost, "http://localhost:8080/mutate", nil)
	reqGoodOrigin.Header.Set("Origin", "http://localhost:5173")
	recGoodOrigin := httptest.NewRecorder()
	r.ServeHTTP(recGoodOrigin, reqGoodOrigin)
	if recGoodOrigin.Code != http.StatusOK {
		t.Fatalf("expected 200 for allowed origin, got %d", recGoodOrigin.Code)
	}
}

func TestProtectedEndpointsRejectMissingSessionCookie(t *testing.T) {
	srv := newTestServer()
	router := buildRouter(srv)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/tests"},
		{http.MethodGet, "/api/v1/summary"},
		{http.MethodPost, "/api/v1/tests"},
		{http.MethodGet, "/api/v1/bulk-tests"},
		{http.MethodPost, "/api/v1/bulk-tests"},
		{http.MethodDelete, "/api/v1/tests/11111111-1111-4111-8111-111111111111"},
	}

	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: expected 401/503 without session, got %d", ep.method, ep.path, rec.Code)
		}
	}
}

func TestUUIDValidationOnTestEndpoints(t *testing.T) {
	srv := newTestServer()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	auth := func(c *gin.Context) {
		sid, _ := contracts.NewUUID()
		c.Set(sessionContextKey, sid)
		c.Next()
	}
	r.GET("/api/v1/tests/:id", auth, srv.GetTest)
	r.GET("/api/v1/tests/:id/status", auth, srv.GetTestStatus)
	r.GET("/api/v1/tests/:id/results", auth, srv.GetTestResults)
	r.POST("/api/v1/tests/:id/cancel", auth, srv.CancelTest)
	r.DELETE("/api/v1/tests/:id", auth, srv.DeleteTest)
	r.GET("/api/v1/bulk-tests/:id", auth, srv.GetBulkTestHandler)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/tests/not-a-uuid"},
		{http.MethodGet, "/api/v1/tests/not-a-uuid/status"},
		{http.MethodGet, "/api/v1/tests/not-a-uuid/results"},
		{http.MethodPost, "/api/v1/tests/not-a-uuid/cancel"},
		{http.MethodDelete, "/api/v1/tests/not-a-uuid"},
		{http.MethodGet, "/api/v1/bulk-tests/not-a-uuid"},
	}

	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s: expected 400 for invalid UUID, got %d", ep.method, ep.path, rec.Code)
		}
	}
}

func TestLivenessAndReadinessSeparation(t *testing.T) {
	srv := newTestServer()
	srv.store = &Store{db: nil}
	router := buildRouter(srv)

	// /live must succeed even when DB/Kafka are nil/unavailable
	liveReq := httptest.NewRequest(http.MethodGet, "/live", nil)
	liveRec := httptest.NewRecorder()
	router.ServeHTTP(liveRec, liveReq)
	if liveRec.Code != http.StatusOK {
		t.Fatalf("expected /live 200, got %d", liveRec.Code)
	}

	// /ready must return 503 when DB is nil/down
	readyReq := httptest.NewRequest(http.MethodGet, "/ready", nil)
	readyRec := httptest.NewRecorder()
	router.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /ready 503 when DB unavailable, got %d", readyRec.Code)
	}
}
