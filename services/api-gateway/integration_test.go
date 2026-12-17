package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	"shared/contracts"
	"shared/db"
	"shared/logging"
)

type recordingKafkaWriter struct {
	mu       sync.Mutex
	counts   map[string]int
	failNext bool
	always   bool
}

func (w *recordingKafkaWriter) WriteMessages(_ context.Context, msgs ...kafka.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.always || w.failNext {
		w.failNext = false
		return errors.New("simulated kafka outage")
	}
	if w.counts == nil {
		w.counts = map[string]int{}
	}
	for _, m := range msgs {
		w.counts[string(m.Key)]++
	}
	return nil
}

func requireIntegrationDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("INTEGRATION_DB_URL not set; skipping PostgreSQL integration test")
	}
	log := logging.New("gateway-integ-test", "error")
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

func TestIntegration_ConcurrentOutboxRelaysClaimWithoutDuplicates(t *testing.T) {
	conn := requireIntegrationDB(t)
	ctx := context.Background()
	store := NewStore(conn)

	const numJobs = 10
	ids := make([]string, 0, numJobs)
	for i := 0; i < numJobs; i++ {
		id, _ := contracts.NewUUID()
		ids = append(ids, id)
		job := contracts.LoadTestJob{
			Version:     contracts.ContractVersion,
			TestID:      id,
			TestName:    "outbox-conc-test",
			URL:         "https://example.com",
			Method:      "GET",
			Requests:    10,
			Concurrency: 2,
			TimeoutMs:   5000,
			CreatedAt:   time.Now().UTC(),
		}
		payload, _ := contracts.MarshalJob(job)
		if err := store.CreateTestWithOutbox(ctx, job, "loadtest-jobs", payload, "owner-init"); err != nil {
			t.Fatalf("CreateTestWithOutbox: %v", err)
		}
		if err := store.ReleaseOutboxOnError(ctx, id, "owner-init", "init offline", -1*time.Second); err != nil {
			t.Fatalf("ReleaseOutboxOnError: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = conn.Exec(`DELETE FROM load_tests WHERE id = $1`, id)
		}
	})

	writer := &recordingKafkaWriter{}
	r1 := NewOutboxRelay(conn, writer, nil, nil)
	r2 := NewOutboxRelay(conn, writer, nil, nil)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r1.processBatch(ctx) }()
	go func() { defer wg.Done(); r2.processBatch(ctx) }()
	wg.Wait()

	writer.mu.Lock()
	defer writer.mu.Unlock()
	for _, id := range ids {
		if writer.counts[id] != 1 {
			t.Fatalf("expected test_id %s published exactly once across concurrent relays, got %d", id, writer.counts[id])
		}
	}
}

func TestIntegration_OutboxExpiredLeaseRecoveryAndRetryExhaustion(t *testing.T) {
	conn := requireIntegrationDB(t)
	ctx := context.Background()
	store := NewStore(conn)

	// 1. Expired lease recovery
	idRecover, _ := contracts.NewUUID()
	job := contracts.LoadTestJob{
		Version:     contracts.ContractVersion,
		TestID:      idRecover,
		URL:         "https://example.com",
		Method:      "GET",
		Requests:    5,
		Concurrency: 1,
		TimeoutMs:   5000,
		CreatedAt:   time.Now().UTC(),
	}
	payload, _ := contracts.MarshalJob(job)
	if err := store.CreateTestWithOutbox(ctx, job, "loadtest-jobs", payload, "crashed-owner"); err != nil {
		t.Fatalf("CreateTestWithOutbox: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(`DELETE FROM load_tests WHERE id = $1`, idRecover)
	})

	// Force lease_expires_at into the past to simulate crashed relay
	_, err := conn.ExecContext(ctx, `UPDATE kafka_outbox SET lease_expires_at = NOW() - interval '1 minute' WHERE test_id = $1`, idRecover)
	if err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	writer := &recordingKafkaWriter{}
	relay := NewOutboxRelay(conn, writer, nil, nil)
	if n := relay.processBatch(ctx); n < 1 {
		t.Fatalf("expected expired lease row to be recovered and published, published=%d", n)
	}
	if writer.counts[idRecover] != 1 {
		t.Fatalf("expected recovered job published once, got %d", writer.counts[idRecover])
	}

	// 2. Retry exhaustion marks load_test and outbox as failed
	idFail, _ := contracts.NewUUID()
	jobFail := job
	jobFail.TestID = idFail
	payloadFail, _ := contracts.MarshalJob(jobFail)
	if err := store.CreateTestWithOutbox(ctx, jobFail, "loadtest-jobs", payloadFail, "init"); err != nil {
		t.Fatalf("CreateTestWithOutbox fail case: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(`DELETE FROM load_tests WHERE id = $1`, idFail)
	})
	_, _ = conn.ExecContext(ctx, `
		UPDATE kafka_outbox
		SET status = 'pending', attempts = $2, next_attempt_at = NOW() - interval '1 second', claimed_by = '', lease_expires_at = NULL
		WHERE test_id = $1
	`, idFail, maxOutboxAttempts-1)

	alwaysFailWriter := &recordingKafkaWriter{always: true}
	failRelay := NewOutboxRelay(conn, alwaysFailWriter, nil, nil)
	failRelay.processBatch(ctx)

	var testStatus, outboxStatus string
	_ = conn.QueryRowContext(ctx, `SELECT status FROM load_tests WHERE id = $1`, idFail).Scan(&testStatus)
	_ = conn.QueryRowContext(ctx, `SELECT status FROM kafka_outbox WHERE test_id = $1`, idFail).Scan(&outboxStatus)
	if testStatus != contracts.StatusFailed || outboxStatus != "failed" {
		t.Fatalf("expected test & outbox failed after max retries, got test=%s outbox=%s", testStatus, outboxStatus)
	}
}
