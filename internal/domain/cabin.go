package domain

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// FreezeKind describes why a cabin's operations are frozen.
type FreezeKind int

const (
	FreezeNone FreezeKind = iota
	FreezeBlackStart
	FreezeGridParallel
)

func (f FreezeKind) String() string {
	switch f {
	case FreezeBlackStart:
		return "black_start"
	case FreezeGridParallel:
		return "grid_parallel"
	default:
		return "none"
	}
}

// Cabin-level errors.
var (
	ErrCabinFrozen         = errors.New("cabin operations are frozen")
	ErrPermissionHeld      = errors.New("cabin permission held by another operator")
	ErrNotPermissionHolder = errors.New("operator does not hold cabin permission")
	ErrEmptyOperatorID     = errors.New("operator id is required")
	ErrAlreadyWaiting      = errors.New("operator already waiting in queue")
	ErrInvalidFreezeKind   = errors.New("invalid freeze kind")
	ErrCabinNotFrozen      = errors.New("cabin is not frozen")
)

// waiter represents an operator blocked waiting for cabin permission.
type waiter struct {
	id    string
	ready chan struct{}
}

// Cabin represents a battery energy-storage cabin with single-operator
// operation permission. Only one operator may hold the permission at a time;
// latecomers queue in FIFO order. When the cabin is frozen (black-start or
// grid-parallel switching) no new permission can be acquired and queued
// waiters are released with ErrCabinFrozen.
type Cabin struct {
	mu     sync.Mutex
	id     string
	zone   string
	holder string
	queue  []waiter
	freeze FreezeKind
}

// NewCabin creates a cabin with the given id and zone.
func NewCabin(id, zone string) *Cabin {
	return &Cabin{id: id, zone: zone}
}

// ID returns the cabin identifier.
func (c *Cabin) ID() string { return c.id }

// Zone returns the zone the cabin belongs to.
func (c *Cabin) Zone() string { return c.zone }

// Holder returns the id of the operator currently holding the permission,
// or an empty string if the permission is free.
func (c *Cabin) Holder() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.holder
}

// FreezeState returns the current freeze kind.
func (c *Cabin) FreezeState() FreezeKind {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.freeze
}

// QueueLen returns the number of operators waiting for the permission.
func (c *Cabin) QueueLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queue)
}

// IsFrozen reports whether the cabin is currently frozen.
func (c *Cabin) IsFrozen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.freeze != FreezeNone
}

// AcquirePermission blocks until operatorID holds the cabin's operation
// permission. If the cabin is frozen it returns ErrCabinFrozen immediately.
// If the same operator already holds the permission the call is idempotent.
// If another operator holds it the caller queues and waits until promoted,
// the context is cancelled, or the cabin is frozen.
func (c *Cabin) AcquirePermission(ctx context.Context, operatorID string) error {
	if operatorID == "" {
		return ErrEmptyOperatorID
	}

	c.mu.Lock()
	// Frozen: refuse immediately.
	if c.freeze != FreezeNone {
		c.mu.Unlock()
		return ErrCabinFrozen
	}
	// Idempotent: same operator already holds it.
	if c.holder == operatorID {
		c.mu.Unlock()
		return nil
	}
	// Free: acquire immediately.
	if c.holder == "" {
		c.holder = operatorID
		c.mu.Unlock()
		return nil
	}
	// Already queued?
	for _, w := range c.queue {
		if w.id == operatorID {
			c.mu.Unlock()
			return fmt.Errorf("%w: %s", ErrAlreadyWaiting, operatorID)
		}
	}

	// Slow path: enqueue and wait.
	w := waiter{id: operatorID, ready: make(chan struct{})}
	c.queue = append(c.queue, w)
	c.mu.Unlock()

	select {
	case <-w.ready:
		// Promoted or woken by a freeze. Re-check state under lock.
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.freeze != FreezeNone {
			return ErrCabinFrozen
		}
		if c.holder == operatorID {
			return nil
		}
		return ErrPermissionHeld
	case <-ctx.Done():
		c.removeWaiter(operatorID)
		return ctx.Err()
	}
}

// ReleasePermission relinquishes the permission held by operatorID and
// promotes the next queued waiter. It is a no-op (success) if the cabin is
// frozen — the freeze already invalidated all queued waiters.
func (c *Cabin) ReleasePermission(operatorID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.holder != operatorID {
		return fmt.Errorf("%w: expected %q, holder is %q", ErrNotPermissionHolder, operatorID, c.holder)
	}
	c.holder = ""

	// Promote the next waiter if the cabin is not frozen.
	if c.freeze == FreezeNone && len(c.queue) > 0 {
		next := c.queue[0]
		c.queue = c.queue[1:]
		c.holder = next.id
		close(next.ready)
	}
	return nil
}

// Freeze sets the cabin into a frozen state and wakes all queued waiters so
// they receive ErrCabinFrozen. The current holder is not evicted but no new
// permission can be acquired until Unfreeze is called.
func (c *Cabin) Freeze(kind FreezeKind) error {
	if kind == FreezeNone {
		return ErrInvalidFreezeKind
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.freeze = kind
	// Wake every queued waiter; they will observe the freeze and return
	// ErrCabinFrozen.
	for _, w := range c.queue {
		close(w.ready)
	}
	c.queue = nil
	return nil
}

// Unfreeze clears the freeze state so normal permission acquisition resumes.
func (c *Cabin) Unfreeze() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.freeze == FreezeNone {
		return ErrCabinNotFrozen
	}
	c.freeze = FreezeNone
	return nil
}

// removeWaiter deletes operatorID from the wait queue (if present).
// Caller must not hold c.mu.
func (c *Cabin) removeWaiter(operatorID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeWaiterLocked(operatorID)
}

func (c *Cabin) removeWaiterLocked(operatorID string) {
	for i, w := range c.queue {
		if w.id == operatorID {
			c.queue = append(c.queue[:i], c.queue[i+1:]...)
			return
		}
	}
}
