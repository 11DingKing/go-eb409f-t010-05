package app

import (
	"context"
	"testing"
	"time"

	"github.com/ejina/esd/internal/domain"
)

// TestRepairPhotosReflectOnlyTheAcceptedDisposal checks the disposal evidence
// kept on a repair order that failed re-inspection once: after the engineer
// redoes the work and submits fresh photos, the closed order must carry only
// the photos of the disposal that actually passed review.
func TestRepairPhotosReflectOnlyTheAcceptedDisposal(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	if _, err := svc.RegisterCabin("cabin-repair", "zone-RP"); err != nil {
		t.Fatalf("register cabin: %v", err)
	}
	if err := svc.AcquirePermission(context.Background(), "cabin-repair", "inspector-1"); err != nil {
		t.Fatalf("acquire permission: %v", err)
	}
	task, err := svc.AssignInspection("cabin-repair", "zone-RP", "inspector-1")
	if err != nil {
		t.Fatalf("assign inspection: %v", err)
	}
	if err := svc.StartInspection(task.ID, "inspector-1"); err != nil {
		t.Fatalf("start inspection: %v", err)
	}
	if err := svc.FillInspection(task.ID, domain.InspectionResults{
		Temperature: 82, Voltage: 52, Insulation: 4,
	}); err != nil {
		t.Fatalf("fill inspection: %v", err)
	}
	if err := svc.ReleasePermission("cabin-repair", "inspector-1"); err != nil {
		t.Fatalf("release permission: %v", err)
	}

	advanceClock(svc, 5*time.Minute)
	a, err := svc.ReportAnomaly("cabin-repair", task.ID, "inspector-1", "temperature", "cell overheating", true)
	if err != nil {
		t.Fatalf("report anomaly: %v", err)
	}
	advanceClock(svc, 2*time.Minute)
	if err := svc.ConfirmAnomaly(a.ID, "duty_chief", domain.AnomalyLevelHigh); err != nil {
		t.Fatalf("confirm anomaly: %v", err)
	}
	r, err := svc.DispatchRepair(a.ID)
	if err != nil {
		t.Fatalf("dispatch repair: %v", err)
	}

	// First disposal attempt fails re-inspection.
	if err := svc.AcceptRepair(r.ID, "engineer-1"); err != nil {
		t.Fatalf("accept: %v", err)
	}
	advanceClock(svc, 30*time.Minute)
	if err := svc.CompleteRepair(r.ID, []string{"first-attempt.jpg"}, "tightened terminal"); err != nil {
		t.Fatalf("complete first attempt: %v", err)
	}
	advanceClock(svc, 10*time.Minute)
	if err := svc.ReviewRepair(r.ID, "inspector-1", false); err != nil {
		t.Fatalf("reject review: %v", err)
	}

	// Redo the work and submit the disposal evidence that passes.
	advanceClock(svc, 5*time.Minute)
	if err := svc.AcceptRepair(r.ID, "engineer-1"); err != nil {
		t.Fatalf("accept after reopen: %v", err)
	}
	advanceClock(svc, 30*time.Minute)
	if err := svc.CompleteRepair(r.ID, []string{"final-attempt.jpg"}, "replaced cell module"); err != nil {
		t.Fatalf("complete second attempt: %v", err)
	}
	advanceClock(svc, 10*time.Minute)
	if err := svc.ReviewRepair(r.ID, "inspector-1", true); err != nil {
		t.Fatalf("pass review: %v", err)
	}

	rp, err := st.GetRepair(r.ID)
	if err != nil {
		t.Fatalf("read repair: %v", err)
	}
	if rp.Status != domain.RepairClosed {
		t.Fatalf("repair status = %s, want closed", rp.Status)
	}
	if len(rp.Photos) != 1 || rp.Photos[0] != "final-attempt.jpg" {
		t.Fatalf("disposal photos = %v, want exactly [final-attempt.jpg]", rp.Photos)
	}
	if rp.DisposalNote != "replaced cell module" {
		t.Fatalf("disposal note = %q, want the note of the accepted disposal", rp.DisposalNote)
	}
}
