package metrics

import (
	"math"
	"testing"
	"time"
)

func TestPercentileSorted(t *testing.T) {
	data := []float64{10, 20, 30, 40, 50}
	if got := PercentileSorted(data, 0.50); got != 30 {
		t.Errorf("P50 expected 30, got %v", got)
	}
	if got := PercentileSorted(data, 0.90); math.Abs(got-46) > 1e-6 {
		t.Errorf("P90 expected 46, got %v", got)
	}
	if got := PercentileSorted(data, 0.95); math.Abs(got-48) > 1e-6 {
		t.Errorf("P95 expected 48, got %v", got)
	}
	if got := PercentileSorted(nil, 0.95); got != 0 {
		t.Errorf("empty percentile expected 0, got %v", got)
	}
}

func TestCalculate_ExcludesFailedLatenciesAndComputesCounts(t *testing.T) {
	outcomes := []RequestOutcome{
		{Duration: 100 * time.Millisecond, StatusCode: 200, Success: true},
		{Duration: 200 * time.Millisecond, StatusCode: 200, Success: true},
		{Duration: 300 * time.Millisecond, StatusCode: 201, Success: true},
		{Duration: 5 * time.Millisecond, StatusCode: 500, Success: false, ErrorReason: "http_500"},
		{Duration: 10 * time.Second, StatusCode: 0, Success: false, ErrorReason: "timeout"},
	}

	res := Calculate("11111111-1111-4111-8111-111111111111", "https://example.com", outcomes, 2*time.Second, false)

	if res.TotalRequests != 5 {
		t.Fatalf("expected 5 total requests, got %d", res.TotalRequests)
	}
	if res.SuccessfulRequests != 3 || res.FailedRequests != 2 {
		t.Fatalf("expected 3 success / 2 failed, got %d / %d", res.SuccessfulRequests, res.FailedRequests)
	}
	if res.AverageLatencyMs != 200 {
		t.Errorf("expected AverageLatencyMs 200 (excluding failed requests), got %v", res.AverageLatencyMs)
	}
	if res.MinLatencyMs != 100 || res.MaxLatencyMs != 300 {
		t.Errorf("expected min 100 max 300, got %v / %v", res.MinLatencyMs, res.MaxLatencyMs)
	}
	if res.ErrorRate != 40 {
		t.Errorf("expected error rate 40%%, got %v", res.ErrorRate)
	}
	if res.RPS != 2.5 {
		t.Errorf("expected RPS 2.5, got %v", res.RPS)
	}
	if res.StatusCodes["200"] != 2 || res.StatusCodes["500"] != 1 {
		t.Errorf("unexpected status codes: %+v", res.StatusCodes)
	}
}

func TestCalculate_AllFailedZeroDivisionSafe(t *testing.T) {
	outcomes := []RequestOutcome{
		{Duration: 10 * time.Millisecond, StatusCode: 503, Success: false, ErrorReason: "http_503"},
	}
	res := Calculate("11111111-1111-4111-8111-111111111111", "https://example.com", outcomes, 0, false)
	if res.AverageLatencyMs != 0 || res.P95LatencyMs != 0 || res.RPS != 0 || res.ErrorRate != 100 {
		t.Fatalf("unexpected all-failed metrics: %+v", res)
	}
}
