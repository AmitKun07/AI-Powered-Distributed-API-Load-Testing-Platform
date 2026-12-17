package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"shared/contracts"
	"shared/db"
	"shared/logging"
)

func requireProcessorDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("INTEGRATION_DB_URL not set; skipping metrics-processor integration test")
	}
	log := logging.New("processor-integ-test", "error")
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

func TestIntegration_IdempotentMetricsPersistenceAndCancelPreservation(t *testing.T) {
	conn := requireProcessorDB(t)
	ctx := context.Background()

	// 1. Duplicate metrics persistence creates only 1 test_results row
	id, _ := contracts.NewUUID()
	_, err := conn.ExecContext(ctx, `
		INSERT INTO load_tests (id, test_name, url, method, timeout_ms, total_requests, concurrency, status)
		VALUES ($1, 'dup-metrics', 'https://example.com', 'GET', 5000, 10, 2, 'running')
	`, id)
	if err != nil {
		t.Fatalf("insert load_test: %v", err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(`DELETE FROM load_tests WHERE id = $1`, id) })

	payload := contracts.MetricsPayload{
		Version:            contracts.ContractVersion,
		TestID:             id,
		URL:                "https://example.com",
		Status:             contracts.StatusCompleted,
		TotalRequests:      10,
		SuccessfulRequests: 10,
		FailedRequests:     0,
		AverageLatencyMs:   25.5,
		P95LatencyMs:       40.0,
		RPS:                100.0,
		StatusCodes:        map[string]int{"200": 10},
		CompletedAt:        time.Now().UTC(),
	}

	inserted1, status1, err := saveMetricsTx(ctx, conn, payload)
	if err != nil || !inserted1 || status1 != contracts.StatusCompleted {
		t.Fatalf("first saveMetricsTx failed: inserted=%v status=%s err=%v", inserted1, status1, err)
	}

	inserted2, status2, err := saveMetricsTx(ctx, conn, payload)
	if err != nil || inserted2 || status2 != contracts.StatusCompleted {
		t.Fatalf("second saveMetricsTx should be idempotent no-op: inserted=%v status=%s err=%v", inserted2, status2, err)
	}

	var count int
	_ = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM test_results WHERE test_id = $1`, id).Scan(&count)
	if count != 1 {
		t.Fatalf("expected exactly 1 test_results row, got %d", count)
	}

	// 2. Cancelled test preserves 'cancelled' even if completed metrics arrive late
	idCancel, _ := contracts.NewUUID()
	_, err = conn.ExecContext(ctx, `
		INSERT INTO load_tests (id, test_name, url, method, timeout_ms, total_requests, concurrency, status)
		VALUES ($1, 'cancel-preserve', 'https://example.com', 'GET', 5000, 10, 2, 'cancelled')
	`, idCancel)
	if err != nil {
		t.Fatalf("insert cancelled load_test: %v", err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(`DELETE FROM load_tests WHERE id = $1`, idCancel) })

	payload.TestID = idCancel
	_, finalCancelStatus, err := saveMetricsTx(ctx, conn, payload)
	if err != nil {
		t.Fatalf("saveMetricsTx on cancelled test: %v", err)
	}
	if finalCancelStatus != contracts.StatusCancelled {
		t.Fatalf("expected finalStatus 'cancelled' preserved, got %q", finalCancelStatus)
	}
}
