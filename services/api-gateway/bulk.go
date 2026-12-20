package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/segmentio/kafka-go"

	"shared/cache"
	"shared/contracts"
	"shared/db"
	"shared/validate"
)

type BulkTestRecord struct {
	BulkTestID     string       `json:"bulk_test_id"`
	Name           string       `json:"name"`
	Status         string       `json:"status"`
	TotalItems     int          `json:"total_items"`
	QueuedItems    int          `json:"queued_items"`
	RunningItems   int          `json:"running_items"`
	CompletedItems int          `json:"completed_items"`
	FailedItems    int          `json:"failed_items"`
	CancelledItems int          `json:"cancelled_items"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	Tests          []TestRecord `json:"tests,omitempty"`
}

type ListBulkTestsResponse struct {
	Items      []BulkTestRecord `json:"items"`
	Total      int              `json:"total"`
	Page       int              `json:"page"`
	Limit      int              `json:"limit"`
	TotalPages int              `json:"total_pages"`
}

type bulkJobSpec struct {
	job     contracts.LoadTestJob
	payload []byte
	ownerID string
}

type createBulkTestPayload struct {
	Name  string              `json:"name"`
	Tests []createTestPayload `json:"tests"`
}

func computeBulkStatus(total, queued, running, completed, failed, cancelled int) string {
	if total == 0 {
		return "completed"
	}
	if running > 0 || (queued > 0 && (completed > 0 || failed > 0 || cancelled > 0)) {
		return "running"
	}
	if queued == total {
		return "queued"
	}
	if completed == total {
		return "completed"
	}
	if cancelled == total {
		return "cancelled"
	}
	if failed == total {
		return "failed"
	}
	return "partial"
}

func (s *Store) CreateBulkTestWithQuotaAndOutbox(
	ctx context.Context,
	sessionID string,
	bulkID string,
	bulkName string,
	quota QuotaPolicy,
	topic string,
	specs []bulkJobSpec,
) error {
	if !contracts.IsValidUUID(sessionID) {
		return &QuotaError{Code: "SESSION_INVALID", Message: "Valid anonymous session is required"}
	}
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := lockSessionTx(ctx, tx, sessionID); err != nil {
			return err
		}
		if err := reapSessionStaleJobsTx(ctx, tx, sessionID, quota.StaleRunningAfter); err != nil {
			return err
		}

		if quota.MaxActiveTests > 0 {
			var activeCount int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM load_tests
				WHERE session_id = $1 AND status IN ('queued', 'running')
			`, sessionID).Scan(&activeCount); err != nil {
				return err
			}
			if activeCount >= quota.MaxActiveTests {
				return &QuotaError{
					Code:    "SESSION_TEST_LIMIT_REACHED",
					Message: fmt.Sprintf("Wait for active tests to finish before launching a bulk batch (max active limit: %d).", quota.MaxActiveTests),
				}
			}
		}

		if quota.GlobalMaxActiveTests > 0 {
			// Serialize global active-test admission across concurrent sessions and Gateway replicas.
			if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7249103841)`); err != nil {
				return err
			}
			var globalActive int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM load_tests
				WHERE status IN ('queued', 'running')
			`).Scan(&globalActive); err != nil {
				return err
			}
			if globalActive+len(specs) > quota.GlobalMaxActiveTests {
				return &QuotaError{
					Code:    "PLATFORM_CAPACITY_REACHED",
					Message: "Platform is temporarily at maximum active load-test capacity; please retry shortly.",
				}
			}
		}

		if quota.MaxBulkTestsHour > 0 {
			var hourlyBulk int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM bulk_tests
				WHERE session_id = $1 AND created_at >= NOW() - interval '1 hour'
			`, sessionID).Scan(&hourlyBulk); err != nil {
				return err
			}
			if hourlyBulk >= quota.MaxBulkTestsHour {
				return &QuotaError{
					Code:    "SESSION_BULK_LIMIT_REACHED",
					Message: fmt.Sprintf("Hourly bulk test limit reached (%d bulk runs per hour).", quota.MaxBulkTestsHour),
				}
			}
		}

		if quota.MaxTestsPerHour > 0 {
			var hourlyTests int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM load_tests
				WHERE session_id = $1 AND created_at >= NOW() - interval '1 hour'
			`, sessionID).Scan(&hourlyTests); err != nil {
				return err
			}
			if hourlyTests+len(specs) > quota.MaxTestsPerHour {
				return &QuotaError{
					Code:    "SESSION_HOURLY_QUOTA_EXCEEDED",
					Message: fmt.Sprintf("Launching %d child tests would exceed your hourly quota (%d/%d used).", len(specs), hourlyTests, quota.MaxTestsPerHour),
				}
			}
		}

		now := time.Now().UTC()
		_, err := tx.ExecContext(ctx, `
			INSERT INTO bulk_tests (id, session_id, name, status, total_items, created_at, updated_at)
			VALUES ($1, $2, $3, 'queued', $4, $5, $5)
		`, bulkID, sessionID, bulkName, len(specs), now)
		if err != nil {
			return fmt.Errorf("insert bulk_tests: %w", err)
		}

		for _, sp := range specs {
			sp.job.SessionID = sessionID
			sp.job.BulkTestID = bulkID
			if err := insertTestAndOutboxTx(ctx, tx, sp.job, topic, sp.payload, sp.ownerID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ListBulkTests(ctx context.Context, sessionID string, page, limit int) (*ListBulkTestsResponse, error) {
	if !contracts.IsValidUUID(sessionID) {
		return &ListBulkTestsResponse{Items: []BulkTestRecord{}, Total: 0, Page: 1, Limit: 20, TotalPages: 1}, nil
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bulk_tests WHERE session_id = $1`, sessionID).Scan(&total); err != nil {
		return nil, err
	}

	offset := (page - 1) * limit
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			bt.id::text,
			bt.name,
			bt.total_items,
			bt.created_at,
			bt.updated_at,
			COUNT(lt.id) FILTER (WHERE lt.status = 'queued') AS queued_items,
			COUNT(lt.id) FILTER (WHERE lt.status = 'running') AS running_items,
			COUNT(lt.id) FILTER (WHERE lt.status = 'completed') AS completed_items,
			COUNT(lt.id) FILTER (WHERE lt.status = 'failed') AS failed_items,
			COUNT(lt.id) FILTER (WHERE lt.status = 'cancelled') AS cancelled_items
		FROM bulk_tests bt
		LEFT JOIN load_tests lt ON lt.bulk_test_id = bt.id AND lt.session_id = bt.session_id
		WHERE bt.session_id = $1
		GROUP BY bt.id, bt.name, bt.total_items, bt.created_at, bt.updated_at
		ORDER BY bt.created_at DESC
		LIMIT $2 OFFSET $3
	`, sessionID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]BulkTestRecord, 0)
	for rows.Next() {
		var rec BulkTestRecord
		if err := rows.Scan(
			&rec.BulkTestID, &rec.Name, &rec.TotalItems, &rec.CreatedAt, &rec.UpdatedAt,
			&rec.QueuedItems, &rec.RunningItems, &rec.CompletedItems, &rec.FailedItems, &rec.CancelledItems,
		); err != nil {
			return nil, err
		}
		rec.Status = computeBulkStatus(rec.TotalItems, rec.QueuedItems, rec.RunningItems, rec.CompletedItems, rec.FailedItems, rec.CancelledItems)
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	totalPages := (total + limit - 1) / limit
	if totalPages < 1 {
		totalPages = 1
	}
	return &ListBulkTestsResponse{
		Items:      items,
		Total:      total,
		Page:       page,
		Limit:      limit,
		TotalPages: totalPages,
	}, nil
}

func (s *Store) GetBulkTestByID(ctx context.Context, bulkID, sessionID string) (*BulkTestRecord, error) {
	if !contracts.IsValidUUID(bulkID) || !contracts.IsValidUUID(sessionID) {
		return nil, nil
	}

	var rec BulkTestRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT id::text, name, total_items, created_at, updated_at
		FROM bulk_tests
		WHERE id = $1 AND session_id = $2
	`, bulkID, sessionID).Scan(&rec.BulkTestID, &rec.Name, &rec.TotalItems, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT
			lt.id::text, COALESCE(lt.session_id::text, ''), COALESCE(lt.bulk_test_id::text, ''),
			lt.test_name, lt.url, lt.method, lt.headers, lt.body,
			lt.timeout_ms, lt.total_requests, lt.concurrency, lt.status,
			lt.successful_requests, lt.failed_requests, lt.error_message,
			lt.created_at, lt.started_at, lt.completed_at,
			tr.id, tr.total_requests, tr.successful_requests, tr.failed_requests,
			tr.average_latency, tr.p50_latency, tr.p90_latency, tr.p95_latency, tr.p99_latency,
			tr.min_latency, tr.max_latency, tr.rps, tr.error_rate, tr.duration_ms,
			tr.status_code_distribution, tr.error_distribution, tr.created_at
		FROM load_tests lt
		LEFT JOIN test_results tr ON tr.test_id = lt.id
		WHERE lt.bulk_test_id = $1 AND lt.session_id = $2
		ORDER BY lt.created_at ASC
	`, bulkID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	rec.Tests = make([]TestRecord, 0)
	for rows.Next() {
		child, err := scanTestRecord(rows)
		if err != nil {
			return nil, err
		}
		rec.Tests = append(rec.Tests, *child)
		switch child.Status {
		case contracts.StatusQueued:
			rec.QueuedItems++
		case contracts.StatusRunning:
			rec.RunningItems++
		case contracts.StatusCompleted:
			rec.CompletedItems++
		case contracts.StatusFailed:
			rec.FailedItems++
		case contracts.StatusCancelled:
			rec.CancelledItems++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rec.Status = computeBulkStatus(rec.TotalItems, rec.QueuedItems, rec.RunningItems, rec.CompletedItems, rec.FailedItems, rec.CancelledItems)
	return &rec, nil
}

func (s *Store) CancelBulkTest(ctx context.Context, bulkID, sessionID string) (*BulkTestRecord, []string, error) {
	if !contracts.IsValidUUID(bulkID) || !contracts.IsValidUUID(sessionID) {
		return nil, nil, nil
	}

	var cancelledIDs []string
	var found bool
	err := db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM bulk_tests WHERE id = $1 AND session_id = $2)`, bulkID, sessionID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return nil
		}
		found = true

		rows, err := tx.QueryContext(ctx, `
			UPDATE load_tests
			SET status = 'cancelled',
				error_message = 'cancelled by user',
				completed_at = COALESCE(completed_at, NOW()),
				updated_at = NOW()
			WHERE bulk_test_id = $1 AND session_id = $2 AND status IN ('queued', 'running')
			RETURNING id::text
		`, bulkID, sessionID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tid string
			if err := rows.Scan(&tid); err == nil {
				cancelledIDs = append(cancelledIDs, tid)
			}
		}
		rows.Close()

		if len(cancelledIDs) > 0 {
			_, _ = tx.ExecContext(ctx, `
				UPDATE kafka_outbox
				SET status = 'failed', last_error = 'cancelled by user'
				WHERE test_id IN (SELECT id FROM load_tests WHERE bulk_test_id = $1 AND session_id = $2)
				  AND status IN ('pending', 'processing')
			`, bulkID, sessionID)
		}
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
			WHERE bt.id = $1 AND bt.session_id = $2
		`, bulkID, sessionID)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, nil
	}
	rec, err := s.GetBulkTestByID(ctx, bulkID, sessionID)
	return rec, cancelledIDs, err
}

func (s *Store) DeleteBulkTest(ctx context.Context, bulkID, sessionID string) ([]string, bool, error) {
	if !contracts.IsValidUUID(bulkID) || !contracts.IsValidUUID(sessionID) {
		return nil, false, nil
	}

	var childIDs []string
	var deleted bool
	err := db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT id::text FROM load_tests WHERE bulk_test_id = $1 AND session_id = $2
		`, bulkID, sessionID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tid string
			if err := rows.Scan(&tid); err == nil {
				childIDs = append(childIDs, tid)
			}
		}
		rows.Close()

		res, err := tx.ExecContext(ctx, `
			DELETE FROM bulk_tests WHERE id = $1 AND session_id = $2
		`, bulkID, sessionID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		deleted = n > 0
		return nil
	})
	return childIDs, deleted, err
}

func (s *Server) CreateBulkTest(c *gin.Context) {
	if s.cfg != nil && s.cfg.DisableNewTests {
		writeAPIError(c, http.StatusServiceUnavailable, "TESTS_TEMPORARILY_DISABLED", "New load tests are temporarily paused for maintenance. Existing history remains available.")
		return
	}
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}

	var raw createBulkTestPayload
	if err := c.ShouldBindJSON(&raw); err != nil {
		writeAPIError(c, http.StatusBadRequest, "INVALID_JSON", "Invalid JSON request body")
		return
	}

	if len(raw.Tests) == 0 {
		writeAPIError(c, http.StatusBadRequest, "EMPTY_BULK_TESTS", "At least one test item is required")
		return
	}
	maxItems := s.cfg.AnonymousMaxBulkItems
	if maxItems <= 0 {
		maxItems = 5
	}
	if len(raw.Tests) > maxItems {
		writeAPIError(c, http.StatusTooManyRequests, "BULK_ITEM_LIMIT_EXCEEDED", fmt.Sprintf("Bulk test cannot exceed %d items per batch.", maxItems))
		return
	}

	bulkID, err := contracts.NewUUID()
	if err != nil {
		writeAPIError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to initialize bulk test")
		return
	}

	limits := s.effectiveTestValidationLimits()
	now := time.Now().UTC()
	specs := make([]bulkJobSpec, 0, len(raw.Tests))

	for idx, item := range raw.Tests {
		reqCount := item.Requests
		if reqCount == 0 && item.TotalRequests > 0 {
			reqCount = item.TotalRequests
		}
		clean, err := validate.ValidateTestInput(c.Request.Context(), validate.TestInput{
			TestName:    item.TestName,
			URL:         item.URL,
			Method:      item.Method,
			Headers:     item.Headers,
			Body:        item.Body,
			Requests:    reqCount,
			Concurrency: item.Concurrency,
			TimeoutMs:   item.TimeoutMs,
		}, limits)
		if err != nil {
			writeAPIError(c, http.StatusBadRequest, "VALIDATION_ERROR", fmt.Sprintf("Item #%d: %s", idx+1, err.Error()))
			return
		}

		testID, err := contracts.NewUUID()
		if err != nil {
			writeAPIError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to initialize child test")
			return
		}
		testName := clean.TestName
		if testName == "" {
			testName = fmt.Sprintf("Batch #%d", idx+1)
		}
		job := contracts.LoadTestJob{
			Version:     contracts.ContractVersion,
			TestID:      testID,
			SessionID:   sessionID,
			BulkTestID:  bulkID,
			TestName:    testName,
			URL:         clean.URL,
			Method:      clean.Method,
			Headers:     clean.Headers,
			Body:        clean.Body,
			Requests:    clean.Requests,
			Concurrency: clean.Concurrency,
			TimeoutMs:   clean.TimeoutMs,
			CreatedAt:   now.Add(time.Duration(idx) * time.Millisecond),
		}
		payloadBytes, err := contracts.MarshalJob(job)
		if err != nil {
			writeAPIError(c, http.StatusBadRequest, "SERIALIZATION_ERROR", err.Error())
			return
		}
		specs = append(specs, bulkJobSpec{
			job:     job,
			payload: payloadBytes,
			ownerID: "bulk-" + testID[:8],
		})
	}

	bulkName := strings.TrimSpace(raw.Name)
	if bulkName == "" {
		bulkName = fmt.Sprintf("Bulk Suite (%d targets)", len(specs))
	}

	if err := s.store.CreateBulkTestWithQuotaAndOutbox(c.Request.Context(), sessionID, bulkID, bulkName, s.quotaPolicy(), s.cfg.KafkaJobsTopic, specs); err != nil {
		var qErr *QuotaError
		if errors.As(err, &qErr) {
			status := http.StatusTooManyRequests
			if qErr.Code == "SESSION_INVALID" {
				status = http.StatusUnauthorized
			}
			writeAPIError(c, status, qErr.Code, qErr.Message)
			return
		}
		s.log.Error("failed to create bulk test", "session_id", sessionID, "error", err.Error())
		writeAPIError(c, http.StatusInternalServerError, "DB_ERROR", "Failed to store bulk test")
		return
	}

	testIDs := make([]string, 0, len(specs))
	for _, sp := range specs {
		testIDs = append(testIDs, sp.job.TestID)
		s.cache.SetStatus(c.Request.Context(), cache.TestStatusCache{
			TestID:        sp.job.TestID,
			Status:        contracts.StatusQueued,
			TotalRequests: sp.job.Requests,
			UpdatedAt:     sp.job.CreatedAt,
		})
		if s.kafkaWriter != nil {
			pubCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			pubErr := s.kafkaWriter.WriteMessages(pubCtx, kafka.Message{
				Key:   []byte(sp.job.TestID),
				Value: sp.payload,
			})
			cancel()
			if pubErr != nil {
				_ = s.store.ReleaseOutboxOnError(c.Request.Context(), sp.job.TestID, sp.ownerID, pubErr.Error(), 2*time.Second)
			} else {
				_ = s.store.MarkOutboxPublished(c.Request.Context(), sp.job.TestID, sp.ownerID)
			}
		}
	}

	c.JSON(http.StatusAccepted, gin.H{
		"bulk_test_id": bulkID,
		"name":         bulkName,
		"status":       "queued",
		"total_items":  len(specs),
		"test_ids":     testIDs,
		"created_at":   now,
	})
}

func (s *Server) ListBulkTestsHandler(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "15"))

	resp, err := s.store.ListBulkTests(c.Request.Context(), sessionID, page, limit)
	if err != nil {
		s.log.Error("list bulk tests failed", "error", err.Error())
		writeAPIError(c, http.StatusInternalServerError, "DB_ERROR", "Failed to load bulk test history")
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *Server) GetBulkTestHandler(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		writeAPIError(c, http.StatusBadRequest, "INVALID_UUID", "Invalid bulk test ID")
		return
	}

	rec, err := s.store.GetBulkTestByID(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("get bulk test failed", "bulk_id", id, "error", err.Error())
		writeAPIError(c, http.StatusInternalServerError, "DB_ERROR", "Failed to retrieve bulk test")
		return
	}
	if rec == nil {
		writeAPIError(c, http.StatusNotFound, "NOT_FOUND", "Bulk test not found")
		return
	}
	c.JSON(http.StatusOK, rec)
}

func (s *Server) CancelBulkTestHandler(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		writeAPIError(c, http.StatusBadRequest, "INVALID_UUID", "Invalid bulk test ID")
		return
	}

	rec, cancelledIDs, err := s.store.CancelBulkTest(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("cancel bulk test failed", "bulk_id", id, "error", err.Error())
		writeAPIError(c, http.StatusInternalServerError, "DB_ERROR", "Failed to cancel bulk test")
		return
	}
	if rec == nil {
		writeAPIError(c, http.StatusNotFound, "NOT_FOUND", "Bulk test not found")
		return
	}

	now := time.Now().UTC()
	for _, tid := range cancelledIDs {
		s.cache.SetStatus(c.Request.Context(), cache.TestStatusCache{
			TestID:      tid,
			Status:      contracts.StatusCancelled,
			CompletedAt: &now,
			UpdatedAt:   now,
		})
	}
	c.JSON(http.StatusOK, rec)
}

func (s *Server) DeleteBulkTestHandler(c *gin.Context) {
	sessionID, ok := sessionIDFromContext(c)
	if !ok {
		writeAPIError(c, http.StatusUnauthorized, "SESSION_REQUIRED", "Valid anonymous session is required")
		return
	}
	id := c.Param("id")
	if !contracts.IsValidUUID(id) {
		writeAPIError(c, http.StatusBadRequest, "INVALID_UUID", "Invalid bulk test ID")
		return
	}

	childIDs, deleted, err := s.store.DeleteBulkTest(c.Request.Context(), id, sessionID)
	if err != nil {
		s.log.Error("delete bulk test failed", "bulk_id", id, "error", err.Error())
		writeAPIError(c, http.StatusInternalServerError, "DB_ERROR", "Failed to delete bulk test")
		return
	}
	if !deleted {
		writeAPIError(c, http.StatusNotFound, "NOT_FOUND", "Bulk test not found")
		return
	}

	for _, tid := range childIDs {
		s.cache.InvalidateTest(c.Request.Context(), tid)
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true, "bulk_test_id": id})
}
