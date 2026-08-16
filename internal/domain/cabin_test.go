package domain

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestAcquireReleasePermission(t *testing.T) {
	c := NewCabin("cabin-1", "zone-A")
	ctx := context.Background()

	if err := c.AcquirePermission(ctx, "op-1"); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if c.Holder() != "op-1" {
		t.Fatalf("expected holder op-1, got %q", c.Holder())
	}
	// Idempotent re-acquire by the same operator.
	if err := c.AcquirePermission(ctx, "op-1"); err != nil {
		t.Fatalf("idempotent acquire: %v", err)
	}
	if err := c.ReleasePermission("op-1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if c.Holder() != "" {
		t.Fatalf("expected empty holder after release, got %q", c.Holder())
	}
}

func TestPermissionMutexSecondOperatorQueues(t *testing.T) {
	c := NewCabin("cabin-2", "zone-B")
	ctx := context.Background()

	if err := c.AcquirePermission(ctx, "op-A"); err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	var wg sync.WaitGroup
	acquired := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		err := c.AcquirePermission(ctx, "op-B")
		acquired <- err
	}()

	// op-B should be waiting, not yet acquired.
	select {
	case err := <-acquired:
		t.Fatalf("second operator acquired before release: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	if c.QueueLen() != 1 {
		t.Fatalf("expected queue len 1, got %d", c.QueueLen())
	}

	// Release op-A; op-B should be promoted.
	if err := c.ReleasePermission("op-A"); err != nil {
		t.Fatalf("release op-A: %v", err)
	}

	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("second operator acquire failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("second operator not promoted after release")
	}
	if c.Holder() != "op-B" {
		t.Fatalf("expected holder op-B, got %q", c.Holder())
	}
	wg.Wait()
}

func TestFreezeBlocksAcquire(t *testing.T) {
	c := NewCabin("cabin-3", "zone-C")
	ctx := context.Background()

	if err := c.Freeze(FreezeBlackStart); err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if !c.IsFrozen() {
		t.Fatal("expected cabin to be frozen")
	}

	err := c.AcquirePermission(ctx, "op-1")
	if !errors.Is(err, ErrCabinFrozen) {
		t.Fatalf("expected ErrCabinFrozen, got %v", err)
	}

	// Unfreeze and acquire should succeed.
	if err := c.Unfreeze(); err != nil {
		t.Fatalf("unfreeze: %v", err)
	}
	if err := c.AcquirePermission(ctx, "op-1"); err != nil {
		t.Fatalf("acquire after unfreeze: %v", err)
	}
}

func TestFreezeWakesQueuedWaiter(t *testing.T) {
	c := NewCabin("cabin-4", "zone-D")
	ctx := context.Background()

	if err := c.AcquirePermission(ctx, "op-holder"); err != nil {
		t.Fatalf("holder acquire: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.AcquirePermission(ctx, "op-waiter")
	}()

	// Wait for op-waiter to queue.
	deadline := time.After(time.Second)
	for c.QueueLen() == 0 {
		select {
		case <-deadline:
			t.Fatal("waiter never queued")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}

	// Freeze should wake the waiter with ErrCabinFrozen.
	if err := c.Freeze(FreezeGridParallel); err != nil {
		t.Fatalf("freeze: %v", err)
	}

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrCabinFrozen) {
			t.Fatalf("expected ErrCabinFrozen for woken waiter, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued waiter not woken by freeze")
	}

	if c.QueueLen() != 0 {
		t.Fatalf("expected queue cleared after freeze, got %d", c.QueueLen())
	}
}

func TestAcquirePermissionCancelledByContext(t *testing.T) {
	c := NewCabin("cabin-5", "zone-E")
	ctx := context.Background()

	if err := c.AcquirePermission(ctx, "op-1"); err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	cctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- c.AcquirePermission(cctx, "op-2")
	}()

	// Wait for op-2 to queue.
	for c.QueueLen() == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued waiter not woken by context cancel")
	}

	if c.QueueLen() != 0 {
		t.Fatalf("expected queue empty after cancel, got %d", c.QueueLen())
	}
}

func TestReleaseWrongOperator(t *testing.T) {
	c := NewCabin("cabin-6", "zone-F")
	ctx := context.Background()

	if err := c.AcquirePermission(ctx, "op-1"); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	err := c.ReleasePermission("op-wrong")
	if !errors.Is(err, ErrNotPermissionHolder) {
		t.Fatalf("expected ErrNotPermissionHolder, got %v", err)
	}
	if c.Holder() != "op-1" {
		t.Fatalf("holder should still be op-1, got %q", c.Holder())
	}
}
