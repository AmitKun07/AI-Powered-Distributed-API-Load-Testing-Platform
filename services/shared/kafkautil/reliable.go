package kafkautil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"time"

	"github.com/segmentio/kafka-go"
)

// ErrPermanent indicates a message cannot succeed on retry (e.g. malformed JSON or SSRF block)
// and should be routed directly to the DLQ.
var ErrPermanent = errors.New("permanent message failure")

// RetryPolicy configures bounded exponential backoff with jitter.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
}

// DefaultRetryPolicy returns bounded retry settings suitable for Kafka operations.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 4,
		BaseDelay:   300 * time.Millisecond,
		MaxDelay:    5 * time.Second,
	}
}

// Backoff returns exponential backoff with full jitter for 1-based attempt >= 1.
func (p RetryPolicy) Backoff(attempt int) time.Duration {
	base := p.BaseDelay
	if base <= 0 {
		base = 250 * time.Millisecond
	}
	maxD := p.MaxDelay
	if maxD <= 0 {
		maxD = 5 * time.Second
	}
	exp := float64(base) * math.Pow(2, float64(max(0, attempt-1)))
	capped := time.Duration(min(exp, float64(maxD)))
	if capped <= 1 {
		return capped
	}
	// Equal jitter in [capped/2, capped] to prevent thundering herd while bounding wait.
	half := capped / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// Writer abstracts kafka.Writer for reliable publishing and deterministic unit tests.
type Writer interface {
	WriteMessages(ctx context.Context, msgs ...kafka.Message) error
}

// Committer abstracts kafka.Reader offset commit for deterministic unit tests.
type Committer interface {
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
}

// DLQEnvelope wraps failed messages with original metadata and error diagnostics.
type DLQEnvelope struct {
	Reason     string    `json:"reason"`
	RawPayload string    `json:"raw_payload"`
	Topic      string    `json:"topic"`
	Partition  int       `json:"partition"`
	Offset     int64     `json:"offset"`
	FailedAt   time.Time `json:"failed_at"`
}

// PublishWithRetry publishes a Kafka message using bounded retries and exponential backoff.
func PublishWithRetry(
	ctx context.Context,
	w Writer,
	msg kafka.Message,
	policy RetryPolicy,
	onRetry func(attempt int, err error),
) error {
	if w == nil {
		return fmt.Errorf("kafka writer is nil")
	}
	attempts := policy.MaxAttempts
	if attempts <= 0 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := w.WriteMessages(pubCtx, msg)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if onRetry != nil {
			onRetry(attempt, err)
		}
		if attempt < attempts {
			delay := policy.Backoff(attempt)
			select {
			case <-ctx.Done():
				return fmt.Errorf("publish cancelled during retry backoff: %w", ctx.Err())
			case <-time.After(delay):
			}
		}
	}
	return lastErr
}

// PublishToDLQ writes a failed message envelope to the DLQ using bounded retries.
// Uses a detached bounded context so graceful shutdown does not drop an already-failed in-flight message.
func PublishToDLQ(
	dlqWriter Writer,
	orig kafka.Message,
	reason string,
	policy RetryPolicy,
	onRetry func(attempt int, err error),
) error {
	if dlqWriter == nil {
		return fmt.Errorf("dlq writer is nil")
	}
	env := DLQEnvelope{
		Reason:     reason,
		RawPayload: string(orig.Value),
		Topic:      orig.Topic,
		Partition:  orig.Partition,
		Offset:     orig.Offset,
		FailedAt:   time.Now().UTC(),
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("marshal dlq envelope: %w", err)
	}

	dlqCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	return PublishWithRetry(dlqCtx, dlqWriter, kafka.Message{
		Key:   orig.Key,
		Value: payload,
	}, policy, onRetry)
}

// OutcomeHooks records observability callbacks during message handling.
type OutcomeHooks struct {
	OnRetry      func()
	OnDLQSuccess func()
	OnDLQFailure func()
	OnCommitErr  func()
}

// HandleAndCommit executes handler with bounded retries for retryable errors,
// routes permanent or retry-exhausted failures to the DLQ, and commits the Kafka offset
// ONLY after successful processing OR confirmed DLQ publication.
func HandleAndCommit(
	ctx context.Context,
	reader Committer,
	dlqWriter Writer,
	msg kafka.Message,
	policy RetryPolicy,
	log *slog.Logger,
	hooks OutcomeHooks,
	handler func(context.Context, kafka.Message) error,
) error {
	attempts := policy.MaxAttempts
	if attempts <= 0 {
		attempts = 1
	}

	var procErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		procErr = handler(ctx, msg)
		if procErr == nil {
			break
		}
		if errors.Is(procErr, ErrPermanent) {
			break
		}
		if attempt < attempts {
			if hooks.OnRetry != nil {
				hooks.OnRetry()
			}
			if log != nil {
				log.Warn("retryable message failure, backing off",
					"topic", msg.Topic,
					"offset", msg.Offset,
					"attempt", attempt,
					"error", procErr.Error(),
				)
			}
			select {
			case <-ctx.Done():
				// Do not commit an unprocessed message interrupted by shutdown.
				return ctx.Err()
			case <-time.After(policy.Backoff(attempt)):
			}
		}
	}

	if procErr != nil {
		if log != nil {
			log.Error("message processing failed, publishing to DLQ",
				"topic", msg.Topic,
				"offset", msg.Offset,
				"error", procErr.Error(),
			)
		}
		dlqErr := PublishToDLQ(dlqWriter, msg, procErr.Error(), policy, func(_ int, _ error) {
			if hooks.OnRetry != nil {
				hooks.OnRetry()
			}
		})
		if dlqErr != nil {
			if hooks.OnDLQFailure != nil {
				hooks.OnDLQFailure()
			}
			if log != nil {
				log.Error("DLQ publish failed; skipping offset commit to avoid message loss",
					"topic", msg.Topic,
					"offset", msg.Offset,
					"error", dlqErr.Error(),
				)
			}
			return fmt.Errorf("process failed (%v) and dlq publish failed (%w)", procErr, dlqErr)
		}
		if hooks.OnDLQSuccess != nil {
			hooks.OnDLQSuccess()
		}
	}

	commitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := reader.CommitMessages(commitCtx, msg); err != nil {
		if hooks.OnCommitErr != nil {
			hooks.OnCommitErr()
		}
		if log != nil {
			log.Warn("kafka commit failed", "topic", msg.Topic, "offset", msg.Offset, "error", err.Error())
		}
		return err
	}
	return procErr
}
