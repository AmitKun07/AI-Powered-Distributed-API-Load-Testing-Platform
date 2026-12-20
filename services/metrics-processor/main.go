package main

import (
	"context"
	"database/sql"
	"encoding/json"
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
)

type ProcessorMetrics struct {
	MessagesConsumed    prometheus.Counter
	MessagesPersisted   prometheus.Counter
	ProcessingFailures  prometheus.Counter
	DBInsertFailures    prometheus.Counter
	KafkaErrors         prometheus.Counter
	KafkaRetries        prometheus.Counter
	KafkaDLQTotal       prometheus.Counter
	KafkaDLQFailures    prometheus.Counter
	DuplicatesPrevented prometheus.Counter
	ProcessingDuration  prometheus.Histogram
}

func NewProcessorMetrics(reg prometheus.Registerer) *ProcessorMetrics {
	m := &ProcessorMetrics{
		MessagesConsumed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_messages_consumed_total",
			Help: "Total metrics messages consumed from Kafka",
		}),
		MessagesPersisted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_messages_persisted_total",
			Help: "Total metrics messages persisted to PostgreSQL",
		}),
		ProcessingFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_processing_failures_total",
			Help: "Total metrics message processing failures",
		}),
		DBInsertFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_db_insert_failures_total",
			Help: "Total PostgreSQL persistence failures in metrics processor",
		}),
		KafkaErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_kafka_errors_total",
			Help: "Total Kafka consumer/producer errors in metrics processor",
		}),
		KafkaRetries: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_kafka_retries_total",
			Help: "Total retry attempts in metrics processor",
		}),
		KafkaDLQTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_kafka_dlq_total",
			Help: "Total messages published to metrics DLQ",
		}),
		KafkaDLQFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_kafka_dlq_failures_total",
			Help: "Total failed DLQ publish attempts in metrics processor",
		}),
		DuplicatesPrevented: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "processor_duplicates_prevented_total",
			Help: "Total duplicate metrics records handled idempotently via upsert",
		}),
		ProcessingDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "processor_processing_duration_seconds",
			Help:    "Duration of metrics persistence in seconds",
			Buckets: prometheus.DefBuckets,
		}),
	}
	reg.MustRegister(
		m.MessagesConsumed,
		m.MessagesPersisted,
		m.ProcessingFailures,
		m.DBInsertFailures,
		m.KafkaErrors,
		m.KafkaRetries,
		m.KafkaDLQTotal,
		m.KafkaDLQFailures,
		m.DuplicatesPrevented,
		m.ProcessingDuration,
	)
	return m
}

func main() {
	cfg, err := config.Load("metrics-processor")
	if err != nil {
		log := logging.New("metrics-processor", "error")
		log.Error("configuration error", "error", err.Error())
		os.Exit(1)
	}

	log := logging.New("metrics-processor", cfg.LogLevel)
	log.Info("starting metrics-processor",
		"metrics_port", cfg.MetricsPort,
		"database", cfg.RedactedDatabaseURL(),
		"kafka_brokers", cfg.KafkaBrokers,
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

	pMetrics := NewProcessorMetrics(prometheus.DefaultRegisterer)
	observability.RegisterDBAndRedisMetrics(prometheus.DefaultRegisterer, "processor", pgDB, redisClient)
	metricsSrv := startMetricsServer(cfg, pgDB, log)

	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        cfg.KafkaBrokers,
		Topic:          cfg.KafkaMetricsTopic,
		GroupID:        "metrics-processor",
		MinBytes:       1,
		MaxBytes:       10e6,
		CommitInterval: 0, // Manual commit only after DB persistence succeeds
		MaxWait:        2 * time.Second,
	})
	defer reader.Close()

	dlqWriter := &kafka.Writer{
		Addr:         kafka.TCP(cfg.KafkaBrokers...),
		Topic:        cfg.KafkaMetricsDLQTopic,
		Balancer:     &kafka.LeastBytes{},
		RequiredAcks: kafka.RequireAll,
		WriteTimeout: 5 * time.Second,
	}
	defer dlqWriter.Close()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		consumeMetricsLoop(rootCtx, pgDB, redisClient, reader, dlqWriter, pMetrics, log)
	}()

	<-rootCtx.Done()
	log.Info("shutting down metrics-processor")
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
		kafkaErr := kafkautil.CheckReady(r.Context(), cfg.KafkaBrokers, cfg.KafkaMetricsTopic)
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
		log.Info("metrics-processor server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics server failed", "error", err.Error())
		}
	}()
	return srv
}

func consumeMetricsLoop(
	ctx context.Context,
	pgDB *sql.DB,
	redisClient *cache.Client,
	reader *kafka.Reader,
	dlqWriter *kafka.Writer,
	pMetrics *ProcessorMetrics,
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
			pMetrics.KafkaErrors.Inc()
			log.Warn("kafka fetch error, retrying", "error", err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}

		pMetrics.MessagesConsumed.Inc()

		_ = kafkautil.HandleAndCommit(
			ctx,
			reader,
			dlqWriter,
			msg,
			kafkautil.DefaultRetryPolicy(),
			log,
			kafkautil.OutcomeHooks{
				OnRetry:      func() { pMetrics.KafkaRetries.Inc() },
				OnDLQSuccess: func() { pMetrics.KafkaDLQTotal.Inc() },
				OnDLQFailure: func() {
					pMetrics.KafkaDLQFailures.Inc()
					pMetrics.KafkaErrors.Inc()
				},
				OnCommitErr: func() { pMetrics.KafkaErrors.Inc() },
			},
			func(procCtx context.Context, m kafka.Message) error {
				start := time.Now()
				defer func() {
					pMetrics.ProcessingDuration.Observe(time.Since(start).Seconds())
				}()

				payload, err := parseMetricsMessage(m.Value)
				if err != nil {
					pMetrics.ProcessingFailures.Inc()
					return fmt.Errorf("%w: %v", kafkautil.ErrPermanent, err)
				}

				inserted, finalStatus, err := saveMetricsTx(procCtx, pgDB, payload)
				if err != nil {
					pMetrics.DBInsertFailures.Inc()
					pMetrics.ProcessingFailures.Inc()
					return err
				}
				if !inserted {
					pMetrics.DuplicatesPrevented.Inc()
				}

				pMetrics.MessagesPersisted.Inc()
				updateRedisAfterSave(procCtx, redisClient, payload, finalStatus)
				log.Info("metrics persisted",
					"test_id", payload.TestID,
					"status", finalStatus,
					"rps", payload.RPS,
					"avg_latency_ms", payload.AverageLatencyMs,
					"p95_latency_ms", payload.P95LatencyMs,
				)
				return nil
			},
		)
	}
}

func parseMetricsMessage(raw []byte) (contracts.MetricsPayload, error) {
	return contracts.UnmarshalMetrics(raw)
}

// saveMetricsTx persists test_results idempotently and updates load_tests status atomically,
// preserving terminal state invariants (never overwriting completed/failed/cancelled).
func saveMetricsTx(ctx context.Context, pgDB *sql.DB, m contracts.MetricsPayload) (bool, string, error) {
	statusCodesJSON, err := json.Marshal(m.StatusCodes)
	if err != nil {
		return false, "", err
	}
	errorReasons := m.ErrorReasons
	if errorReasons == nil {
		errorReasons = map[string]int{}
	}
	errorReasonsJSON, err := json.Marshal(errorReasons)
	if err != nil {
		return false, "", err
	}

	completedAt := m.CompletedAt
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}

	var inserted bool
	var finalStatus string
	err = db.WithTx(ctx, pgDB, func(tx *sql.Tx) error {
		var existingStatus string
		var bulkTestID sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT status, bulk_test_id::text FROM load_tests WHERE id = $1 FOR UPDATE`, m.TestID).Scan(&existingStatus, &bulkTestID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: load_test %s no longer exists", kafkautil.ErrPermanent, m.TestID)
		}
		if err != nil {
			return err
		}

		// Terminal completed/failed states are immutable; treat duplicate deliveries as no-ops.
		if existingStatus == contracts.StatusCompleted || existingStatus == contracts.StatusFailed {
			inserted = false
			finalStatus = existingStatus
			return nil
		}

		err = tx.QueryRowContext(ctx, `
			INSERT INTO test_results (
				test_id, url, total_requests, successful_requests, failed_requests,
				average_latency, p50_latency, p90_latency, p95_latency, p99_latency,
				min_latency, max_latency, rps, error_rate, duration_ms,
				status_code_distribution, error_distribution, created_at, updated_at
			) VALUES (
				$1, $2, $3, $4, $5,
				$6, $7, $8, $9, $10,
				$11, $12, $13, $14, $15,
				$16, $17, $18, NOW()
			)
			ON CONFLICT (test_id) WHERE test_id IS NOT NULL DO UPDATE SET
				url = EXCLUDED.url,
				total_requests = EXCLUDED.total_requests,
				successful_requests = EXCLUDED.successful_requests,
				failed_requests = EXCLUDED.failed_requests,
				average_latency = EXCLUDED.average_latency,
				p50_latency = EXCLUDED.p50_latency,
				p90_latency = EXCLUDED.p90_latency,
				p95_latency = EXCLUDED.p95_latency,
				p99_latency = EXCLUDED.p99_latency,
				min_latency = EXCLUDED.min_latency,
				max_latency = EXCLUDED.max_latency,
				rps = EXCLUDED.rps,
				error_rate = EXCLUDED.error_rate,
				duration_ms = EXCLUDED.duration_ms,
				status_code_distribution = EXCLUDED.status_code_distribution,
				error_distribution = EXCLUDED.error_distribution,
				updated_at = NOW()
			RETURNING (xmax = 0)
		`,
			m.TestID, m.URL, m.TotalRequests, m.SuccessfulRequests, m.FailedRequests,
			m.AverageLatencyMs, m.P50LatencyMs, m.P90LatencyMs, m.P95LatencyMs, m.P99LatencyMs,
			m.MinLatencyMs, m.MaxLatencyMs, m.RPS, m.ErrorRate, m.DurationMs,
			statusCodesJSON, errorReasonsJSON, completedAt,
		).Scan(&inserted)
		if err != nil {
			return err
		}

		// Preserve 'cancelled' if user cancelled before metrics persistence completed.
		nextStatus := m.Status
		if existingStatus == contracts.StatusCancelled {
			nextStatus = contracts.StatusCancelled
		}

		err = tx.QueryRowContext(ctx, `
			UPDATE load_tests
			SET status = $2,
				successful_requests = $3,
				failed_requests = $4,
				error_message = CASE WHEN $5 <> '' AND error_message = '' THEN $5 ELSE error_message END,
				completed_at = COALESCE(completed_at, $6),
				updated_at = NOW()
			WHERE id = $1
			RETURNING status
		`, m.TestID, nextStatus, m.SuccessfulRequests, m.FailedRequests, m.ErrorMessage, completedAt).Scan(&finalStatus)
		if err != nil {
			return err
		}

		if bulkTestID.Valid && bulkTestID.String != "" {
			_, _ = tx.ExecContext(ctx, `
				UPDATE bulk_tests bt
				SET status = CASE
					WHEN EXISTS (SELECT 1 FROM load_tests lt WHERE lt.bulk_test_id = bt.id AND lt.status IN ('queued', 'running')) THEN 'running'
					WHEN NOT EXISTS (SELECT 1 FROM load_tests lt WHERE lt.bulk_test_id = bt.id AND lt.status <> 'completed') THEN 'completed'
					WHEN NOT EXISTS (SELECT 1 FROM load_tests lt WHERE lt.bulk_test_id = bt.id AND lt.status <> 'cancelled') THEN 'cancelled'
					WHEN NOT EXISTS (SELECT 1 FROM load_tests lt WHERE lt.bulk_test_id = bt.id AND lt.status <> 'failed') THEN 'failed'
					ELSE 'partial'
				END,
				updated_at = NOW()
				WHERE bt.id = $1
			`, bulkTestID.String)
		}
		return nil
	})
	return inserted, finalStatus, err
}

func updateRedisAfterSave(ctx context.Context, redisClient *cache.Client, m contracts.MetricsPayload, finalStatus string) {
	if redisClient == nil {
		return
	}
	if finalStatus == "" {
		finalStatus = m.Status
	}
	now := time.Now().UTC()
	completed := m.CompletedAt
	if completed.IsZero() {
		completed = now
	}
	redisClient.InvalidateTest(ctx, m.TestID)
	redisClient.SetStatus(ctx, cache.TestStatusCache{
		TestID:             m.TestID,
		Status:             finalStatus,
		TotalRequests:      m.TotalRequests,
		SuccessfulRequests: m.SuccessfulRequests,
		FailedRequests:     m.FailedRequests,
		ErrorMessage:       m.ErrorMessage,
		CompletedAt:        &completed,
		UpdatedAt:          now,
	})
}
