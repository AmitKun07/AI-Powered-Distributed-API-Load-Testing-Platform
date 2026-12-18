package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"shared/config"
	"shared/logging"
)

func newTestServer() *Server {
	reg := prometheus.NewRegistry()
	return &Server{
		cfg: &config.Config{
			MaxRequests:         1000,
			MaxConcurrency:      100,
			DefaultTimeoutMs:    5000,
			MaxTimeoutMs:        30000,
			MaxBodyBytes:        1024,
			AllowPrivateTargets: false,
			Allow3xxSuccess:     false,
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
}

func TestCreateTestValidationRejectsSSRFAndInvalidInputs(t *testing.T) {
	srv := newTestServer()
	router := buildRouter(srv)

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
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("case %s: expected 400, got %d (%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestUUIDValidationOnTestEndpoints(t *testing.T) {
	srv := newTestServer()
	router := buildRouter(srv)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/tests/not-a-uuid"},
		{http.MethodGet, "/api/v1/tests/not-a-uuid/status"},
		{http.MethodGet, "/api/v1/tests/not-a-uuid/results"},
		{http.MethodPost, "/api/v1/tests/not-a-uuid/cancel"},
	}

	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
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
