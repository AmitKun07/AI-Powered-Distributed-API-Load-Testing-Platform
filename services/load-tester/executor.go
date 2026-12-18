package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"shared/contracts"
	"shared/metrics"
	"shared/validate"
)

// ProgressSnapshot reports mid-flight request counts during test execution.
type ProgressSnapshot struct {
	Completed  int
	Successful int
	Failed     int
}

// Executor runs concurrent HTTP load tests using a reusable pooled transport
// and bounded worker goroutines.
type Executor struct {
	client          *http.Client
	allow3xxSuccess bool
	onReqStart      func()
	onReqDone       func(time.Duration)
}

// NewExecutor creates an Executor with an SSRF-protected connection-pooled HTTP client.
func NewExecutor(allow3xxSuccess bool, maxIdlePerHost int, allowPrivateTargets bool) *Executor {
	if maxIdlePerHost <= 0 {
		maxIdlePerHost = 256
	}
	client := validate.NewSafeHTTPClient(validate.SafeClientOptions{
		AllowPrivateTargets: allowPrivateTargets,
		MaxRedirects:        5,
		MaxIdleConns:        maxIdlePerHost * 2,
		MaxIdleConnsPerHost: maxIdlePerHost,
		DialTimeout:         5 * time.Second,
	})
	return &Executor{
		client:          client,
		allow3xxSuccess: allow3xxSuccess,
	}
}

// Execute runs the load test defined by job with bounded concurrency and per-request timeouts.
// Progress callback onProgress (if non-nil) is invoked periodically with live counts.
func (e *Executor) Execute(
	ctx context.Context,
	job contracts.LoadTestJob,
	concurrencyCap int,
	onProgress func(ProgressSnapshot),
) contracts.MetricsPayload {
	concurrency := job.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	if concurrencyCap > 0 && concurrency > concurrencyCap {
		concurrency = concurrencyCap
	}
	if concurrency > job.Requests {
		concurrency = job.Requests
	}

	timeout := time.Duration(job.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	jobsCh := make(chan int, concurrency*2)
	resultsCh := make(chan metrics.RequestOutcome, concurrency*2)

	var completedCount atomic.Int64
	var successCount atomic.Int64
	var failedCount atomic.Int64

	var progressDone chan struct{}
	if onProgress != nil {
		progressDone = make(chan struct{})
		go func() {
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-progressDone:
					return
				case <-ticker.C:
					onProgress(ProgressSnapshot{
						Completed:  int(completedCount.Load()),
						Successful: int(successCount.Load()),
						Failed:     int(failedCount.Load()),
					})
				}
			}
		}()
	}

	startTime := time.Now()

	var wg sync.WaitGroup
	wg.Add(concurrency)
	for w := 0; w < concurrency; w++ {
		go func() {
			defer wg.Done()
			for range jobsCh {
				if ctx.Err() != nil {
					return
				}
				outcome := e.doOne(ctx, job, timeout)
				completedCount.Add(1)
				if outcome.Success {
					successCount.Add(1)
				} else {
					failedCount.Add(1)
				}
				resultsCh <- outcome
			}
		}()
	}

	// Feed bounded job channel; stop feeding if ctx is cancelled.
	go func() {
		defer close(jobsCh)
		for i := 0; i < job.Requests; i++ {
			select {
			case <-ctx.Done():
				return
			case jobsCh <- i:
			}
		}
	}()

	// Close results channel once all workers finish.
	go func() {
		wg.Wait()
		close(resultsCh)
	}()

	outcomes := make([]metrics.RequestOutcome, 0, job.Requests)
	for out := range resultsCh {
		outcomes = append(outcomes, out)
	}

	if progressDone != nil {
		close(progressDone)
	}

	totalDuration := time.Since(startTime)
	cancelled := ctx.Err() != nil

	return metrics.Calculate(job.TestID, job.URL, outcomes, totalDuration, cancelled)
}

// SetRequestHooks registers optional callbacks for in-flight request tracking and latency observation.
func (e *Executor) SetRequestHooks(onStart func(), onDone func(time.Duration)) {
	e.onReqStart = onStart
	e.onReqDone = onDone
}

func (e *Executor) doOne(parentCtx context.Context, job contracts.LoadTestJob, timeout time.Duration) metrics.RequestOutcome {
	if e.onReqStart != nil {
		e.onReqStart()
	}
	reqCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if job.Body != "" && job.Method != http.MethodGet {
		bodyReader = bytes.NewBufferString(job.Body)
	}

	req, err := http.NewRequestWithContext(reqCtx, job.Method, job.URL, bodyReader)
	if err != nil {
		if e.onReqDone != nil {
			e.onReqDone(0)
		}
		return metrics.RequestOutcome{
			Duration:    0,
			Success:     false,
			ErrorReason: "invalid_request",
		}
	}
	for k, v := range job.Headers {
		req.Header.Set(k, v)
	}

	reqStart := time.Now()
	resp, err := e.client.Do(req)
	elapsed := time.Since(reqStart)
	if e.onReqDone != nil {
		e.onReqDone(elapsed)
	}

	if err != nil {
		return metrics.RequestOutcome{
			Duration:    elapsed,
			Success:     false,
			ErrorReason: classifyRequestError(err),
		}
	}
	// Drain and close body so HTTP keep-alive connections can be reused cleanly.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()

	success, redirect := metrics.ClassifyHTTPStatus(resp.StatusCode, e.allow3xxSuccess)
	reason := ""
	if !success {
		reason = "http_" + strconv.Itoa(resp.StatusCode)
	}

	return metrics.RequestOutcome{
		Duration:    elapsed,
		StatusCode:  resp.StatusCode,
		Success:     success,
		Redirect:    redirect,
		ErrorReason: reason,
	}
}

func classifyRequestError(err error) string {
	if errors.Is(err, validate.ErrSSRFBlocked) {
		return "ssrf_blocked"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "connection refused") {
		return "connection_refused"
	}
	if strings.Contains(msg, "no such host") {
		return "dns_error"
	}
	if strings.Contains(msg, "tls") || strings.Contains(msg, "certificate") {
		return "tls_error"
	}
	return "transport_error"
}
