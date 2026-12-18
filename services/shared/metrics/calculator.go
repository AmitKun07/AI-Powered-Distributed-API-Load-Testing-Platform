package metrics

import (
	"math"
	"sort"
	"strconv"
	"time"

	"shared/contracts"
)

// RequestOutcome represents the result of a single HTTP request executed by a worker.
type RequestOutcome struct {
	Duration    time.Duration
	StatusCode  int
	Success     bool
	Redirect    bool
	ErrorReason string
}


func ClassifyHTTPStatus(statusCode int, allow3xxSuccess bool) (success bool, isRedirect bool) {
	if statusCode >= 200 && statusCode < 300 {
		return true, false
	}
	if statusCode >= 300 && statusCode < 400 {
		return allow3xxSuccess, true
	}
	return false, false
}

// Calculate computes accurate performance metrics in milliseconds from request outcomes.
//
// Latency statistics (average, min, max, P50, P90, P95, P99) are computed exclusively
// over successful completed requests so failed requests do not skew latency with 0ms.
// If there are zero successful requests, latency statistics are reported as 0.
func Calculate(testID, targetURL string, outcomes []RequestOutcome, totalDuration time.Duration, cancelled bool) contracts.MetricsPayload {
	total := len(outcomes)
	successful := 0
	failed := 0

	statusCodes := make(map[string]int)
	errorReasons := make(map[string]int)
	latenciesMs := make([]float64, 0, total)

	var sumMs float64

	for _, o := range outcomes {
		if o.StatusCode > 0 {
			codeStr := strconv.Itoa(o.StatusCode)
			statusCodes[codeStr]++
		}
		if o.Success {
			successful++
			ms := float64(o.Duration.Nanoseconds()) / 1e6
			latenciesMs = append(latenciesMs, ms)
			sumMs += ms
		} else {
			failed++
			reason := o.ErrorReason
			if reason == "" {
				if o.StatusCode > 0 {
					reason = "http_" + strconv.Itoa(o.StatusCode)
				} else {
					reason = "unknown_error"
				}
			}
			errorReasons[reason]++
		}
	}

	durationSec := totalDuration.Seconds()
	var rps float64
	if durationSec > 0 && total > 0 {
		rps = round2(float64(total) / durationSec)
	}

	var errorRate float64
	if total > 0 {
		errorRate = round2((float64(failed) / float64(total)) * 100.0)
	}

	var avgMs, minMs, maxMs, p50Ms, p90Ms, p95Ms, p99Ms float64
	if len(latenciesMs) > 0 {
		sort.Float64s(latenciesMs)
		avgMs = round2(sumMs / float64(len(latenciesMs)))
		minMs = round2(latenciesMs[0])
		maxMs = round2(latenciesMs[len(latenciesMs)-1])
		p50Ms = round2(PercentileSorted(latenciesMs, 0.50))
		p90Ms = round2(PercentileSorted(latenciesMs, 0.90))
		p95Ms = round2(PercentileSorted(latenciesMs, 0.95))
		p99Ms = round2(PercentileSorted(latenciesMs, 0.99))
	}

	status := contracts.StatusCompleted
	errMsg := ""
	if cancelled {
		status = contracts.StatusCancelled
		errMsg = "test cancelled before completion"
	} else if total == 0 {
		status = contracts.StatusFailed
		errMsg = "no requests were executed"
	}

	return contracts.MetricsPayload{
		Version:            contracts.ContractVersion,
		TestID:             testID,
		URL:                targetURL,
		Status:             status,
		ErrorMessage:       errMsg,
		TotalRequests:      total,
		SuccessfulRequests: successful,
		FailedRequests:     failed,
		AverageLatencyMs:   avgMs,
		P50LatencyMs:       p50Ms,
		P90LatencyMs:       p90Ms,
		P95LatencyMs:       p95Ms,
		P99LatencyMs:       p99Ms,
		MinLatencyMs:       minMs,
		MaxLatencyMs:       maxMs,
		RPS:                rps,
		ErrorRate:          errorRate,
		DurationMs:         round2(float64(totalDuration.Nanoseconds()) / 1e6),
		StatusCodes:        statusCodes,
		ErrorReasons:       errorReasons,
		CompletedAt:        time.Now().UTC(),
	}
}

// PercentileSorted computes percentile p in [0, 1] over an already-sorted slice
// using Type 7 linear interpolation: idx = p * (n - 1).
func PercentileSorted(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}

	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo] + frac*(sorted[hi]-sorted[lo])
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
