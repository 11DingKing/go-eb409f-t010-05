package notify

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotifySuccessOnFirstTry(t *testing.T) {
	var calls int32
	transport := &FuncTransport{
		SendFn: func(ctx context.Context, msg Message) error {
			atomic.AddInt32(&calls, 1)
			return nil
		},
	}
	n := New(transport, WithRetryDelay(time.Millisecond))
	msg, err := n.Notify(context.Background(), "dispatch", `{"id":"1"}`)
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	if msg.Status != StatusSent {
		t.Fatalf("expected sent, got %s", msg.Status)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}

func TestNotifyRetriesThenSucceeds(t *testing.T) {
	var calls int32
	transport := &FuncTransport{
		SendFn: func(ctx context.Context, msg Message) error {
			c := atomic.AddInt32(&calls, 1)
			if c < 3 {
				return errors.New("network down")
			}
			return nil
		},
	}
	n := New(transport, WithMaxRetries(3), WithRetryDelay(time.Millisecond))
	msg, err := n.Notify(context.Background(), "report", `{"id":"2"}`)
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	if msg.Status != StatusSent {
		t.Fatalf("expected sent, got %s", msg.Status)
	}
	if atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("expected 3 calls, got %d", calls)
	}
}

func TestNotifyDegradesAfterMaxRetries(t *testing.T) {
	var calls int32
	degradedCh := make(chan Message, 1)
	transport := &FuncTransport{
		SendFn: func(ctx context.Context, msg Message) error {
			atomic.AddInt32(&calls, 1)
			return errors.New("network unreachable")
		},
	}
	n := New(transport,
		WithMaxRetries(3),
		WithRetryDelay(time.Millisecond),
		WithOnDegraded(func(m Message) { degradedCh <- m }),
	)
	msg, err := n.Notify(context.Background(), "escalation", `{"id":"3"}`)
	if err == nil {
		t.Fatal("expected error after degradation")
	}
	if msg.Status != StatusDegraded {
		t.Fatalf("expected degraded, got %s", msg.Status)
	}
	if msg.ManualLog == "" {
		t.Fatal("expected non-empty manual log")
	}
	if atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("expected 3 attempts, got %d", calls)
	}
	// onDegraded callback should have fired.
	select {
	case <-degradedCh:
	case <-time.After(time.Second):
		t.Fatal("onDegraded callback not invoked")
	}
	// Message retained in outbox.
	if len(n.PendingMessages()) != 1 {
		t.Fatalf("expected 1 pending message, got %d", len(n.PendingMessages()))
	}
}

func TestNotifyRecoverPending(t *testing.T) {
	var networkOK int32 // 0 = down, 1 = up
	transport := &FuncTransport{
		SendFn: func(ctx context.Context, msg Message) error {
			if atomic.LoadInt32(&networkOK) == 0 {
				return errors.New("network down")
			}
			return nil
		},
	}
	n := New(transport, WithMaxRetries(2), WithRetryDelay(time.Millisecond))

	// Send while network is down → degrades.
	msg, err := n.Notify(context.Background(), "dispatch", `{"id":"4"}`)
	if err == nil {
		t.Fatal("expected degradation")
	}
	if msg.Status != StatusDegraded {
		t.Fatalf("expected degraded, got %s", msg.Status)
	}
	if len(n.PendingMessages()) != 1 {
		t.Fatalf("expected 1 pending, got %d", len(n.PendingMessages()))
	}

	// Network recovers.
	atomic.StoreInt32(&networkOK, 1)
	delivered := n.RecoverPending(context.Background())
	if delivered != 1 {
		t.Fatalf("expected 1 recovered, got %d", delivered)
	}
	if len(n.PendingMessages()) != 0 {
		t.Fatalf("expected 0 pending after recovery, got %d", len(n.PendingMessages()))
	}

	// Verify the message is now sent.
	msgs := n.AllMessages()
	if len(msgs) != 1 || msgs[0].Status != StatusSent {
		t.Fatalf("expected 1 sent message, got %+v", msgs)
	}
}

func TestNotifyIdempotentRetriesMultipleMessages(t *testing.T) {
	var calls int32
	transport := &FuncTransport{
		SendFn: func(ctx context.Context, msg Message) error {
			atomic.AddInt32(&calls, 1)
			return nil
		},
	}
	n := New(transport, WithRetryDelay(time.Millisecond))
	for i := 0; i < 5; i++ {
		_, err := n.Notify(context.Background(), "dispatch", `{"id":"x"}`)
		if err != nil {
			t.Fatalf("notify %d: %v", i, err)
		}
	}
	if len(n.AllMessages()) != 5 {
		t.Fatalf("expected 5 messages in outbox, got %d", len(n.AllMessages()))
	}
	if atomic.LoadInt32(&calls) != 5 {
		t.Fatalf("expected 5 calls, got %d", calls)
	}
}
