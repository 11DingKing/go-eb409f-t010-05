package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ejina/esd/internal/domain"
	"github.com/ejina/esd/internal/notify"
	"github.com/ejina/esd/internal/store"
)

func newTestService(t *testing.T) (*Service, *store.Store, *notify.Notifier, *atomic.Int32) {
	t.Helper()
	st := store.New()
	var sendCalls atomic.Int32
	transport := &notify.FuncTransport{
		SendFn: func(ctx context.Context, msg notify.Message) error {
			sendCalls.Add(1)
			return nil
		},
	}
	n := notify.New(transport,
		notify.WithMaxRetries(3),
		notify.WithRetryDelay(time.Millisecond),
	)
	now := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	svc := NewService(st, n, Config{
		AnomalyConfirmTimeout: 15 * time.Minute,
		ShiftDuration:         8 * time.Hour,
		EscalationTarget:      "duty_chief",
	})
	svc.SetClock(func() time.Time { return now })
	return svc, st, n, &sendCalls
}

func advanceClock(svc *Service, d time.Duration) time.Time {
	base := svc.now()
	newT := base.Add(d)
	svc.SetClock(func() time.Time { return newT })
	return newT
}

func TestFullWorkflowHappyPath(t *testing.T) {
	svc, st, _, _ := newTestService(t)

	// Register cabin.
	if _, err := svc.RegisterCabin("cabin-1", "zone-A"); err != nil {
		t.Fatalf("register cabin: %v", err)
	}

	// Acquire permission.
	ctx := context.Background()
	if err := svc.AcquirePermission(ctx, "cabin-1", "inspector-1"); err != nil {
		t.Fatalf("acquire: %v", err)
	}

	// Assign inspection.
	task, err := svc.AssignInspection("cabin-1", "zone-A", "inspector-1")
	if err != nil {
		t.Fatalf("assign: %v", err)
	}

	// Start inspection.
	if err := svc.StartInspection(task.ID, "inspector-1"); err != nil {
		t.Fatalf("start: %v", err)
	}

	// Fill inspection with normal results.
	results := domain.InspectionResults{Temperature: 35, Voltage: 52, Insulation: 100}
	if err := svc.FillInspection(task.ID, results); err != nil {
		t.Fatalf("fill: %v", err)
	}
	t2, _ := st.GetInspection(task.ID)
	if t2.Status != domain.InspectionCompleted {
		t.Fatalf("expected completed, got %s", t2.Status)
	}

	// Release permission.
	if err := svc.ReleasePermission("cabin-1", "inspector-1"); err != nil {
		t.Fatalf("release: %v", err)
	}

	// Report high-risk anomaly.
	advanceClock(svc, 10*time.Minute)
	a, err := svc.ReportAnomaly("cabin-1", task.ID, "inspector-1", "temperature", "overheating", true)
	if err != nil {
		t.Fatalf("report anomaly: %v", err)
	}
	if !a.HasConfirmDeadline() {
		t.Fatal("high-risk anomaly should have deadline")
	}

	// Confirm as high risk.
	advanceClock(svc, 3*time.Minute)
	if err := svc.ConfirmAnomaly(a.ID, "duty_chief", domain.AnomalyLevelHigh); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	// Dispatch repair.
	r, err := svc.DispatchRepair(a.ID)
	if err != nil {
		t.Fatalf("dispatch repair: %v", err)
	}

	// Engineer accepts.
	advanceClock(svc, 5*time.Minute)
	if err := svc.AcceptRepair(r.ID, "engineer-1"); err != nil {
		t.Fatalf("accept: %v", err)
	}

	// Complete with photos.
	advanceClock(svc, 30*time.Minute)
	if err := svc.CompleteRepair(r.ID, []string{"photo1.jpg", "photo2.jpg"}, "replaced cell"); err != nil {
		t.Fatalf("complete: %v", err)
	}

	// Review passes.
	advanceClock(svc, 10*time.Minute)
	if err := svc.ReviewRepair(r.ID, "inspector-1", true); err != nil {
		t.Fatalf("review: %v", err)
	}

	// Repair should be closed.
	rp, _ := st.GetRepair(r.ID)
	if rp.Status != domain.RepairClosed {
		t.Fatalf("expected repair closed, got %s", rp.Status)
	}
	// Anomaly should also be closed.
	ap, _ := st.GetAnomaly(a.ID)
	if ap.Status != domain.AnomalyClosed {
		t.Fatalf("expected anomaly closed, got %s", ap.Status)
	}
}

func TestFreezeBlocksInspectionStart(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	svc.RegisterCabin("cabin-2", "zone-B")

	// Acquire permission before freeze.
	if err := svc.AcquirePermission(context.Background(), "cabin-2", "inspector-1"); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	task, _ := svc.AssignInspection("cabin-2", "zone-B", "inspector-1")
	if err := svc.StartInspection(task.ID, "inspector-1"); err != nil {
		t.Fatalf("start before freeze: %v", err)
	}

	// Freeze for black start.
	if err := svc.FreezeCabin("cabin-2", domain.FreezeBlackStart); err != nil {
		t.Fatalf("freeze: %v", err)
	}

	// Fill should be blocked.
	err := svc.FillInspection(task.ID, domain.InspectionResults{
		Temperature: 35, Voltage: 52, Insulation: 100,
	})
	if !errors.Is(err, domain.ErrCabinFrozen) {
		t.Fatalf("expected ErrCabinFrozen, got %v", err)
	}

	// New permission acquisition blocked.
	err = svc.AcquirePermission(context.Background(), "cabin-2", "inspector-2")
	if !errors.Is(err, domain.ErrCabinFrozen) {
		t.Fatalf("expected ErrCabinFrozen for new acquire, got %v", err)
	}

	// Unfreeze and fill should succeed.
	if err := svc.UnfreezeCabin("cabin-2"); err != nil {
		t.Fatalf("unfreeze: %v", err)
	}
	if err := svc.FillInspection(task.ID, domain.InspectionResults{
		Temperature: 35, Voltage: 52, Insulation: 100,
	}); err != nil {
		t.Fatalf("fill after unfreeze: %v", err)
	}
	t2, _ := st.GetInspection(task.ID)
	if t2.Status != domain.InspectionCompleted {
		t.Fatalf("expected completed, got %s", t2.Status)
	}
}

func TestRepairReviewRejectAndReopen(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	svc.RegisterCabin("cabin-3", "zone-C")
	svc.AcquirePermission(context.Background(), "cabin-3", "inspector-1")
	task, _ := svc.AssignInspection("cabin-3", "zone-C", "inspector-1")
	_ = svc.StartInspection(task.ID, "inspector-1")
	_ = svc.FillInspection(task.ID, domain.InspectionResults{Temperature: 80, Voltage: 52, Insulation: 5})
	_ = svc.ReleasePermission("cabin-3", "inspector-1")

	advanceClock(svc, 5*time.Minute)
	a, _ := svc.ReportAnomaly("cabin-3", task.ID, "inspector-1", "temperature", "severe overheating", true)
	advanceClock(svc, 2*time.Minute)
	_ = svc.ConfirmAnomaly(a.ID, "duty_chief", domain.AnomalyLevelHigh)
	r, _ := svc.DispatchRepair(a.ID)

	advanceClock(svc, 5*time.Minute)
	_ = svc.AcceptRepair(r.ID, "engineer-1")

	// Complete without photos → error.
	advanceClock(svc, 30*time.Minute)
	err := svc.CompleteRepair(r.ID, nil, "attempted fix")
	if !errors.Is(err, domain.ErrRepairPhotosRequired) {
		t.Fatalf("expected ErrRepairPhotosRequired, got %v", err)
	}

	// Complete with photos.
	if err := svc.CompleteRepair(r.ID, []string{"photo.jpg"}, "replaced sensor"); err != nil {
		t.Fatalf("complete: %v", err)
	}

	// Review fails → reopen.
	advanceClock(svc, 10*time.Minute)
	if err := svc.ReviewRepair(r.ID, "inspector-1", false); err != nil {
		t.Fatalf("review reject: %v", err)
	}
	rp, _ := st.GetRepair(r.ID)
	if rp.Status != domain.RepairReopened {
		t.Fatalf("expected reopened, got %s", rp.Status)
	}
	if rp.ReopenCount != 1 {
		t.Fatalf("expected reopen count 1, got %d", rp.ReopenCount)
	}

	// Redo: accept, complete, review pass.
	advanceClock(svc, 5*time.Minute)
	_ = svc.AcceptRepair(r.ID, "engineer-1")
	advanceClock(svc, 30*time.Minute)
	_ = svc.CompleteRepair(r.ID, []string{"photo2.jpg"}, "replaced cell and sensor")
	advanceClock(svc, 10*time.Minute)
	if err := svc.ReviewRepair(r.ID, "inspector-1", true); err != nil {
		t.Fatalf("review pass: %v", err)
	}
	rp, _ = st.GetRepair(r.ID)
	if rp.Status != domain.RepairClosed {
		t.Fatalf("expected closed after redo, got %s", rp.Status)
	}
}

func TestInspectionTimeoutEscalation(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	svc.RegisterCabin("cabin-4", "zone-D")

	task, _ := svc.AssignInspection("cabin-4", "zone-D", "inspector-1")

	// Clock starts at 08:00, shift ends at 16:00.
	// Advance past shift end.
	advanceClock(svc, 8*time.Hour+5*time.Minute)

	worker := NewEscalationWorker(svc, time.Millisecond)
	worker.SetClock(svc.now)
	worker.CheckOnce(context.Background())

	t2, _ := st.GetInspection(task.ID)
	if t2.Status != domain.InspectionEscalated {
		t.Fatalf("expected escalated, got %s", t2.Status)
	}
	if t2.EscalatedTo != "duty_chief" {
		t.Fatalf("expected escalated_to duty_chief, got %q", t2.EscalatedTo)
	}
}

func TestAnomalyOverdueEscalation(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	svc.RegisterCabin("cabin-5", "zone-E")
	svc.AcquirePermission(context.Background(), "cabin-5", "inspector-1")
	task, _ := svc.AssignInspection("cabin-5", "zone-E", "inspector-1")
	_ = svc.StartInspection(task.ID, "inspector-1")
	_ = svc.ReleasePermission("cabin-5", "inspector-1")

	advanceClock(svc, 5*time.Minute)
	a, _ := svc.ReportAnomaly("cabin-5", task.ID, "inspector-1", "insulation", "low insulation", true)

	// Advance past 15-minute confirm deadline.
	advanceClock(svc, 16*time.Minute)

	worker := NewEscalationWorker(svc, time.Millisecond)
	worker.SetClock(svc.now)
	worker.CheckOnce(context.Background())

	ap, _ := st.GetAnomaly(a.ID)
	if ap.Status != domain.AnomalyOverdue {
		t.Fatalf("expected overdue, got %s", ap.Status)
	}
	if ap.EscalatedLevels != 2 {
		t.Fatalf("expected 2 levels up, got %d", ap.EscalatedLevels)
	}

	// Still confirmable after overdue.
	advanceClock(svc, 5*time.Minute)
	if err := svc.ConfirmAnomaly(a.ID, "shift_supervisor", domain.AnomalyLevelHigh); err != nil {
		t.Fatalf("confirm after overdue: %v", err)
	}
	ap, _ = st.GetAnomaly(a.ID)
	if ap.Status != domain.AnomalyConfirmed {
		t.Fatalf("expected confirmed, got %s", ap.Status)
	}
}

func TestPermissionMutexAcrossOperations(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	svc.RegisterCabin("cabin-6", "zone-F")

	ctx := context.Background()
	// op-1 holds permission.
	if err := svc.AcquirePermission(ctx, "cabin-6", "op-1"); err != nil {
		t.Fatalf("op-1 acquire: %v", err)
	}

	// op-2 should queue.
	done := make(chan error, 1)
	go func() {
		done <- svc.AcquirePermission(ctx, "cabin-6", "op-2")
	}()

	// op-2 should not acquire immediately.
	select {
	case err := <-done:
		t.Fatalf("op-2 acquired while op-1 holds: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	// op-1 releases, op-2 acquires.
	_ = svc.ReleasePermission("cabin-6", "op-1")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("op-2 acquire after release: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("op-2 not promoted after release")
	}

	// op-2 releases, cabin is free again.
	_ = svc.ReleasePermission("cabin-6", "op-2")
	info, _ := svc.GetCabinInfo("cabin-6")
	if info.Holder != "" {
		t.Fatalf("expected empty holder, got %q", info.Holder)
	}
}
