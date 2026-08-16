package domain

import (
	"errors"
	"testing"
	"time"
)

func TestAnomalyConfirmAndDispatch(t *testing.T) {
	now := time.Date(2026, 8, 16, 10, 0, 0, 0, time.UTC)
	a, err := NewAnomaly("anom-1", "cabin-1", "insp-1", "reporter-1",
		AnomalyTypeTemperature, "temp above threshold", now, 15*time.Minute)
	if err != nil {
		t.Fatalf("new anomaly: %v", err)
	}
	if a.Status != AnomalyReported {
		t.Fatalf("expected reported, got %s", a.Status)
	}
	if !a.HasConfirmDeadline() {
		t.Fatal("high-risk anomaly should have a confirm deadline")
	}

	// Confirm with high level.
	if err := a.Confirm("duty_chief", AnomalyLevelHigh, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if a.Status != AnomalyConfirmed {
		t.Fatalf("expected confirmed, got %s", a.Status)
	}
	if a.Level != AnomalyLevelHigh {
		t.Fatalf("expected high level, got %s", a.Level)
	}

	// Dispatch repair.
	if err := a.Dispatch("repair-1", now.Add(6*time.Minute)); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if a.Status != AnomalyDispatched {
		t.Fatalf("expected dispatched, got %s", a.Status)
	}
	if a.RepairID != "repair-1" {
		t.Fatalf("expected repair_id repair-1, got %q", a.RepairID)
	}
}

func TestAnomalyDispatchRejectsNonHighRisk(t *testing.T) {
	now := time.Date(2026, 8, 16, 10, 0, 0, 0, time.UTC)
	a, _ := NewAnomaly("anom-2", "cabin-1", "insp-1", "reporter-1",
		AnomalyTypeVoltage, "voltage drift", now, 0)

	// No deadline => not high risk.
	if a.HasConfirmDeadline() {
		t.Fatal("non-high-risk anomaly should not have a confirm deadline")
	}
	if a.IsConfirmOverdue(now.Add(time.Hour)) {
		t.Fatal("non-high-risk anomaly should never be overdue")
	}

	// Confirm with medium level.
	_ = a.Confirm("duty_chief", AnomalyLevelMedium, now.Add(1*time.Minute))

	// Dispatch should fail because level is medium, not high.
	err := a.Dispatch("repair-2", now.Add(2*time.Minute))
	if !errors.Is(err, ErrAnomalyNotHighRisk) {
		t.Fatalf("expected ErrAnomalyNotHighRisk, got %v", err)
	}
}

func TestAnomalyConfirmOverdueEscalation(t *testing.T) {
	now := time.Date(2026, 8, 16, 10, 0, 0, 0, time.UTC)
	a, _ := NewAnomaly("anom-3", "cabin-1", "insp-1", "reporter-1",
		AnomalyTypeInsulation, "insulation degraded", now, 15*time.Minute)

	// Before deadline: not overdue.
	if a.IsConfirmOverdue(now.Add(10 * time.Minute)) {
		t.Fatal("should not be overdue before deadline")
	}
	// After deadline: overdue.
	if !a.IsConfirmOverdue(now.Add(15*time.Minute + 1*time.Second)) {
		t.Fatal("should be overdue after deadline")
	}

	// Mark overdue with 2 levels up.
	if err := a.MarkOverdue(2); err != nil {
		t.Fatalf("mark overdue: %v", err)
	}
	if a.Status != AnomalyOverdue {
		t.Fatalf("expected overdue, got %s", a.Status)
	}
	if a.EscalatedLevels != 2 {
		t.Fatalf("expected 2 escalated levels, got %d", a.EscalatedLevels)
	}

	// Still confirmable after overdue.
	if err := a.Confirm("shift_supervisor", AnomalyLevelHigh, now.Add(20*time.Minute)); err != nil {
		t.Fatalf("confirm after overdue: %v", err)
	}
	if a.Status != AnomalyConfirmed {
		t.Fatalf("expected confirmed after late confirm, got %s", a.Status)
	}
}

func TestAnomalyInvalidType(t *testing.T) {
	now := time.Date(2026, 8, 16, 10, 0, 0, 0, time.UTC)
	_, err := NewAnomaly("anom-4", "cabin-1", "insp-1", "reporter-1",
		"unknown_type", "desc", now, 15*time.Minute)
	if !errors.Is(err, ErrInvalidAnomalyType) {
		t.Fatalf("expected ErrInvalidAnomalyType, got %v", err)
	}
}
