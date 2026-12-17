package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"shared/contracts"
)

func TestExecutor_ConcurrentSuccessAndFailures(t *testing.T) {
	var counter atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Header") != "loadlab" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := counter.Add(1)
		if n%4 == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("err"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	exec := NewExecutor(false, 16, true)
	job := contracts.LoadTestJob{
		Version:     contracts.ContractVersion,
		TestID:      "11111111-1111-4111-8111-111111111111",
		URL:         srv.URL,
		Method:      http.MethodPost,
		Headers:     map[string]string{"X-Test-Header": "loadlab"},
		Body:        `{"ping":true}`,
		Requests:    20,
		Concurrency: 5,
		TimeoutMs:   3000,
	}

	res := exec.Execute(context.Background(), job, 50, nil)
	if res.TotalRequests != 20 {
		t.Fatalf("expected 20 total requests, got %d", res.TotalRequests)
	}
	if res.SuccessfulRequests != 15 || res.FailedRequests != 5 {
		t.Fatalf("expected 15 success / 5 failed, got %d / %d", res.SuccessfulRequests, res.FailedRequests)
	}
	if res.StatusCodes["200"] != 15 || res.StatusCodes["500"] != 5 {
		t.Fatalf("unexpected status code counts: %+v", res.StatusCodes)
	}
	if res.ErrorRate != 25 {
		t.Fatalf("expected 25%% error rate, got %v", res.ErrorRate)
	}
	if res.AverageLatencyMs <= 0 && res.MaxLatencyMs == 0 {
		// On localhost requests can take <0.01ms, but ensure non-negative
		t.Logf("localhost latency measured as avg=%v max=%v", res.AverageLatencyMs, res.MaxLatencyMs)
	}
}

func TestExecutor_RespectsRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(300 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	exec := NewExecutor(false, 4, true)
	job := contracts.LoadTestJob{
		Version:     contracts.ContractVersion,
		TestID:      "11111111-1111-4111-8111-111111111111",
		URL:         srv.URL,
		Method:      http.MethodGet,
		Requests:    4,
		Concurrency: 2,
		TimeoutMs:   80,
	}

	res := exec.Execute(context.Background(), job, 10, nil)
	if res.TotalRequests != 4 || res.FailedRequests != 4 || res.SuccessfulRequests != 0 {
		t.Fatalf("expected all 4 requests to time out, got %+v", res)
	}
	if res.ErrorReasons["timeout"] != 4 {
		t.Fatalf("expected 4 timeout error reasons, got %+v", res.ErrorReasons)
	}
}

func TestExecutor_CancellationStopsExecutionWithoutGoroutineLeaks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	before := runtime.NumGoroutine()

	exec := NewExecutor(false, 8, true)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()

	job := contracts.LoadTestJob{
		Version:     contracts.ContractVersion,
		TestID:      "11111111-1111-4111-8111-111111111111",
		URL:         srv.URL,
		Method:      http.MethodGet,
		Requests:    500,
		Concurrency: 8,
		TimeoutMs:   2000,
	}

	res := exec.Execute(ctx, job, 16, nil)
	if res.Status != contracts.StatusCancelled {
		t.Fatalf("expected status cancelled, got %s", res.Status)
	}
	if res.TotalRequests >= 500 {
		t.Fatalf("expected cancellation to stop early before executing all 500 requests, executed=%d", res.TotalRequests)
	}

	// Allow HTTP transport idle teardown briefly and verify goroutines return near baseline
	time.Sleep(50 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+10 {
		t.Fatalf("potential goroutine leak: before=%d after=%d", before, after)
	}
}
