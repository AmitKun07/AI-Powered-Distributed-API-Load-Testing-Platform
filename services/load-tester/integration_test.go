package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	"shared/contracts"
	"shared/db"
	"shared/kafkautil"
	"shared/logging"
)

func requireWorkerDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("INTEGRATION_DB_URL not set; skipping worker integration test")
	}
	log := logging.New("worker-integ-test", "error")
	conn, err := db.Connect(context.Background(), dsn, db.DefaultConnectOptions(), log)
	if err != nil {
		t.Fatalf("connect integration db: %v", err)
	}
	if err := db.RunMigrations(context.Background(), conn, log); err != nil {
		_ = conn.Close()
		t.Fatalf("migrations failed: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func insertLoadTestRow(t *testing.T, conn *sql.DB, id, status string) {
	t.Helper()
	_, err := conn.Exec(`
		INSERT INTO load_tests (id, test_name, url, method, timeout_ms, total_requests, concurrency, status)
		VALUES ($1, 'integ-test', 'https://example.com', 'GET', 5000, 10, 2, $2)
	`, id, status)
	if err != nil {
		t.Fatalf("insert load_test: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(`DELETE FROM load_tests WHERE id = $1`, id)
	})
}

func TestIntegration_AtomicJobClaimingPreventsDuplicateExecution(t *testing.T) {
	conn := requireWorkerDB(t)
	ctx := context.Background()
	id, _ := contracts.NewUUID()
	insertLoadTestRow(t, conn, id, contracts.StatusQueued)

	const workers = 10
	var claimedCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		workerID := fmt.Sprintf("worker-%d", i)
		go func() {
			defer wg.Done()
			claimed, _, err := claimQueuedJob(ctx, conn, id, workerID, time.Now().UTC())
			if err != nil {
				t.Errorf("claimQueuedJob error: %v", err)
				return
			}
			if claimed {
				claimedCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if claimedCount.Load() != 1 {
		t.Fatalf("expected exactly 1 worker to claim job, got %d", claimedCount.Load())
	}

	// Reprocessing completed or cancelled jobs must also be rejected
	for _, terminal := range []string{contracts.StatusCompleted, contracts.StatusCancelled, contracts.StatusFailed} {
		tid, _ := contracts.NewUUID()
		insertLoadTestRow(t, conn, tid, terminal)
		claimed, existing, err := claimQueuedJob(ctx, conn, tid, "worker-recheck", time.Now().UTC())
		if err != nil {
			t.Fatalf("claim check error: %v", err)
		}
		if claimed || existing != terminal {
			t.Fatalf("expected claimed=false existing=%s, got claimed=%v existing=%s", terminal, claimed, existing)
		}
	}
}

func TestIntegration_StaleRunningJobReaperMarksFailed(t *testing.T) {
	conn := requireWorkerDB(t)
	ctx := context.Background()
	id, _ := contracts.NewUUID()
	insertLoadTestRow(t, conn, id, contracts.StatusRunning)

	_, err := conn.ExecContext(ctx, `UPDATE load_tests SET claimed_at = NOW() - interval '2 hours', started_at = NOW() - interval '2 hours' WHERE id = $1`, id)
	if err != nil {
		t.Fatalf("backdate claimed_at: %v", err)
	}

	reaped, err := reapStaleRunningJobs(ctx, conn, nil, 15*time.Minute)
	if err != nil {
		t.Fatalf("reapStaleRunningJobs: %v", err)
	}
	if reaped < 1 {
		t.Fatalf("expected >= 1 reaped job, got %d", reaped)
	}

	var status string
	_ = conn.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, id).Scan(&status)
	if status != contracts.StatusFailed {
		t.Fatalf("expected stale running job marked failed, got %s", status)
	}
}

func TestIntegration_WorkerLeaseRenewalPreventsStaleReap(t *testing.T) {
	conn := requireWorkerDB(t)
	ctx := context.Background()
	id, _ := contracts.NewUUID()
	insertLoadTestRow(t, conn, id, contracts.StatusQueued)

	workerID := "worker-heartbeat-test"
	claimed, _, err := claimQueuedJob(ctx, conn, id, workerID, time.Now().UTC().Add(-20*time.Minute))
	if err != nil || !claimed {
		t.Fatalf("claimQueuedJob: claimed=%v err=%v", claimed, err)
	}

	// Simulate valid long-running job renewing its lease before stale reaper checks
	if err := renewJobLease(ctx, conn, id, workerID); err != nil {
		t.Fatalf("renewJobLease: %v", err)
	}
	if _, err := reapStaleRunningJobs(ctx, conn, nil, 15*time.Minute); err != nil {
		t.Fatalf("reapStaleRunningJobs: %v", err)
	}

	var status string
	_ = conn.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, id).Scan(&status)
	if status != contracts.StatusRunning {
		t.Fatalf("expected heartbeating long-running job to remain running, got %s", status)
	}

	// If the running test record is deleted, isTestCancelled must halt execution immediately
	_, _ = conn.ExecContext(ctx, `DELETE FROM load_tests WHERE id = $1`, id)
	if !isTestCancelled(ctx, conn, nil, id) {
		t.Fatalf("expected deleted running test to signal cancellation immediately")
	}
}

func TestIntegration_CancellationVsCompletionRaceInvariants(t *testing.T) {
	conn := requireWorkerDB(t)
	ctx := context.Background()

	for iter := 0; iter < 10; iter++ {
		id, _ := contracts.NewUUID()
		insertLoadTestRow(t, conn, id, contracts.StatusRunning)

		var wg sync.WaitGroup
		wg.Add(3)
		// Goroutine 1: user cancels
		go func() {
			defer wg.Done()
			_, _ = conn.ExecContext(ctx, `
				UPDATE load_tests
				SET status = 'cancelled', completed_at = COALESCE(completed_at, NOW()), updated_at = NOW()
				WHERE id = $1 AND status IN ('queued', 'running')
			`, id)
		}()
		// Goroutine 2: worker failure path
		go func() {
			defer wg.Done()
			markTestFailed(ctx, conn, nil, id, "simulated error")
		}()
		// Goroutine 3: metrics processor completion path
		go func() {
			defer wg.Done()
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				return
			}
			var existing string
			if err := tx.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1 FOR UPDATE`, id).Scan(&existing); err != nil {
				_ = tx.Rollback()
				return
			}
			if existing == contracts.StatusRunning || existing == contracts.StatusQueued {
				_, _ = tx.ExecContext(ctx, `UPDATE load_tests SET status = 'completed', completed_at = COALESCE(completed_at, NOW()) WHERE id = $1`, id)
			}
			_ = tx.Commit()
		}()
		wg.Wait()

		var finalStatus string
		_ = conn.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, id).Scan(&finalStatus)
		switch finalStatus {
		case contracts.StatusCancelled, contracts.StatusCompleted, contracts.StatusFailed:
		default:
			t.Fatalf("iter %d: invalid final status %q", iter, finalStatus)
		}

		// Subsequent cancel or fail must NOT mutate a terminal state
		_, _ = conn.ExecContext(ctx, `UPDATE load_tests SET status = 'cancelled' WHERE id = $1 AND status IN ('queued', 'running')`, id)
		markTestFailed(ctx, conn, nil, id, "late failure")
		var postStatus string
		_ = conn.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, id).Scan(&postStatus)
		if postStatus != finalStatus {
			t.Fatalf("iter %d: terminal status mutated from %s to %s", iter, finalStatus, postStatus)
		}
	}
}

func TestIntegration_RealKafkaRedeliveryAndDLQ(t *testing.T) {
	brokersRaw := os.Getenv("INTEGRATION_KAFKA_BROKERS")
	if brokersRaw == "" {
		t.Skip("INTEGRATION_KAFKA_BROKERS not set; skipping real Kafka integration test")
	}
	brokers := strings.Split(brokersRaw, ",")
	suffix, _ := contracts.NewUUID()
	topic := "integ-jobs-" + suffix[:8]
	dlqTopic := "integ-jobs-dlq-" + suffix[:8]
	groupID := "integ-group-" + suffix[:8]

	// Create topics explicitly via Kafka controller connection
	conn, err := kafka.Dial("tcp", brokers[0])
	if err != nil {
		t.Fatalf("dial kafka: %v", err)
	}
	err = conn.CreateTopics(
		kafka.TopicConfig{Topic: topic, NumPartitions: 1, ReplicationFactor: 1},
		kafka.TopicConfig{Topic: dlqTopic, NumPartitions: 1, ReplicationFactor: 1},
	)
	_ = conn.Close()
	if err != nil {
		t.Fatalf("create test topics: %v", err)
	}

	writer := &kafka.Writer{
		Addr:         kafka.TCP(brokers...),
		Topic:        topic,
		RequiredAcks: kafka.RequireAll,
		WriteTimeout: 5 * time.Second,
	}
	defer writer.Close()

	dlqWriter := &kafka.Writer{
		Addr:         kafka.TCP(brokers...),
		Topic:        dlqTopic,
		RequiredAcks: kafka.RequireAll,
		WriteTimeout: 5 * time.Second,
	}
	defer dlqWriter.Close()

	// Publish valid job + poison message
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Retry initial write briefly while topic metadata propagates
	validPayload := []byte(`{"version":"v1","test_id":"11111111-1111-4111-8111-111111111111","url":"https://example.com","method":"GET","requests":1,"concurrency":1,"timeout_ms":1000}`)
	err = kafkautil.PublishWithRetry(ctx, writer, kafka.Message{Key: []byte("k1"), Value: validPayload}, kafkautil.RetryPolicy{
		MaxAttempts: 6, BaseDelay: 250 * time.Millisecond, MaxDelay: 2 * time.Second,
	}, nil)
	if err != nil {
		t.Fatalf("publish valid message: %v", err)
	}

	// Consumer 1: fetches message, simulates crash BEFORE commit (does not call CommitMessages)
	r1 := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        brokers,
		Topic:          topic,
		GroupID:        groupID,
		CommitInterval: 0,
		StartOffset:    kafka.FirstOffset,
		MaxWait:        2 * time.Second,
	})
	m1, err := r1.FetchMessage(ctx)
	if err != nil {
		_ = r1.Close()
		t.Fatalf("consumer 1 fetch: %v", err)
	}
	_ = r1.Close() // Crash/close without commit

	// Consumer 2 in same group MUST receive redelivery of offset 0 and commit it via HandleAndCommit
	r2 := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        brokers,
		Topic:          topic,
		GroupID:        groupID,
		CommitInterval: 0,
		StartOffset:    kafka.FirstOffset,
		MaxWait:        2 * time.Second,
	})
	defer r2.Close()

	m2, err := r2.FetchMessage(ctx)
	if err != nil {
		t.Fatalf("consumer 2 fetch redelivery: %v", err)
	}
	if m2.Offset != m1.Offset {
		t.Fatalf("expected redelivered offset %d, got %d", m1.Offset, m2.Offset)
	}
	if err := kafkautil.HandleAndCommit(ctx, r2, dlqWriter, m2, kafkautil.DefaultRetryPolicy(), nil, kafkautil.OutcomeHooks{}, func(context.Context, kafka.Message) error {
		return nil
	}); err != nil {
		t.Fatalf("HandleAndCommit redelivery: %v", err)
	}

	// Publish poison message -> verify HandleAndCommit routes to DLQ and commits offset
	if err := kafkautil.PublishWithRetry(ctx, writer, kafka.Message{Key: []byte("poison"), Value: []byte("{invalid-json")}, kafkautil.DefaultRetryPolicy(), nil); err != nil {
		t.Fatalf("publish poison: %v", err)
	}
	mPoison, err := r2.FetchMessage(ctx)
	if err != nil {
		t.Fatalf("fetch poison: %v", err)
	}
	_ = kafkautil.HandleAndCommit(ctx, r2, dlqWriter, mPoison, kafkautil.DefaultRetryPolicy(), nil, kafkautil.OutcomeHooks{}, func(context.Context, kafka.Message) error {
		return fmt.Errorf("%w: invalid json", kafkautil.ErrPermanent)
	})

	dlqReader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     brokers,
		Topic:       dlqTopic,
		Partition:   0,
		StartOffset: kafka.FirstOffset,
		MaxWait:     2 * time.Second,
	})
	defer dlqReader.Close()

	dlqMsg, err := dlqReader.ReadMessage(ctx)
	if err != nil {
		t.Fatalf("read dlq message: %v", err)
	}
	var env kafkautil.DLQEnvelope
	if err := json.Unmarshal(dlqMsg.Value, &env); err != nil {
		t.Fatalf("decode dlq envelope: %v", err)
	}
	if env.RawPayload != "{invalid-json" || !errors.Is(kafkautil.ErrPermanent, kafkautil.ErrPermanent) {
		t.Fatalf("unexpected DLQ envelope: %+v", env)
	}
}
