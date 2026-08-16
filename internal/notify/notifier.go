package notify

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// MessageStatus represents the delivery state of an outbox message.
type MessageStatus int

const (
	StatusPending MessageStatus = iota
	StatusSent
	StatusDegraded
)

func (s MessageStatus) String() string {
	switch s {
	case StatusSent:
		return "sent"
	case StatusDegraded:
		return "degraded"
	default:
		return "pending"
	}
}

// Errors for the notifier.
var (
	ErrMaxRetriesExceeded   = errors.New("max retries exceeded, degraded to manual phone notification")
	ErrTransportUnavailable = errors.New("transport unavailable")
)

// Message is a single outbox entry describing a notification to deliver.
type Message struct {
	ID          string
	Type        string
	Payload     string
	Attempts    int
	Status      MessageStatus
	CreatedAt   time.Time
	LastAttempt time.Time
	Error       string
	ManualLog   string
}

// Transport is the interface for actually delivering a message.
// Implementations may fail to simulate network problems.
type Transport interface {
	Send(ctx context.Context, msg Message) error
}

// FuncTransport adapts a function into a Transport.
type FuncTransport struct {
	SendFn func(ctx context.Context, msg Message) error
}

func (f *FuncTransport) Send(ctx context.Context, msg Message) error {
	return f.SendFn(ctx, msg)
}

// Notifier manages message delivery with retry, degradation, and recovery.
// When delivery fails after maxRetries attempts the message is marked
// StatusDegraded (manual phone notification) and a local record is kept.
// A background recovery loop re-attempts degraded messages once the
// transport becomes available again.
type Notifier struct {
	mu         sync.Mutex
	transport  Transport
	outbox     map[string]*Message
	maxRetries int
	retryDelay time.Duration
	idGen      func() string

	// onDegraded is called (if set) when a message falls back to manual
	// phone notification. In production this would place a phone call.
	onDegraded func(msg Message)
}

// Option configures a Notifier.
type Option func(*Notifier)

// WithMaxRetries sets the number of delivery attempts before degradation.
func WithMaxRetries(n int) Option {
	return func(nf *Notifier) { nf.maxRetries = n }
}

// WithRetryDelay sets the delay between retry attempts.
func WithRetryDelay(d time.Duration) Option {
	return func(nf *Notifier) { nf.retryDelay = d }
}

// WithOnDegraded sets a callback invoked when a message degrades to manual.
func WithOnDegraded(fn func(Message)) Option {
	return func(nf *Notifier) { nf.onDegraded = fn }
}

// WithIDGen overrides the default ID generator (useful in tests).
func WithIDGen(fn func() string) Option {
	return func(nf *Notifier) { nf.idGen = fn }
}

// New creates a Notifier backed by the given transport.
func New(transport Transport, opts ...Option) *Notifier {
	n := &Notifier{
		transport:  transport,
		outbox:     make(map[string]*Message),
		maxRetries: 3,
		retryDelay: 100 * time.Millisecond,
		idGen:      defaultIDGen,
	}
	for _, o := range opts {
		o(n)
	}
	return n
}

var idCounter uint64

func defaultIDGen() string {
	idCounter++
	return fmt.Sprintf("msg_%d_%d", idCounter, time.Now().UnixNano())
}

// Notify attempts to deliver a message of the given type and payload.
// It performs up to maxRetries attempts. If all fail the message is marked
// StatusDegraded, the onDegraded callback is invoked, and the message is
// retained in the outbox for later recovery.
func (n *Notifier) Notify(ctx context.Context, msgType, payload string) (*Message, error) {
	msg := &Message{
		ID:        n.idGen(),
		Type:      msgType,
		Payload:   payload,
		Status:    StatusPending,
		CreatedAt: time.Now(),
	}

	var lastErr error
	for attempt := 1; attempt <= n.maxRetries; attempt++ {
		msg.Attempts = attempt
		msg.LastAttempt = time.Now()
		err := n.transport.Send(ctx, *msg)
		if err == nil {
			msg.Status = StatusSent
			n.store(msg)
			return msg, nil
		}
		lastErr = err
		msg.Error = err.Error()
		// Brief backoff between retries unless the context is already done.
		if attempt < n.maxRetries {
			select {
			case <-ctx.Done():
				lastErr = ctx.Err()
				goto degraded
			case <-time.After(n.retryDelay):
			}
		}
	}

degraded:
	msg.Status = StatusDegraded
	msg.ManualLog = fmt.Sprintf("manual phone notification placed at %s for %s: %s",
		time.Now().Format(time.RFC3339), msgType, payload)
	n.store(msg)
	if n.onDegraded != nil {
		n.onDegraded(*msg)
	}
	return msg, fmt.Errorf("%w: %v", ErrMaxRetriesExceeded, lastErr)
}

// store saves a message into the outbox.
func (n *Notifier) store(msg *Message) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.outbox[msg.ID] = msg
}

// GetMessage returns a copy of a message by id.
func (n *Notifier) GetMessage(id string) (Message, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m, ok := n.outbox[id]
	if !ok {
		return Message{}, false
	}
	return *m, true
}

// PendingMessages returns copies of all messages that have not been
// successfully sent (pending or degraded).
func (n *Notifier) PendingMessages() []Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]Message, 0)
	for _, m := range n.outbox {
		if m.Status != StatusSent {
			out = append(out, *m)
		}
	}
	return out
}

// AllMessages returns copies of all outbox messages.
func (n *Notifier) AllMessages() []Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]Message, 0, len(n.outbox))
	for _, m := range n.outbox {
		out = append(out, *m)
	}
	return out
}

// RecoverPending re-attempts delivery of all pending and degraded messages.
// It is called by the background recovery loop after the transport is
// believed to be healthy again. Returns the number of messages successfully
// delivered during this pass.
func (n *Notifier) RecoverPending(ctx context.Context) int {
	n.mu.Lock()
	pending := make([]*Message, 0)
	for _, m := range n.outbox {
		if m.Status != StatusSent {
			pending = append(pending, m)
		}
	}
	n.mu.Unlock()

	delivered := 0
	for _, m := range pending {
		m.Attempts++
		m.LastAttempt = time.Now()
		err := n.transport.Send(ctx, *m)
		if err == nil {
			m.Status = StatusSent
			m.Error = ""
			delivered++
		} else {
			m.Error = err.Error()
		}
	}
	return delivered
}
