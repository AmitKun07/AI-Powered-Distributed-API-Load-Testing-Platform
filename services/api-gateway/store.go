package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"shared/contracts"
	"shared/db"
)

// TestRecord represents a load_tests row combined with optional result metrics.
type TestRecord struct {
	TestID             string            `json:"test_id"`
	TestName           string            `json:"test_name"`
	URL                string            `json:"url"`
	Method             string            `json:"method"`
	Headers            map[string]string `json:"headers"`
	Body               string            `json:"body,omitempty"`
	TimeoutMs          int               `json:"timeout_ms"`
	TotalRequests      int               `json:"total_requests"`
	Concurrency        int               `json:"concurrency"`
	Status             string            `json:"status"`
	SuccessfulRequests int               `json:"successful_requests"`
	FailedRequests     int               `json:"failed_requests"`
	ErrorMessage       string            `json:"error_message,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
	StartedAt          *time.Time        `json:"started_at,omitempty"`
	CompletedAt        *time.Time        `json:"completed_at,omitempty"`
	Result             *TestResultRecord `json:"result,omitempty"`
}

// TestResultRecord represents a test_results row with all latency fields in milliseconds.
type TestResultRecord struct {
	ID                     int64          `json:"id"`
	TestID                 string         `json:"test_id"`
	URL                    string         `json:"url"`
	TotalRequests          int            `json:"total_requests"`
	SuccessfulRequests     int            `json:"successful_requests"`
	FailedRequests         int            `json:"failed_requests"`
	AverageLatencyMs       float64        `json:"average_latency_ms"`
	P50LatencyMs           float64        `json:"p50_latency_ms"`
	P90LatencyMs           float64        `json:"p90_latency_ms"`
	P95LatencyMs           float64        `json:"p95_latency_ms"`
	P99LatencyMs           float64        `json:"p99_latency_ms"`
	MinLatencyMs           float64        `json:"min_latency_ms"`
	MaxLatencyMs           float64        `json:"max_latency_ms"`
	RPS                    float64        `json:"rps"`
	ErrorRate              float64        `json:"error_rate"`
	DurationMs             float64        `json:"duration_ms"`
	StatusCodeDistribution map[string]int `json:"status_code_distribution"`
	ErrorDistribution      map[string]int `json:"error_distribution"`
	CreatedAt              time.Time      `json:"created_at"`
}

// ListTestsQuery configures filtering, sorting, and pagination.
type ListTestsQuery struct {
	Search string
	Status string
	Sort   string
	Page   int
	Limit  int
}

// ListTestsResponse is returned by GET /api/v1/tests.
type ListTestsResponse struct {
	Items      []TestRecord `json:"items"`
	Total      int          `json:"total"`
	Page       int          `json:"page"`
	Limit      int          `json:"limit"`
	TotalPages int          `json:"total_pages"`
}

// SummaryPoint represents a single completed test point for dashboard charts.
type SummaryPoint struct {
	TestID           string    `json:"test_id"`
	TestName         string    `json:"test_name"`
	URL              string    `json:"url"`
	Status           string    `json:"status"`
	RPS              float64   `json:"rps"`
	AverageLatencyMs float64   `json:"average_latency_ms"`
	P95LatencyMs     float64   `json:"p95_latency_ms"`
	Successful       int       `json:"successful_requests"`
	Failed           int       `json:"failed_requests"`
	ErrorRate        float64   `json:"error_rate"`
	CreatedAt        time.Time `json:"created_at"`
}

// DashboardSummary holds aggregate platform metrics.
type DashboardSummary struct {
	TotalTests       int            `json:"total_tests"`
	QueuedTests      int            `json:"queued_tests"`
	RunningTests     int            `json:"running_tests"`
	CompletedTests   int            `json:"completed_tests"`
	FailedTests      int            `json:"failed_tests"`
	CancelledTests   int            `json:"cancelled_tests"`
	AverageLatencyMs float64        `json:"average_latency_ms"`
	AverageRPS       float64        `json:"average_rps"`
	AverageErrorRate float64        `json:"average_error_rate"`
	RecentTests      []TestRecord   `json:"recent_tests"`
	TimeSeries       []SummaryPoint `json:"time_series"`
}

type Store struct {
	db *sql.DB
}

func NewStore(conn *sql.DB) *Store {
	return &Store{db: conn}
}

// CreateTestWithOutbox inserts a load_tests row and a claimed kafka_outbox row atomically
// so concurrent outbox relays cannot double-publish while the request handler performs
// its initial Kafka write.
func (s *Store) CreateTestWithOutbox(ctx context.Context, job contracts.LoadTestJob, topic string, payload []byte, ownerID string) error {
	headersJSON, err := json.Marshal(job.Headers)
	if err != nil {
		return err
	}
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO load_tests (
				id, test_name, url, method, headers, body, timeout_ms,
				total_requests, concurrency, status, created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)
		`,
			job.TestID,
			job.TestName,
			job.URL,
			job.Method,
			headersJSON,
			job.Body,
			job.TimeoutMs,
			job.Requests,
			job.Concurrency,
			contracts.StatusQueued,
			job.CreatedAt,
		)
		if err != nil {
			return fmt.Errorf("insert load_tests: %w", err)
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO kafka_outbox (
				test_id, topic, payload, status, claimed_by, claimed_at, lease_expires_at, next_attempt_at
			)
			VALUES ($1, $2, $3, 'processing', $4, NOW(), NOW() + interval '15 seconds', NOW())
		`, job.TestID, topic, payload, ownerID)
		if err != nil {
			return fmt.Errorf("insert kafka_outbox: %w", err)
		}
		return nil
	})
}

func (s *Store) MarkOutboxPublished(ctx context.Context, testID, ownerID string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE kafka_outbox
		SET status = 'published',
			published_at = NOW(),
			attempts = attempts + 1,
			claimed_by = '',
			lease_expires_at = NULL
		WHERE test_id = $1 AND claimed_by = $2 AND status IN ('pending', 'processing')
	`, testID, ownerID)
	return err
}

func (s *Store) ReleaseOutboxOnError(ctx context.Context, testID, ownerID, errMsg string, retryDelay time.Duration) error {
	nextAt := time.Now().UTC().Add(retryDelay)
	_, err := s.db.ExecContext(ctx, `
		UPDATE kafka_outbox
		SET status = 'pending',
			attempts = attempts + 1,
			last_error = $3,
			claimed_by = '',
			lease_expires_at = NULL,
			next_attempt_at = $4
		WHERE test_id = $1 AND claimed_by = $2 AND status = 'processing'
	`, testID, ownerID, errMsg, nextAt)
	return err
}

func (s *Store) GetTestByID(ctx context.Context, testID string) (*TestRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			lt.id::text, lt.test_name, lt.url, lt.method, lt.headers, lt.body,
			lt.timeout_ms, lt.total_requests, lt.concurrency, lt.status,
			lt.successful_requests, lt.failed_requests, lt.error_message,
			lt.created_at, lt.started_at, lt.completed_at,
			tr.id, tr.total_requests, tr.successful_requests, tr.failed_requests,
			tr.average_latency, tr.p50_latency, tr.p90_latency, tr.p95_latency, tr.p99_latency,
			tr.min_latency, tr.max_latency, tr.rps, tr.error_rate, tr.duration_ms,
			tr.status_code_distribution, tr.error_distribution, tr.created_at
		FROM load_tests lt
		LEFT JOIN test_results tr ON tr.test_id = lt.id
		WHERE lt.id = $1
	`, testID)

	rec, err := scanTestRecord(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rec, nil
}

func (s *Store) GetResultByTestID(ctx context.Context, testID string) (*TestResultRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			id, test_id::text, url, total_requests, successful_requests, failed_requests,
			average_latency, p50_latency, p90_latency, p95_latency, p99_latency,
			min_latency, max_latency, rps, error_rate, duration_ms,
			status_code_distribution, error_distribution, created_at
		FROM test_results
		WHERE test_id = $1
	`, testID)

	var res TestResultRecord
	var statusJSON, errJSON []byte
	err := row.Scan(
		&res.ID, &res.TestID, &res.URL, &res.TotalRequests, &res.SuccessfulRequests, &res.FailedRequests,
		&res.AverageLatencyMs, &res.P50LatencyMs, &res.P90LatencyMs, &res.P95LatencyMs, &res.P99LatencyMs,
		&res.MinLatencyMs, &res.MaxLatencyMs, &res.RPS, &res.ErrorRate, &res.DurationMs,
		&statusJSON, &errJSON, &res.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res.StatusCodeDistribution = decodeIntMap(statusJSON)
	res.ErrorDistribution = decodeIntMap(errJSON)
	return &res, nil
}

func (s *Store) ListTests(ctx context.Context, q ListTestsQuery) (*ListTestsResponse, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Limit < 1 {
		q.Limit = 20
	}
	if q.Limit > 100 {
		q.Limit = 100
	}

	whereClauses := []string{"1=1"}
	args := []any{}
	argIdx := 1

	if strings.TrimSpace(q.Search) != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("(lt.url ILIKE $%d OR lt.test_name ILIKE $%d)", argIdx, argIdx))
		args = append(args, "%"+strings.TrimSpace(q.Search)+"%")
		argIdx++
	}
	if strings.TrimSpace(q.Status) != "" && q.Status != "all" {
		whereClauses = append(whereClauses, fmt.Sprintf("lt.status = $%d", argIdx))
		args = append(args, strings.TrimSpace(q.Status))
		argIdx++
	}

	whereSQL := strings.Join(whereClauses, " AND ")

	var total int
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM load_tests lt WHERE %s", whereSQL)
	if err := s.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, err
	}

	orderBy := "lt.created_at DESC"
	switch q.Sort {
	case "oldest":
		orderBy = "lt.created_at ASC"
	case "rps_desc":
		orderBy = "COALESCE(tr.rps, 0) DESC, lt.created_at DESC"
	case "latency_asc":
		orderBy = "COALESCE(tr.average_latency, 99999999) ASC, lt.created_at DESC"
	}

	offset := (q.Page - 1) * q.Limit
	listQuery := fmt.Sprintf(`
		SELECT
			lt.id::text, lt.test_name, lt.url, lt.method, lt.headers, '' AS body,
			lt.timeout_ms, lt.total_requests, lt.concurrency, lt.status,
			lt.successful_requests, lt.failed_requests, lt.error_message,
			lt.created_at, lt.started_at, lt.completed_at,
			tr.id, tr.total_requests, tr.successful_requests, tr.failed_requests,
			tr.average_latency, tr.p50_latency, tr.p90_latency, tr.p95_latency, tr.p99_latency,
			tr.min_latency, tr.max_latency, tr.rps, tr.error_rate, tr.duration_ms,
			tr.status_code_distribution, tr.error_distribution, tr.created_at
		FROM load_tests lt
		LEFT JOIN test_results tr ON tr.test_id = lt.id
		WHERE %s
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, whereSQL, orderBy, argIdx, argIdx+1)

	queryArgs := append(args, q.Limit, offset)
	rows, err := s.db.QueryContext(ctx, listQuery, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]TestRecord, 0)
	for rows.Next() {
		rec, err := scanTestRecord(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	totalPages := (total + q.Limit - 1) / q.Limit
	if totalPages < 1 {
		totalPages = 1
	}

	return &ListTestsResponse{
		Items:      items,
		Total:      total,
		Page:       q.Page,
		Limit:      q.Limit,
		TotalPages: totalPages,
	}, nil
}

func (s *Store) CancelTest(ctx context.Context, testID string) (*TestRecord, bool, error) {
	var updated bool
	err := db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE load_tests
			SET status = 'cancelled',
				error_message = 'cancelled by user',
				completed_at = COALESCE(completed_at, NOW()),
				updated_at = NOW()
			WHERE id = $1 AND status IN ('queued', 'running')
		`, testID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			updated = true
			_, _ = tx.ExecContext(ctx, `
				UPDATE kafka_outbox SET status = 'failed', last_error = 'cancelled by user'
				WHERE test_id = $1 AND status = 'pending'
			`, testID)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	rec, err := s.GetTestByID(ctx, testID)
	return rec, updated, err
}

func (s *Store) GetSummary(ctx context.Context) (*DashboardSummary, error) {
	summary := &DashboardSummary{
		RecentTests: []TestRecord{},
		TimeSeries:  []SummaryPoint{},
	}

	err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'queued'),
			COUNT(*) FILTER (WHERE status = 'running'),
			COUNT(*) FILTER (WHERE status = 'completed'),
			COUNT(*) FILTER (WHERE status = 'failed'),
			COUNT(*) FILTER (WHERE status = 'cancelled')
		FROM load_tests
	`).Scan(
		&summary.TotalTests,
		&summary.QueuedTests,
		&summary.RunningTests,
		&summary.CompletedTests,
		&summary.FailedTests,
		&summary.CancelledTests,
	)
	if err != nil {
		return nil, err
	}

	err = s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(AVG(average_latency), 0),
			COALESCE(AVG(rps), 0),
			COALESCE(AVG(error_rate), 0)
		FROM test_results
	`).Scan(&summary.AverageLatencyMs, &summary.AverageRPS, &summary.AverageErrorRate)
	if err != nil {
		return nil, err
	}

	recent, err := s.ListTests(ctx, ListTestsQuery{Page: 1, Limit: 8, Sort: "newest"})
	if err != nil {
		return nil, err
	}
	summary.RecentTests = recent.Items

	rows, err := s.db.QueryContext(ctx, `
		SELECT
			lt.id::text, lt.test_name, lt.url, lt.status,
			tr.rps, tr.average_latency, tr.p95_latency,
			tr.successful_requests, tr.failed_requests, tr.error_rate,
			tr.created_at
		FROM test_results tr
		JOIN load_tests lt ON lt.id = tr.test_id
		ORDER BY tr.created_at DESC
		LIMIT 20
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pts := make([]SummaryPoint, 0)
	for rows.Next() {
		var p SummaryPoint
		if err := rows.Scan(
			&p.TestID, &p.TestName, &p.URL, &p.Status,
			&p.RPS, &p.AverageLatencyMs, &p.P95LatencyMs,
			&p.Successful, &p.Failed, &p.ErrorRate, &p.CreatedAt,
		); err != nil {
			return nil, err
		}
		pts = append(pts, p)
	}
	// Reverse to chronological order for charts
	for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
		pts[i], pts[j] = pts[j], pts[i]
	}
	summary.TimeSeries = pts
	return summary, nil
}

func (s *Store) GetLegacyResults(ctx context.Context, limit int) ([]TestResultRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			id, COALESCE(test_id::text, ''), url, total_requests, successful_requests, failed_requests,
			average_latency, p50_latency, p90_latency, p95_latency, p99_latency,
			min_latency, max_latency, rps, error_rate, duration_ms,
			status_code_distribution, error_distribution, created_at
		FROM test_results
		ORDER BY created_at DESC, id DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TestResultRecord, 0)
	for rows.Next() {
		var res TestResultRecord
		var statusJSON, errJSON []byte
		if err := rows.Scan(
			&res.ID, &res.TestID, &res.URL, &res.TotalRequests, &res.SuccessfulRequests, &res.FailedRequests,
			&res.AverageLatencyMs, &res.P50LatencyMs, &res.P90LatencyMs, &res.P95LatencyMs, &res.P99LatencyMs,
			&res.MinLatencyMs, &res.MaxLatencyMs, &res.RPS, &res.ErrorRate, &res.DurationMs,
			&statusJSON, &errJSON, &res.CreatedAt,
		); err != nil {
			return nil, err
		}
		res.StatusCodeDistribution = decodeIntMap(statusJSON)
		res.ErrorDistribution = decodeIntMap(errJSON)
		out = append(out, res)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTestRecord(row rowScanner) (*TestRecord, error) {
	var rec TestRecord
	var headersBytes []byte
	var startedAt, completedAt sql.NullTime

	var resID sql.NullInt64
	var resTotal, resSucc, resFail sql.NullInt64
	var resAvg, resP50, resP90, resP95, resP99, resMin, resMax, resRPS, resErrRate, resDur sql.NullFloat64
	var resStatusJSON, resErrJSON []byte
	var resCreatedAt sql.NullTime

	err := row.Scan(
		&rec.TestID, &rec.TestName, &rec.URL, &rec.Method, &headersBytes, &rec.Body,
		&rec.TimeoutMs, &rec.TotalRequests, &rec.Concurrency, &rec.Status,
		&rec.SuccessfulRequests, &rec.FailedRequests, &rec.ErrorMessage,
		&rec.CreatedAt, &startedAt, &completedAt,
		&resID, &resTotal, &resSucc, &resFail,
		&resAvg, &resP50, &resP90, &resP95, &resP99,
		&resMin, &resMax, &resRPS, &resErrRate, &resDur,
		&resStatusJSON, &resErrJSON, &resCreatedAt,
	)
	if err != nil {
		return nil, err
	}

	rec.Headers = map[string]string{}
	if len(headersBytes) > 0 {
		_ = json.Unmarshal(headersBytes, &rec.Headers)
	}
	if startedAt.Valid {
		t := startedAt.Time
		rec.StartedAt = &t
	}
	if completedAt.Valid {
		t := completedAt.Time
		rec.CompletedAt = &t
	}
	if resID.Valid {
		rec.Result = &TestResultRecord{
			ID:                     resID.Int64,
			TestID:                 rec.TestID,
			URL:                    rec.URL,
			TotalRequests:          int(resTotal.Int64),
			SuccessfulRequests:     int(resSucc.Int64),
			FailedRequests:         int(resFail.Int64),
			AverageLatencyMs:       resAvg.Float64,
			P50LatencyMs:           resP50.Float64,
			P90LatencyMs:           resP90.Float64,
			P95LatencyMs:           resP95.Float64,
			P99LatencyMs:           resP99.Float64,
			MinLatencyMs:           resMin.Float64,
			MaxLatencyMs:           resMax.Float64,
			RPS:                    resRPS.Float64,
			ErrorRate:              resErrRate.Float64,
			DurationMs:             resDur.Float64,
			StatusCodeDistribution: decodeIntMap(resStatusJSON),
			ErrorDistribution:      decodeIntMap(resErrJSON),
			CreatedAt:              resCreatedAt.Time,
		}
	}
	return &rec, nil
}

func decodeIntMap(raw []byte) map[string]int {
	out := map[string]int{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}
