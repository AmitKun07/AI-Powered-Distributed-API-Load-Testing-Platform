package main

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"time"

	"github.com/segmentio/kafka-go"

	"shared/cache"
	"shared/contracts"
	"shared/db"
	"shared/kafkautil"
)

const (
	maxOutboxAttempts = 10
	outboxLeaseSecs   = 30
)

type outboxRow struct {
	id       int64
	testID   string
	topic    string
	payload  []byte
	attempts int
}

// OutboxRelay claims pending or lease-expired kafka_outbox rows concurrently using
// PostgreSQL FOR UPDATE SKIP LOCKED and publishes them to Kafka with retries.
type OutboxRelay struct {
	relayID string
	db      *sql.DB
	writer  kafkautil.Writer
	cache   *cache.Client
	log     *slog.Logger
}

func NewOutboxRelay(conn *sql.DB, writer kafkautil.Writer, rdb *cache.Client, log *slog.Logger) *OutboxRelay {
	host, _ := os.Hostname()
	if host == "" {
		host = "gateway"
	}
	id, err := contracts.NewUUID()
	if err != nil {
		id = time.Now().Format("150405000")
	} else {
		id = id[:8]
	}
	return &OutboxRelay{
		relayID: host + "-" + id,
		db:      conn,
		writer:  writer,
		cache:   rdb,
		log:     log,
	}
}

func (r *OutboxRelay) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.processBatch(ctx)
		}
	}
}

// claimBatch atomically claims up to limit outbox entries exclusively for this relay instance.
func (r *OutboxRelay) claimBatch(ctx context.Context, limit int) ([]outboxRow, error) {
	var batch []outboxRow
	err := db.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			WITH candidates AS (
				SELECT o.id
				FROM kafka_outbox o
				JOIN load_tests lt ON lt.id = o.test_id
				WHERE lt.status = 'queued'
				  AND (
					(o.status = 'pending' AND o.next_attempt_at <= NOW())
					OR (o.status = 'processing' AND o.lease_expires_at < NOW())
				  )
				ORDER BY o.created_at ASC
				LIMIT $1
				FOR UPDATE OF o SKIP LOCKED
			)
			UPDATE kafka_outbox o
			SET status = 'processing',
				claimed_by = $2,
				claimed_at = NOW(),
				lease_expires_at = NOW() + ($3 * interval '1 second')
			FROM candidates
			WHERE o.id = candidates.id
			RETURNING o.id, o.test_id::text, o.topic, o.payload, o.attempts
		`, limit, r.relayID, outboxLeaseSecs)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var row outboxRow
			if err := rows.Scan(&row.id, &row.testID, &row.topic, &row.payload, &row.attempts); err != nil {
				return err
			}
			batch = append(batch, row)
		}
		return rows.Err()
	})
	return batch, err
}

func (r *OutboxRelay) processBatch(ctx context.Context) int {
	batch, err := r.claimBatch(ctx, 20)
	if err != nil {
		if ctx.Err() == nil && r.log != nil {
			r.log.Warn("outbox claim failed", "relay_id", r.relayID, "error", err.Error())
		}
		return 0
	}

	published := 0
	for _, item := range batch {
		pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := r.writer.WriteMessages(pubCtx, kafka.Message{
			Key:   []byte(item.testID),
			Value: item.payload,
		})
		cancel()

		if err == nil {
			_, _ = r.db.ExecContext(ctx, `
				UPDATE kafka_outbox
				SET status = 'published',
					published_at = NOW(),
					attempts = attempts + 1,
					claimed_by = '',
					lease_expires_at = NULL
				WHERE id = $1 AND claimed_by = $2
			`, item.id, r.relayID)
			published++
			if r.log != nil {
				r.log.Info("outbox published queued job", "relay_id", r.relayID, "test_id", item.testID)
			}
			continue
		}

		nextAttempts := item.attempts + 1
		if nextAttempts >= maxOutboxAttempts {
			errMsg := "failed to publish job to Kafka after retries: " + err.Error()
			_ = db.WithTx(ctx, r.db, func(tx *sql.Tx) error {
				_, e1 := tx.ExecContext(ctx, `
					UPDATE kafka_outbox
					SET status = 'failed',
						attempts = $2,
						last_error = $3,
						claimed_by = '',
						lease_expires_at = NULL
					WHERE id = $1 AND claimed_by = $4
				`, item.id, nextAttempts, errMsg, r.relayID)
				if e1 != nil {
					return e1
				}
				_, e2 := tx.ExecContext(ctx, `
					UPDATE load_tests
					SET status = 'failed', error_message = $2, completed_at = COALESCE(completed_at, NOW()), updated_at = NOW()
					WHERE id = $1 AND status = 'queued'
				`, item.testID, errMsg)
				return e2
			})
			if r.cache != nil {
				now := time.Now().UTC()
				r.cache.SetStatus(ctx, cache.TestStatusCache{
					TestID:       item.testID,
					Status:       contracts.StatusFailed,
					ErrorMessage: errMsg,
					CompletedAt:  &now,
					UpdatedAt:    now,
				})
			}
			if r.log != nil {
				r.log.Error("outbox permanently failed job", "relay_id", r.relayID, "test_id", item.testID, "error", err.Error())
			}
		} else {
			backoff := kafkautil.DefaultRetryPolicy().Backoff(nextAttempts)
			nextAt := time.Now().UTC().Add(backoff)
			_, _ = r.db.ExecContext(ctx, `
				UPDATE kafka_outbox
				SET status = 'pending',
					attempts = $2,
					last_error = $3,
					claimed_by = '',
					lease_expires_at = NULL,
					next_attempt_at = $4
				WHERE id = $1 AND claimed_by = $5
			`, item.id, nextAttempts, err.Error(), nextAt, r.relayID)
		}
	}
	return published
}
