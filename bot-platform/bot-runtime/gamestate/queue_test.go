package gamestate

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestWriteQueueParksPoisonAndKeepsServing chứng minh lỗ hổng "một op hỏng cố
// định khoá toàn bộ persistence queue" đã được xử lý: op lỗi bị park sau
// queueMaxInlineAttempts lần thử, op sau đó trong queue vẫn tới đích.
func TestWriteQueueParksPoisonAndKeepsServing(t *testing.T) {
	originalAttempts := queueMaxInlineAttempts
	queueMaxInlineAttempts = 1 // park ngay sau lần thử đầu, test không phải chờ backoff
	defer func() { queueMaxInlineAttempts = originalAttempts }()

	queue := newWriteQueue(16)
	defer queue.Flush(context.Background())

	goodDone := make(chan struct{})
	queue.enqueue(writeOp{
		desc: "poison",
		apply: func(ctx context.Context, db *sql.DB) error {
			return errors.New("permanent failure: data too long")
		},
	})
	queue.enqueue(writeOp{
		desc: "good",
		apply: func(ctx context.Context, db *sql.DB) error {
			close(goodDone)
			return nil
		},
	})
	select {
	case <-goodDone:
	case <-time.After(5 * time.Second):
		t.Fatal("good op was never served — poison op still blocks the writer")
	}
	_, parked, lastErr := queue.Stats()
	if parked != 1 {
		t.Fatalf("expected 1 parked op, got %d", parked)
	}
	if lastErr == nil {
		t.Fatal("expected lastErr to record the poison failure")
	}
}

// TestWriteQueueParkedRotation chứng minh retry xoay vòng: op lỗi không độc
// chiếm writer, op thành công phía sau vẫn có lượt.
func TestWriteQueueParkedRotation(t *testing.T) {
	queue := newWriteQueue(16)
	defer queue.Flush(context.Background())

	var goodRuns int32
	poison := writeOp{
		desc: "poison",
		apply: func(ctx context.Context, db *sql.DB) error {
			return errors.New("still broken")
		},
	}
	good := writeOp{
		desc: "good",
		apply: func(ctx context.Context, db *sql.DB) error {
			atomic.AddInt32(&goodRuns, 1)
			return nil
		},
	}

	queue.mu.Lock()
	queue.parked = append(queue.parked, poison, good)
	queue.mu.Unlock()

	// Lượt 1: poison ở đầu — thất bại, xoay xuống cuối.
	queue.retryOneParked()
	// Lượt 2: good ở đầu — thành công, rời danh sách.
	queue.retryOneParked()
	// Lượt 3: poison lại ở đầu — tiếp tục xoay.
	queue.retryOneParked()

	if got := atomic.LoadInt32(&goodRuns); got != 1 {
		t.Fatalf("good op should have run exactly once, ran %d times", got)
	}
	_, parked, _ := queue.Stats()
	if parked != 1 {
		t.Fatalf("only the poison op should remain parked, parked=%d", parked)
	}
}

// TestWriteQueueFlushDrainsParked chứng minh Flush thử nốt các op đã park trước
// khi kết thúc (không bỏ rơi op nào đã nhận).
func TestWriteQueueFlushDrainsParked(t *testing.T) {
	originalAttempts := queueMaxInlineAttempts
	queueMaxInlineAttempts = 1
	defer func() { queueMaxInlineAttempts = originalAttempts }()

	queue := newWriteQueue(16)
	var goodRuns int32
	queue.enqueue(writeOp{
		desc: "poison",
		apply: func(ctx context.Context, db *sql.DB) error {
			return errors.New("permanent failure")
		},
	})
	queue.enqueue(writeOp{
		desc: "good",
		apply: func(ctx context.Context, db *sql.DB) error {
			atomic.AddInt32(&goodRuns, 1)
			return nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if queue.Flush(ctx) {
		t.Fatal("flush must report incomplete when a parked op still fails")
	}
	if got := atomic.LoadInt32(&goodRuns); got != 1 {
		t.Fatalf("good op should have been applied exactly once, ran %d times", got)
	}
}
