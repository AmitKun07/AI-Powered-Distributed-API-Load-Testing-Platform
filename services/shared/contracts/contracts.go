package contracts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// ContractVersion identifies the current Kafka message schema version.
	ContractVersion = "v1"

	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// LoadTestJob is the versioned Kafka message published to loadtest-jobs.
type LoadTestJob struct {
	Version     string            `json:"version"`
	TestID      string            `json:"test_id"`
	SessionID   string            `json:"session_id,omitempty"`
	BulkTestID  string            `json:"bulk_test_id,omitempty"`
	TestName    string            `json:"test_name,omitempty"`
	URL         string            `json:"url"`
	Method      string            `json:"method"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        string            `json:"body,omitempty"`
	Requests    int               `json:"requests"`
	Concurrency int               `json:"concurrency"`
	TimeoutMs   int               `json:"timeout_ms"`
	CreatedAt   time.Time         `json:"created_at"`
}

// MetricsPayload is the versioned Kafka message published to metrics.
// All latency metrics are in milliseconds (ms).
type MetricsPayload struct {
	Version            string         `json:"version"`
	TestID             string         `json:"test_id"`
	URL                string         `json:"url"`
	Status             string         `json:"status"`
	ErrorMessage       string         `json:"error_message,omitempty"`
	TotalRequests      int            `json:"total_requests"`
	SuccessfulRequests int            `json:"successful_requests"`
	FailedRequests     int            `json:"failed_requests"`
	AverageLatencyMs   float64        `json:"average_latency_ms"`
	P50LatencyMs       float64        `json:"p50_latency_ms"`
	P90LatencyMs       float64        `json:"p90_latency_ms"`
	P95LatencyMs       float64        `json:"p95_latency_ms"`
	P99LatencyMs       float64        `json:"p99_latency_ms"`
	MinLatencyMs       float64        `json:"min_latency_ms"`
	MaxLatencyMs       float64        `json:"max_latency_ms"`
	RPS                float64        `json:"rps"`
	ErrorRate          float64        `json:"error_rate"`
	DurationMs         float64        `json:"duration_ms"`
	StatusCodes        map[string]int `json:"status_codes"`
	ErrorReasons       map[string]int `json:"error_reasons,omitempty"`
	CompletedAt        time.Time      `json:"completed_at"`
}

// Validate verifies required fields on a LoadTestJob.
func (j LoadTestJob) Validate() error {
	if j.Version != "" && j.Version != ContractVersion {
		return fmt.Errorf("unsupported job contract version %q", j.Version)
	}
	if !IsValidUUID(j.TestID) {
		return fmt.Errorf("invalid test_id %q", j.TestID)
	}
	if strings.TrimSpace(j.URL) == "" {
		return fmt.Errorf("url is required")
	}
	if strings.TrimSpace(j.Method) == "" {
		return fmt.Errorf("method is required")
	}
	if j.Requests <= 0 {
		return fmt.Errorf("requests must be > 0")
	}
	if j.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be > 0")
	}
	if j.TimeoutMs <= 0 {
		return fmt.Errorf("timeout_ms must be > 0")
	}
	return nil
}

// Validate verifies required fields and invariants on a MetricsPayload.
func (m MetricsPayload) Validate() error {
	if m.Version != "" && m.Version != ContractVersion {
		return fmt.Errorf("unsupported metrics contract version %q", m.Version)
	}
	if !IsValidUUID(m.TestID) {
		return fmt.Errorf("invalid test_id %q", m.TestID)
	}
	if strings.TrimSpace(m.URL) == "" {
		return fmt.Errorf("url is required")
	}
	switch m.Status {
	case StatusCompleted, StatusFailed, StatusCancelled:
	default:
		return fmt.Errorf("invalid terminal status %q", m.Status)
	}
	if m.TotalRequests < 0 || m.SuccessfulRequests < 0 || m.FailedRequests < 0 {
		return fmt.Errorf("request counts cannot be negative")
	}
	if m.TotalRequests != m.SuccessfulRequests+m.FailedRequests {
		return fmt.Errorf("total_requests (%d) must equal successful_requests (%d) + failed_requests (%d)",
			m.TotalRequests, m.SuccessfulRequests, m.FailedRequests)
	}
	return nil
}

// MarshalJob serializes a LoadTestJob ensuring the contract version is set.
func MarshalJob(job LoadTestJob) ([]byte, error) {
	if job.Version == "" {
		job.Version = ContractVersion
	}
	if err := job.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(job)
}

// UnmarshalJob deserializes and validates a LoadTestJob.
func UnmarshalJob(data []byte) (LoadTestJob, error) {
	var job LoadTestJob
	if err := json.Unmarshal(data, &job); err != nil {
		return LoadTestJob{}, fmt.Errorf("decode loadtest job: %w", err)
	}
	if job.Version == "" {
		job.Version = ContractVersion
	}
	if job.TimeoutMs == 0 {
		job.TimeoutMs = 10000
	}
	if job.Method == "" {
		job.Method = "GET"
	}
	if err := job.Validate(); err != nil {
		return LoadTestJob{}, err
	}
	return job, nil
}

// MarshalMetrics serializes a MetricsPayload ensuring the contract version is set.
func MarshalMetrics(m MetricsPayload) ([]byte, error) {
	if m.Version == "" {
		m.Version = ContractVersion
	}
	if m.StatusCodes == nil {
		m.StatusCodes = map[string]int{}
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

// UnmarshalMetrics deserializes and validates a MetricsPayload.
func UnmarshalMetrics(data []byte) (MetricsPayload, error) {
	var m MetricsPayload
	if err := json.Unmarshal(data, &m); err != nil {
		return MetricsPayload{}, fmt.Errorf("decode metrics payload: %w", err)
	}
	if m.Version == "" {
		m.Version = ContractVersion
	}
	if m.Status == "" {
		m.Status = StatusCompleted
	}
	if m.StatusCodes == nil {
		m.StatusCodes = map[string]int{}
	}
	if err := m.Validate(); err != nil {
		return MetricsPayload{}, err
	}
	return m, nil
}

// NewUUID generates an RFC 4122 version 4 UUID string using crypto/rand.
func NewUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:]), nil
}

// IsValidUUID checks canonical hyphenated UUID format (36 chars).
func IsValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}
