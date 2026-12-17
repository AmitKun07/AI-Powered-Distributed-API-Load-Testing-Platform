package main

import (
	"testing"
	"time"

	"shared/contracts"
)

func TestParseMetricsMessage_ValidAndInvalid(t *testing.T) {
	validPayload := contracts.MetricsPayload{
		Version:            contracts.ContractVersion,
		TestID:             "11111111-1111-4111-8111-111111111111",
		URL:                "https://example.com",
		Status:             contracts.StatusCompleted,
		TotalRequests:      10,
		SuccessfulRequests: 8,
		FailedRequests:     2,
		AverageLatencyMs:   55.5,
		P50LatencyMs:       50.0,
		P90LatencyMs:       80.0,
		P95LatencyMs:       90.0,
		P99LatencyMs:       100.0,
		MinLatencyMs:       20.0,
		MaxLatencyMs:       110.0,
		RPS:                12.5,
		ErrorRate:          20.0,
		StatusCodes:        map[string]int{"200": 8, "500": 2},
		CompletedAt:        time.Now().UTC(),
	}

	raw, err := contracts.MarshalMetrics(validPayload)
	if err != nil {
		t.Fatalf("MarshalMetrics error: %v", err)
	}

	parsed, err := parseMetricsMessage(raw)
	if err != nil {
		t.Fatalf("parseMetricsMessage failed: %v", err)
	}
	if parsed.TestID != validPayload.TestID || parsed.AverageLatencyMs != 55.5 {
		t.Fatalf("unexpected parsed payload: %+v", parsed)
	}

	if _, err := parseMetricsMessage([]byte(`{"test_id":"bad"}`)); err == nil {
		t.Fatalf("expected invalid payload to fail")
	}

	if _, err := parseMetricsMessage([]byte(`{"version":"v1","test_id":"11111111-1111-4111-8111-111111111111","url":"https://example.com","status":"completed","total_requests":10,"successful_requests":5,"failed_requests":2}`)); err == nil {
		t.Fatalf("expected inconsistent total_requests count to fail")
	}
}
