package contracts

import (
	"testing"
	"time"
)

func TestUUIDGenerationAndValidation(t *testing.T) {
	id, err := NewUUID()
	if err != nil {
		t.Fatalf("NewUUID error: %v", err)
	}
	if !IsValidUUID(id) {
		t.Fatalf("generated UUID %q failed IsValidUUID", id)
	}
	if IsValidUUID("not-a-uuid") {
		t.Fatalf("expected invalid UUID to fail")
	}
}

func TestJobRoundTripSerialization(t *testing.T) {
	id, _ := NewUUID()
	job := LoadTestJob{
		TestID:      id,
		TestName:    "smoke",
		URL:         "https://example.com/health",
		Method:      "POST",
		Headers:     map[string]string{"Authorization": "Bearer abc"},
		Body:        `{"ok":true}`,
		Requests:    100,
		Concurrency: 10,
		TimeoutMs:   5000,
		CreatedAt:   time.Now().UTC().Truncate(time.Second),
	}

	raw, err := MarshalJob(job)
	if err != nil {
		t.Fatalf("MarshalJob error: %v", err)
	}

	decoded, err := UnmarshalJob(raw)
	if err != nil {
		t.Fatalf("UnmarshalJob error: %v", err)
	}
	if decoded.Version != ContractVersion || decoded.TestID != id || decoded.Method != "POST" || decoded.Requests != 100 {
		t.Fatalf("decoded job mismatch: %+v", decoded)
	}
}

func TestMetricsRoundTripSerialization(t *testing.T) {
	id, _ := NewUUID()
	m := MetricsPayload{
		TestID:             id,
		URL:                "https://example.com",
		Status:             StatusCompleted,
		TotalRequests:      100,
		SuccessfulRequests: 95,
		FailedRequests:     5,
		AverageLatencyMs:   42.5,
		P50LatencyMs:       40.0,
		P90LatencyMs:       60.0,
		P95LatencyMs:       80.0,
		P99LatencyMs:       120.0,
		MinLatencyMs:       10.0,
		MaxLatencyMs:       150.0,
		RPS:                50.5,
		ErrorRate:          5.0,
		DurationMs:         1980.0,
		StatusCodes:        map[string]int{"200": 95, "500": 5},
		ErrorReasons:       map[string]int{"http_500": 5},
		CompletedAt:        time.Now().UTC().Truncate(time.Second),
	}

	raw, err := MarshalMetrics(m)
	if err != nil {
		t.Fatalf("MarshalMetrics error: %v", err)
	}

	decoded, err := UnmarshalMetrics(raw)
	if err != nil {
		t.Fatalf("UnmarshalMetrics error: %v", err)
	}
	if decoded.TestID != id || decoded.SuccessfulRequests != 95 || decoded.StatusCodes["200"] != 95 {
		t.Fatalf("decoded metrics mismatch: %+v", decoded)
	}
}
