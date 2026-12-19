package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/segmentio/kafka-go"

	"shared/cache"
	"shared/config"
	"shared/contracts"
	"shared/db"
	"shared/kafkautil"
	"shared/logging"
	"shared/observability"
	"shared/validate"
)

type WorkerMetrics struct {
	JobsReceived       prometheus.Counter
	JobsStarted        prometheus.Counter
	JobsCompleted      prometheus.Counter
	JobsFailed         prometheus.Counter
	JobsCancelled      prometheus.Counter
	JobsDuplicateSkip  prometheus.Counter
	ActiveJobs         prometheus.Gauge
	ActiveRequests     prometheus.Gauge
	RequestsExecuted   prometheus.Counter
	RequestsSuccessful prometheus.Counter
	RequestsFailed     prometheus.Counter
	RequestDuration    prometheus.Histogram
	ExecutionDuration  prometheus.Histogram
	KafkaErrors        prometheus.Counter
	KafkaRetries       prometheus.Counter
	KafkaDLQTotal      prometheus.Counter
	KafkaDLQFailures   prometheus.Counter
}

func NewWorkerMetrics(reg prometheus.Registerer) *WorkerMetrics {
	m := &WorkerMetrics{
		JobsReceived: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_jobs_received_total",
			Help: "Total load test jobs received from Kafka",
		}),
		JobsStarted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_jobs_started_total",
			Help: "Total load test jobs atomically claimed and started",
		}),
		JobsCompleted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_jobs_completed_total",
			Help: "Total load test jobs completed successfully",
		}),
		JobsFailed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_jobs_failed_total",
			Help: "Total load test jobs that failed",
		}),
		JobsCancelled: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_jobs_cancelled_total",
			Help: "Total load test jobs cancelled",
		}),
		JobsDuplicateSkip: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_duplicate_jobs_skipped_total",
			Help: "Total duplicate or non-queued jobs skipped without re-execution",
		}),
		ActiveJobs: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "worker_active_jobs",
			Help: "Number of load test jobs currently executing",
		}),
		ActiveRequests: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "worker_active_requests",
			Help: "Number of target HTTP requests currently in flight",
		}),
		RequestsExecuted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_requests_executed_total",
			Help: "Total HTTP requests executed across load tests",
		}),
		RequestsSuccessful: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_requests_successful_total",
			Help: "Total successful HTTP requests executed",
		}),
		RequestsFailed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_requests_failed_total",
			Help: "Total failed HTTP requests executed",
		}),
		RequestDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "worker_request_duration_seconds",
			Help:    "Target HTTP request latency distribution in seconds",
			Buckets: prometheus.DefBuckets,
		}),
		ExecutionDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "worker_test_execution_duration_seconds",
			Help:    "Load test execution duration in seconds",
			Buckets: prometheus.ExponentialBuckets(0.1, 2, 12),
		}),
		KafkaErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_kafka_errors_total",
			Help: "Total Kafka consumer or producer errors in worker",
		}),
		KafkaRetries: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_kafka_retries_total",
			Help: "Total Kafka retry attempts in worker",
		}),
		KafkaDLQTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_kafka_dlq_total",
			Help: "Total messages published to worker DLQ",
		}),
		KafkaDLQFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "worker_kafka_dlq_failures_total",
			Help: "Total failed DLQ publish attempts in worker",
		}),
	}
	reg.MustRegister(
		m.JobsReceived,
		m.JobsStarted,
		m.JobsCompleted,
		m.JobsFailed,
		m.JobsCancelled,
		m.JobsDuplicateSkip,
		m.ActiveJobs,
		m.ActiveRequests,
		m.RequestsExecuted,
		m.RequestsSuccessful,
		m.RequestsFailed,
		m.RequestDuration,
		m.ExecutionDuration,
		m.KafkaErrors,
		m.KafkaRetries,
		m.KafkaDLQTotal,
		m.KafkaDLQFailures,
	)
	return m
}

func main() {
	cfg, err := config.Load("load-tester")
	if err != nil {
		log := logging.New("load-tester", "error")
		log.Error("configuration error", "error", err.Error())
		os.Exit(1)
	}

	log := logging.New("load-tester", cfg.LogLevel)
	log.Info("starting load-tester worker",
		"metrics_port", cfg.MetricsPort,
		"database", cfg.RedactedDatabaseURL(),
		"kafka_brokers", cfg.KafkaBrokers,
		"concurrency_limit", cfg.WorkerConcurrencyLimit,
	)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pgDB, err := db.Connect(rootCtx, cfg.DatabaseURL, db.DefaultConnectOptions(), log)
	if err != nil {
		log.Error("failed to connect to postgres", "error", err.Error())
		os.Exit(1)
	}
	defer pgDB.Close()

	if err := db.RunMigrations(rootCtx, pgDB, log); err != nil {
		log.Error("failed to run migrations", "error", err.Error())
		os.Exit(1)
	}

	redisClient, err := cache.NewClient(rootCtx, cfg.RedisURL, log)
	if err != nil {
		log.Warn("redis disabled due to configuration error", "error", err.Error())
	} else {
		defer redisClient.Close()
	}

	wMetrics := NewWorkerMetrics(prometheus.DefaultRegisterer)
	observability.RegisterDBAndRedisMetrics(prometheus.DefaultRegisterer, "worker", pgDB, redisClient)

	// Start Prometheus + liveness/readiness HTTP server on port 9090 (or METRICS_PORT)
	metricsSrv := startMetricsServer(cfg, pgDB, log)

	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        cfg.KafkaBrokers,
		Topic:          cfg.KafkaJobsTopic,
		GroupID:        "workers",
		MinBytes:       1,
		MaxBytes:       10e6,
		CommitInterval: 0, // Manual commit only after processing succeeds
		MaxWait:        2 * time.Second,
	})
	defer reader.Close()

	metricsWriter := &kafka.Writer{
		Addr:         kafka.TCP(cfg.KafkaBrokers...),
		Topic:        cfg.KafkaMetricsTopic,
		Balancer:     &kafka.LeastBytes{},
		RequiredAcks: kafka.RequireAll,
		BatchTimeout: 10 * time.Millisecond,
		WriteTimeout: 5 * time.Second,
	}
	defer metricsWriter.Close()

	dlqWriter := &kafka.Writer{
		Addr:         kafka.TCP(cfg.KafkaBrokers...),
		Topic:        cfg.KafkaJobsDLQTopic,
		Balancer:     &kafka.LeastBytes{},
		RequiredAcks: kafka.RequireAll,
		BatchTimeout: 10 * time.Millisecond,
		WriteTimeout: 5 * time.Second,
	}
	defer dlqWriter.Close()

	executor := NewExecutor(cfg.Allow3xxSuccess, cfg.WorkerConcurrencyLimit, cfg.AllowPrivateTargets)
	executor.SetRequestHooks(
		func() { wMetrics.ActiveRequests.Inc() },
		func(d time.Duration) {
			wMetrics.ActiveRequests.Dec()
			wMetrics.RequestDuration.Observe(d.Seconds())
		},
	)
	workerID := buildWorkerID()
	log.Info("worker identity initialized", "worker_id", workerID)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		consumeLoop(rootCtx, cfg, workerID, pgDB, redisClient, reader, metricsWriter, dlqWriter, executor, wMetrics, log)
	}()
	go func() {
		defer wg.Done()
		staleReaperLoop(rootCtx, pgDB, redisClient, 15*time.Minute, log)
	}()

	<-rootCtx.Done()
	log.Info("shutting down load-tester worker")
	wg.Wait()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		log.Warn("metrics server shutdown warning", "error", err.Error())
	}
}

func startMetricsServer(cfg *config.Config, pgDB *sql.DB, log *slog.Logger) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"alive"}`))
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		pgErr := db.HealthCheck(r.Context(), pgDB)
		kafkaErr := kafkautil.CheckReady(r.Context(), cfg.KafkaBrokers, cfg.KafkaJobsTopic, cfg.KafkaMetricsTopic)
		if pgErr != nil || kafkaErr != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"not_ready"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	})

	srv := &http.Server{
		Addr:              ":" + cfg.MetricsPort,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Info("worker metrics server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("worker metrics server failed", "error", err.Error())
		}
	}()
	return srv
}

func consumeLoop(
	ctx context.Context,
	cfg *config.Config,
	workerID string,
	pgDB *sql.DB,
	redisClient *cache.Client,
	reader *kafka.Reader,
	metricsWriter *kafka.Writer,
	dlqWriter *kafka.Writer,
	executor *Executor,
	wMetrics *WorkerMetrics,
	log *slog.Logger,
) {
	for {
		if ctx.Err() != nil {
			return
		}

		msg, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wMetrics.KafkaErrors.Inc()
			log.Warn("kafka fetch error, retrying", "error", err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}

		wMetrics.JobsReceived.Inc()

		_ = kafkautil.HandleAndCommit(
			ctx,
			reader,
			dlqWriter,
			msg,
			kafkautil.DefaultRetryPolicy(),
			log,
			kafkautil.OutcomeHooks{
				OnRetry:      func() { wMetrics.KafkaRetries.Inc() },
				OnDLQSuccess: func() { wMetrics.KafkaDLQTotal.Inc() },
				OnDLQFailure: func() {
					wMetrics.KafkaDLQFailures.Inc()
					wMetrics.KafkaErrors.Inc()
				},
				OnCommitErr: func() { wMetrics.KafkaErrors.Inc() },
			},
			func(procCtx context.Context, m kafka.Message) error {
				return handleMessage(procCtx, cfg, workerID, pgDB, redisClient, metricsWriter, executor, wMetrics, m, log)
			},
		)
	}
}

func buildWorkerID() string {
	host, _ := os.Hostname()
	if host == "" {
		host = "worker"
	}
	id, err := contracts.NewUUID()
	if err != nil {
		return fmt.Sprintf("%s-%d", host, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%s", host, id[:8])
}

// claimQueuedJob atomically transitions a job from queued -> running.
// Only one worker instance can observe claimed=true for a given test_id.
func claimQueuedJob(ctx context.Context, pgDB *sql.DB, testID, workerID string, startedAt time.Time) (bool, string, error) {
	res, err := pgDB.ExecContext(ctx, `
		UPDATE load_tests
		SET status = 'running',
			claimed_by = $2,
			claimed_at = $3,
			started_at = COALESCE(started_at, $3),
			updated_at = NOW()
		WHERE id = $1 AND status = 'queued'
	`, testID, workerID, startedAt)
	if err != nil {
		return false, "", err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, "", err
	}
	if rows == 1 {
		return true, contracts.StatusRunning, nil
	}

	var existingStatus string
	err = pgDB.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, testID).Scan(&existingStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", sql.ErrNoRows
	}
	if err != nil {
		return false, "", err
	}
	return false, existingStatus, nil
}

// reapStaleRunningJobs transitions crashed/abandoned running jobs to failed instead
// of re-executing them, preventing duplicate external HTTP traffic on unknown side effects.
func reapStaleRunningJobs(ctx context.Context, pgDB *sql.DB, redisClient *cache.Client, staleAfter time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-staleAfter)
	rows, err := pgDB.QueryContext(ctx, `
		UPDATE load_tests
		SET status = 'failed',
			error_message = 'worker crashed or execution lease expired before completion',
			completed_at = COALESCE(completed_at, NOW()),
			updated_at = NOW()
		WHERE status = 'running'
		  AND COALESCE(claimed_at, started_at, updated_at) < $1
		RETURNING id::text
	`, cutoff)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	reaped := 0
	now := time.Now().UTC()
	for rows.Next() {
		var testID string
		if err := rows.Scan(&testID); err == nil {
			reaped++
			if redisClient != nil {
				redisClient.SetStatus(ctx, cache.TestStatusCache{
					TestID:       testID,
					Status:       contracts.StatusFailed,
					ErrorMessage: "worker crashed or execution lease expired before completion",
					CompletedAt:  &now,
					UpdatedAt:    now,
				})
			}
		}
	}
	return reaped, rows.Err()
}

func staleReaperLoop(ctx context.Context, pgDB *sql.DB, redisClient *cache.Client, staleAfter time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reaped, err := reapStaleRunningJobs(ctx, pgDB, redisClient, staleAfter)
			if err != nil && ctx.Err() == nil {
				log.Warn("stale job reaper query failed", "error", err.Error())
			} else if reaped > 0 {
				log.Warn("marked stale running jobs as failed", "count", reaped)
			}
		}
	}
}

func handleMessage(
	ctx context.Context,
	cfg *config.Config,
	workerID string,
	pgDB *sql.DB,
	redisClient *cache.Client,
	metricsWriter *kafka.Writer,
	executor *Executor,
	wMetrics *WorkerMetrics,
	msg kafka.Message,
	log *slog.Logger,
) error {
	job, err := contracts.UnmarshalJob(msg.Value)
	if err != nil {
		wMetrics.JobsFailed.Inc()
		return fmt.Errorf("%w: invalid_job_payload: %v", kafkautil.ErrPermanent, err)
	}

	if err := validate.ValidateTargetURL(ctx, job.URL, cfg.AllowPrivateTargets); err != nil {
		wMetrics.JobsFailed.Inc()
		markTestFailed(context.Background(), pgDB, redisClient, job.TestID, "target URL blocked: "+err.Error())
		return fmt.Errorf("%w: %v", kafkautil.ErrPermanent, err)
	}

	startedAt := time.Now().UTC()
	claimed, existingStatus, err := claimQueuedJob(ctx, pgDB, job.TestID, workerID, startedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			wMetrics.JobsFailed.Inc()
			return fmt.Errorf("%w: load_test %s not found in database", kafkautil.ErrPermanent, job.TestID)
		}
		return err
	}
	if !claimed {
		wMetrics.JobsDuplicateSkip.Inc()
		log.Info("skipping duplicate or non-queued job", "test_id", job.TestID, "existing_status", existingStatus)
		return nil
	}

	wMetrics.JobsStarted.Inc()

	redisClient.SetStatus(ctx, cache.TestStatusCache{
		TestID:        job.TestID,
		Status:        contracts.StatusRunning,
		TotalRequests: job.Requests,
		StartedAt:     &startedAt,
		UpdatedAt:     startedAt,
	})

	wMetrics.ActiveJobs.Inc()
	defer wMetrics.ActiveJobs.Dec()

	// Create cancellable job context that polls for cancellation every 1s
	// and renews the PostgreSQL execution lease every 60s so valid long-running jobs
	// are never misclassified as stale by the reaper.
	jobCtx, jobCancel := context.WithCancel(ctx)
	defer jobCancel()

	cancelMonitorDone := make(chan struct{})
	go func() {
		defer close(cancelMonitorDone)
		cancelTicker := time.NewTicker(1 * time.Second)
		leaseTicker := time.NewTicker(60 * time.Second)
		defer cancelTicker.Stop()
		defer leaseTicker.Stop()
		for {
			select {
			case <-jobCtx.Done():
				return
			case <-cancelTicker.C:
				if isTestCancelled(jobCtx, pgDB, redisClient, job.TestID) {
					jobCancel()
					return
				}
			case <-leaseTicker.C:
				if err := renewJobLease(jobCtx, pgDB, job.TestID, workerID); err != nil && jobCtx.Err() == nil {
					log.Warn("failed to renew worker job lease", "test_id", job.TestID, "error", err.Error())
				}
			}
		}
	}()

	log.Info("executing load test",
		"test_id", job.TestID,
		"method", job.Method,
		"requests", job.Requests,
		"concurrency", job.Concurrency,
	)

	execStart := time.Now()
	payload := executor.Execute(jobCtx, job, cfg.WorkerConcurrencyLimit, func(snap ProgressSnapshot) {
		redisClient.SetStatus(context.Background(), cache.TestStatusCache{
			TestID:             job.TestID,
			Status:             contracts.StatusRunning,
			TotalRequests:      job.Requests,
			SuccessfulRequests: snap.Successful,
			FailedRequests:     snap.Failed,
			StartedAt:          &startedAt,
			UpdatedAt:          time.Now().UTC(),
		})
	})
	jobCancel()
	<-cancelMonitorDone

	execSeconds := time.Since(execStart).Seconds()
	wMetrics.ExecutionDuration.Observe(execSeconds)
	wMetrics.RequestsExecuted.Add(float64(payload.TotalRequests))
	wMetrics.RequestsSuccessful.Add(float64(payload.SuccessfulRequests))
	wMetrics.RequestsFailed.Add(float64(payload.FailedRequests))

	data, err := contracts.MarshalMetrics(payload)
	if err != nil {
		wMetrics.JobsFailed.Inc()
		markTestFailed(context.Background(), pgDB, redisClient, job.TestID, "failed to serialize metrics")
		return fmt.Errorf("%w: serialize metrics: %v", kafkautil.ErrPermanent, err)
	}

	if err := kafkautil.PublishWithRetry(
		context.Background(),
		metricsWriter,
		kafka.Message{Key: []byte(job.TestID), Value: data},
		kafkautil.DefaultRetryPolicy(),
		func(attempt int, pubErr error) {
			wMetrics.KafkaErrors.Inc()
			wMetrics.KafkaRetries.Inc()
			log.Warn("metrics publish failed, retrying", "test_id", job.TestID, "attempt", attempt, "error", pubErr.Error())
		},
	); err != nil {
		wMetrics.JobsFailed.Inc()
		markTestFailed(context.Background(), pgDB, redisClient, job.TestID, "failed to publish metrics to Kafka: "+err.Error())
		return fmt.Errorf("%w: metrics_publish_failed: %v", kafkautil.ErrPermanent, err)
	}

	switch payload.Status {
	case contracts.StatusCancelled:
		wMetrics.JobsCancelled.Inc()
	case contracts.StatusFailed:
		wMetrics.JobsFailed.Inc()
	default:
		wMetrics.JobsCompleted.Inc()
	}

	log.Info("load test finished",
		"test_id", job.TestID,
		"status", payload.Status,
		"successful", payload.SuccessfulRequests,
		"failed", payload.FailedRequests,
		"rps", payload.RPS,
		"avg_latency_ms", payload.AverageLatencyMs,
		"p95_latency_ms", payload.P95LatencyMs,
	)
	return nil
}

func renewJobLease(ctx context.Context, pgDB *sql.DB, testID, workerID string) error {
	opCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := pgDB.ExecContext(opCtx, `
		UPDATE load_tests
		SET claimed_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND claimed_by = $2 AND status = 'running'
	`, testID, workerID)
	return err
}

func isTestCancelled(ctx context.Context, pgDB *sql.DB, redisClient *cache.Client, testID string) bool {
	if cached, ok := redisClient.GetStatus(ctx, testID); ok && cached.Status == contracts.StatusCancelled {
		return true
	}
	var st string
	err := pgDB.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, testID).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		// If the user deleted the test record while active, halt execution immediately.
		return true
	}
	if err == nil {
		return st == contracts.StatusCancelled
	}
	return false
}

// markTestFailed transitions only non-terminal jobs (queued/running) to failed,
// preventing failure paths from overwriting completed or cancelled terminal states.
func markTestFailed(ctx context.Context, pgDB *sql.DB, redisClient *cache.Client, testID, reason string) {
	now := time.Now().UTC()
	res, err := pgDB.ExecContext(ctx, `
		UPDATE load_tests
		SET status = 'failed', error_message = $2, completed_at = COALESCE(completed_at, NOW()), updated_at = NOW()
		WHERE id = $1 AND status IN ('queued', 'running')
	`, testID, reason)
	if err != nil {
		return
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		redisClient.SetStatus(ctx, cache.TestStatusCache{
			TestID:       testID,
			Status:       contracts.StatusFailed,
			ErrorMessage: reason,
			CompletedAt:  &now,
			UpdatedAt:    now,
		})
	}
}
