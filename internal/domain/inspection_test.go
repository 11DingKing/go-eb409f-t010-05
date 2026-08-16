package domain

import (
	"errors"
	"testing"
	"time"
)

func TestInspectionNormalFlow(t *testing.T) {
	now := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	task, err := NewInspectionTask("insp-1", "cabin-1", "zone-A", "inspector-1", now, now.Add(8*time.Hour))
	if err != nil {
		t.Fatalf("new task: %v", err)
	}
	if task.Status != InspectionAssigned {
		t.Fatalf("expected assigned, got %s", task.Status)
	}

	if err := task.Start("inspector-1", now.Add(1*time.Minute)); err != nil {
		t.Fatalf("start: %v", err)
	}
	if task.Status != InspectionInProgress {
		t.Fatalf("expected in_progress, got %s", task.Status)
	}

	results := InspectionResults{Temperature: 35.5, Voltage: 52.4, Insulation: 100}
	if err := task.Fill(results, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if task.Status != InspectionCompleted {
		t.Fatalf("expected completed, got %s", task.Status)
	}
	if task.Results == nil || task.Results.Temperature != 35.5 {
		t.Fatalf("results not stored: %+v", task.Results)
	}
}

func TestInspectionFillRejectsInvalidResults(t *testing.T) {
	now := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	task, _ := NewInspectionTask("insp-2", "cabin-1", "zone-A", "inspector-1", now, now.Add(8*time.Hour))
	_ = task.Start("inspector-1", now)

	// Invalid temperature.
	err := task.Fill(InspectionResults{Temperature: 300}, now.Add(1*time.Minute))
	if !errors.Is(err, ErrInvalidResults) {
		t.Fatalf("expected ErrInvalidResults, got %v", err)
	}
	if task.Status != InspectionInProgress {
		t.Fatalf("task should still be in_progress after invalid fill, got %s", task.Status)
	}

	// Negative voltage.
	err = task.Fill(InspectionResults{Voltage: -1}, now.Add(1*time.Minute))
	if !errors.Is(err, ErrInvalidResults) {
		t.Fatalf("expected ErrInvalidResults for negative voltage, got %v", err)
	}
}

func TestInspectionEscalationAndOverdue(t *testing.T) {
	now := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	shiftEnd := now.Add(2 * time.Hour)
	task, _ := NewInspectionTask("insp-3", "cabin-1", "zone-A", "inspector-1", now, shiftEnd)

	// Not overdue before shift end.
	if task.IsOverdue(now.Add(1 * time.Hour)) {
		t.Fatal("should not be overdue before shift end")
	}
	// Overdue after shift end.
	if !task.IsOverdue(now.Add(2*time.Hour + 1*time.Minute)) {
		t.Fatal("should be overdue after shift end")
	}

	// Escalate.
	if err := task.Escalate(now.Add(2*time.Hour+5*time.Minute), "duty_chief"); err != nil {
		t.Fatalf("escalate: %v", err)
	}
	if task.Status != InspectionEscalated {
		t.Fatalf("expected escalated, got %s", task.Status)
	}
	if task.EscalatedTo != "duty_chief" {
		t.Fatalf("expected escalated_to duty_chief, got %q", task.EscalatedTo)
	}

	// Cannot fill after escalation.
	err := task.Fill(InspectionResults{Temperature: 35, Voltage: 52, Insulation: 100}, now.Add(3*time.Hour))
	if !errors.Is(err, ErrInspectionNotOngoing) {
		t.Fatalf("expected ErrInspectionNotOngoing, got %v", err)
	}

	// Cannot escalate a completed task.
	task2, _ := NewInspectionTask("insp-4", "cabin-1", "zone-A", "inspector-1", now, shiftEnd)
	_ = task2.Start("inspector-1", now)
	_ = task2.Fill(InspectionResults{Temperature: 35, Voltage: 52, Insulation: 100}, now.Add(1*time.Minute))
	err = task2.Escalate(now.Add(2*time.Hour), "duty_chief")
	if !errors.Is(err, ErrInspectionNotOngoing) {
		t.Fatalf("expected ErrInspectionNotOngoing for completed task, got %v", err)
	}
}

func TestInspectionStartWrongOperator(t *testing.T) {
	now := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	task, _ := NewInspectionTask("insp-5", "cabin-1", "zone-A", "inspector-1", now, now.Add(8*time.Hour))
	err := task.Start("inspector-wrong", now.Add(1*time.Minute))
	if !errors.Is(err, ErrInspectorMismatch) {
		t.Fatalf("expected ErrInspectorMismatch, got %v", err)
	}
}
