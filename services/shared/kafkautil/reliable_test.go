package kafkautil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

type fakeWriter struct {
	failUntil int
	calls     int
	messages  []kafka.Message
}

func (f *fakeWriter) WriteMessages(_ context.Context, msgs ...kafka.Message) error {
	f.calls++
	if f.calls <= f.failUntil {
		return errors.New("broker unavailable")
	}
	f.messages = append(f.messages, msgs...)
	return nil
}

type fakeCommitter struct {
	committed []kafka.Message
	commitErr error
}

func (f *fakeCommitter) CommitMessages(_ context.Context, msgs ...kafka.Message) error {
	if f.commitErr != nil {
		return f.commitErr
	}
	f.committed = append(f.committed, msgs...)
	return nil
}

func fastPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   1 * time.Millisecond,
		MaxDelay:    5 * time.Millisecond,
	}
}

func TestHandleAndCommit_SuccessCommits(t *testing.T) {
	committer := &fakeCommitter{}
	dlq := &fakeWriter{}
	msg := kafka.Message{Topic: "metrics", Offset: 7, Key: []byte("k"), Value: []byte(`{"ok":true}`)}

	err := HandleAndCommit(context.Background(), committer, dlq, msg, fastPolicy(), nil, OutcomeHooks{}, func(context.Context, kafka.Message) error {
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(committer.committed) != 1 || committer.committed[0].Offset != 7 {
		t.Fatalf("expected offset 7 committed, got %+v", committer.committed)
	}
	if len(dlq.messages) != 0 {
		t.Fatalf("expected 0 DLQ messages")
	}
}

func TestHandleAndCommit_RetryExhaustedThenDLQSuccessCommits(t *testing.T) {
	committer := &fakeCommitter{}
	dlq := &fakeWriter{}
	retries := 0
	dlqSuccess := 0
	attempts := 0

	msg := kafka.Message{Topic: "metrics", Partition: 1, Offset: 42, Key: []byte("t1"), Value: []byte("bad")}
	err := HandleAndCommit(context.Background(), committer, dlq, msg, fastPolicy(), nil, OutcomeHooks{
		OnRetry:      func() { retries++ },
		OnDLQSuccess: func() { dlqSuccess++ },
	}, func(context.Context, kafka.Message) error {
		attempts++
		return errors.New("db timeout")
	})

	if err == nil {
		t.Fatalf("expected error from exhausted processing")
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts)
	}
	if retries != 2 {
		t.Fatalf("expected 2 retry callbacks, got %d", retries)
	}
	if dlqSuccess != 1 || len(dlq.messages) != 1 {
		t.Fatalf("expected 1 DLQ message, got %d", len(dlq.messages))
	}
	var env DLQEnvelope
	if uErr := json.Unmarshal(dlq.messages[0].Value, &env); uErr != nil {
		t.Fatalf("invalid DLQ envelope: %v", uErr)
	}
	if env.Offset != 42 || env.RawPayload != "bad" || env.Reason != "db timeout" {
		t.Fatalf("unexpected DLQ envelope: %+v", env)
	}
	if len(committer.committed) != 1 {
		t.Fatalf("expected commit after confirmed DLQ publish")
	}
}

func TestHandleAndCommit_DLQFailureSkipsCommit(t *testing.T) {
	committer := &fakeCommitter{}
	dlq := &fakeWriter{failUntil: 100}
	dlqFailure := 0

	msg := kafka.Message{Topic: "loadtest-jobs", Offset: 9, Value: []byte("poison")}
	err := HandleAndCommit(context.Background(), committer, dlq, msg, fastPolicy(), nil, OutcomeHooks{
		OnDLQFailure: func() { dlqFailure++ },
	}, func(context.Context, kafka.Message) error {
		return fmt.Errorf("%w: invalid json", ErrPermanent)
	})

	if err == nil {
		t.Fatalf("expected error when DLQ fails")
	}
	if dlqFailure != 1 {
		t.Fatalf("expected OnDLQFailure callback")
	}
	if len(committer.committed) != 0 {
		t.Fatalf("must NOT commit offset when DLQ publication failed")
	}
}

func TestHandleAndCommit_PermanentFailureSkipsRetriesAndPublishesDLQ(t *testing.T) {
	committer := &fakeCommitter{}
	dlq := &fakeWriter{}
	attempts := 0

	msg := kafka.Message{Topic: "loadtest-jobs", Offset: 3, Value: []byte("{bad")}
	_ = HandleAndCommit(context.Background(), committer, dlq, msg, fastPolicy(), nil, OutcomeHooks{}, func(context.Context, kafka.Message) error {
		attempts++
		return fmt.Errorf("%w: malformed", ErrPermanent)
	})

	if attempts != 1 {
		t.Fatalf("permanent failure must not retry processing, got %d attempts", attempts)
	}
	if len(dlq.messages) != 1 || len(committer.committed) != 1 {
		t.Fatalf("expected immediate DLQ + commit, dlq=%d committed=%d", len(dlq.messages), len(committer.committed))
	}
}

func TestHandleAndCommit_ShutdownCancelsBeforeCommit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	committer := &fakeCommitter{}
	dlq := &fakeWriter{}
	msg := kafka.Message{Topic: "loadtest-jobs", Offset: 11, Value: []byte("x")}

	err := HandleAndCommit(ctx, committer, dlq, msg, RetryPolicy{MaxAttempts: 3, BaseDelay: 50 * time.Millisecond, MaxDelay: 50 * time.Millisecond}, nil, OutcomeHooks{}, func(context.Context, kafka.Message) error {
		cancel()
		return errors.New("interrupted")
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if len(committer.committed) != 0 || len(dlq.messages) != 0 {
		t.Fatalf("must not commit or DLQ an unprocessed message interrupted by shutdown")
	}
}
