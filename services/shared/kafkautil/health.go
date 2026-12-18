package kafkautil

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/segmentio/kafka-go"
)

// CheckReady verifies that at least one Kafka broker is reachable and responds
// with valid cluster/topic metadata within a bounded timeout.
func CheckReady(ctx context.Context, brokers []string, topics ...string) error {
	if len(brokers) == 0 {
		return fmt.Errorf("no kafka brokers configured")
	}

	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	dialer := &kafka.Dialer{
		Timeout:   2 * time.Second,
		DualStack: true,
	}

	var lastErr error
	for _, broker := range brokers {
		conn, err := dialer.DialContext(checkCtx, "tcp", broker)
		if err != nil {
			lastErr = err
			continue
		}
		_, err = conn.ReadPartitions(topics...)
		_ = conn.Close()
		if err == nil {
			return nil
		}
		// If auto-create topics hasn't created a topic yet before first message,
		// cluster metadata read without topic filter still proves broker readiness.
		if len(topics) > 0 {
			conn2, err2 := dialer.DialContext(checkCtx, "tcp", broker)
			if err2 == nil {
				_, metaErr := conn2.Controller()
				_ = conn2.Close()
				if metaErr == nil {
					return nil
				}
				err = metaErr
			}
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("kafka brokers unreachable")
	}
	return lastErr
}

// CheckTCP verifies TCP reachability to any Kafka broker.
func CheckTCP(ctx context.Context, brokers []string) error {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	var lastErr error
	for _, broker := range brokers {
		conn, err := dialer.DialContext(ctx, "tcp", broker)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return fmt.Errorf("no kafka brokers configured")
	}
	return lastErr
}
