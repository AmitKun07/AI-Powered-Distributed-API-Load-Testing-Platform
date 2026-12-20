package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"shared/config"
	"shared/logging"
)

func newTestGatewayServer(cfg *config.Config) *Server {
	reg := prometheus.NewRegistry()
	return &Server{
		cfg:         cfg,
		rateLimiter: NewSessionRateLimiter(nil, time.Minute),
		log:         logging.New("api-gateway-test", "error"),
		metrics:     NewGatewayMetrics(reg),
	}
}

func TestKillSwitchesReturn503WithoutBlockingConfigOrLive(t *testing.T) {
	cfg := &config.Config{
		DisableNewTests:        true,
		DisableAIAnalysis:      true,
		GlobalMaxActiveTests:   10,
		AnonymousMaxBulkItems:  5,
		AnonymousMaxBulkTestsPerHour: 3,
		MaxRequests:            1000,
		MaxConcurrency:         10,
		DefaultTimeoutMs:       5000,
		MaxTimeoutMs:           30000,
		MaxBodyBytes:           1024,
	}
	srv := newTestGatewayServer(cfg)
	router := buildRouter(srv)

	// 1. Direct handler invocation checks (bypass session middleware DB lookup)
	for _, tc := range []struct {
		name     string
		method   string
		path     string
		handler  gin.HandlerFunc
		wantCode string
	}{
		{"CreateTest disabled", http.MethodPost, "/api/v1/tests", srv.CreateTest, "TESTS_TEMPORARILY_DISABLED"},
		{"CreateBulkTest disabled", http.MethodPost, "/api/v1/bulk-tests", srv.CreateBulkTest, "TESTS_TEMPORARILY_DISABLED"},
		{"ProxyAnalyze POST disabled", http.MethodPost, "/api/v1/analyze/11111111-1111-4111-8111-111111111111", srv.ProxyAnalyze, "AI_ANALYSIS_TEMPORARILY_DISABLED"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
		tc.handler(c)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: expected 503, got %d (%s)", tc.name, w.Code, w.Body.String())
		}
		var body struct {
			Success bool `json:"success"`
			Error   struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: invalid JSON: %v", tc.name, err)
		}
		if body.Success || body.Error.Code != tc.wantCode {
			t.Fatalf("%s: expected error code %s, got %+v", tc.name, tc.wantCode, body)
		}
	}

	// 2. Dashboard / live / config remain accessible
	wLive := httptest.NewRecorder()
	router.ServeHTTP(wLive, httptest.NewRequest(http.MethodGet, "/live", nil))
	if wLive.Code != http.StatusOK {
		t.Fatalf("expected /live 200, got %d", wLive.Code)
	}

	wCfg := httptest.NewRecorder()
	router.ServeHTTP(wCfg, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if wCfg.Code != http.StatusOK {
		t.Fatalf("expected /api/v1/config 200, got %d", wCfg.Code)
	}
	var cfgResp map[string]any
	if err := json.Unmarshal(wCfg.Body.Bytes(), &cfgResp); err != nil {
		t.Fatalf("config JSON error: %v", err)
	}
	if cfgResp["disable_new_tests"] != true || cfgResp["disable_ai_analysis"] != true {
		t.Fatalf("expected kill switches reflected in /api/v1/config, got %+v", cfgResp)
	}
}

func TestCSRFAndIPRateLimitWithTrustedProxies(t *testing.T) {
	cfg := &config.Config{
		FrontendOrigins:                  []string{"https://loadtest-ai.vercel.app"},
		TrustedProxies:                   []string{"172.16.0.0/12"},
		AnonymousSessionCreateRatePerMin: 2,
		IPRateLimitPerMin:                2,
		GatewayReplicas:                  1,
	}
	srv := newTestGatewayServer(cfg)
	router := buildRouter(srv)

	// 1. Cross-site request blocked by RequireCSRFOrigin
	reqCross := httptest.NewRequest(http.MethodPost, "/api/v1/session/anonymous", nil)
	reqCross.RemoteAddr = "172.18.0.5:12345"
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCross.Header.Set("Origin", "https://evil.example.com")
	wCross := httptest.NewRecorder()
	router.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("expected cross-site 403, got %d", wCross.Code)
	}

	// 2. Spoofed X-Forwarded-For from UNTRUSTED remote IP must share one bucket (not bypass limit)
	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/session/anonymous", nil)
		req.RemoteAddr = "198.51.100.25:44444"
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Origin", "https://loadtest-ai.vercel.app")
		req.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('0'+i)))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if i <= 2 && w.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d from untrusted remote should not be rate limited yet", i)
		}
		if i == 3 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 3rd spoofed-XFF request from same untrusted IP to be 429, got %d", w.Code)
		}
	}

	// 3. Distinct X-Forwarded-For from TRUSTED proxy (Caddy Docker subnet) gets distinct buckets
	for _, clientIP := range []string{"203.0.113.10", "203.0.113.11"} {
		for i := 1; i <= 2; i++ {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/session/anonymous", nil)
			req.RemoteAddr = "172.18.0.5:55555"
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("Origin", "https://loadtest-ai.vercel.app")
			req.Header.Set("X-Forwarded-For", clientIP)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code == http.StatusTooManyRequests {
				t.Fatalf("trusted proxy client %s request %d should not be rate limited yet", clientIP, i)
			}
			// Reaches CreateAnonymousSession (503 because nil DB in unit test, NOT 403/429)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected same-origin Vercel request to pass CSRF/RL and hit handler (503), got %d", w.Code)
			}
		}
	}
}
