package domain

import (
	"errors"
	"fmt"
	"time"
)

// InspectionStatus represents the lifecycle state of an inspection task.
type InspectionStatus int

const (
	InspectionAssigned InspectionStatus = iota
	InspectionInProgress
	InspectionCompleted
	InspectionEscalated
)

func (s InspectionStatus) String() string {
	switch s {
	case InspectionAssigned:
		return "assigned"
	case InspectionInProgress:
		return "in_progress"
	case InspectionCompleted:
		return "completed"
	case InspectionEscalated:
		return "escalated"
	default:
		return "unknown"
	}
}

// Inspection-level errors.
var (
	ErrInspectionNotFound       = errors.New("inspection not found")
	ErrInspectionNotAssigned    = errors.New("inspection is not in assigned state")
	ErrInspectionAlreadyStarted = errors.New("inspection already started")
	ErrInspectionAlreadyFilled  = errors.New("inspection results already filled")
	ErrInspectorMismatch        = errors.New("operator is not the assigned inspector")
	ErrInspectionNotOngoing     = errors.New("inspection is not in an ongoing state")
	ErrInvalidResults           = errors.New("invalid inspection results")
	ErrInvalidShiftEnd          = errors.New("shift end must be in the future")
)

// InspectionResults captures on-site measurements taken during a cabin inspection.
type InspectionResults struct {
	Temperature float64 `json:"temperature"`
	Voltage     float64 `json:"voltage"`
	Insulation  float64 `json:"insulation"`
	Notes       string  `json:"notes"`
}

// InspectionTask is a daily inspection assignment for a battery cabin.
type InspectionTask struct {
	ID          string             `json:"id"`
	CabinID     string             `json:"cabin_id"`
	Zone        string             `json:"zone"`
	InspectorID string             `json:"inspector_id"`
	Status      InspectionStatus   `json:"status"`
	AssignedAt  time.Time          `json:"assigned_at"`
	ShiftEnd    time.Time          `json:"shift_end"`
	StartedAt   *time.Time         `json:"started_at,omitempty"`
	Results     *InspectionResults `json:"results,omitempty"`
	FilledAt    *time.Time         `json:"filled_at,omitempty"`
	EscalatedAt *time.Time         `json:"escalated_at,omitempty"`
	EscalatedTo string             `json:"escalated_to,omitempty"`
}

// NewInspectionTask creates a new task in the Assigned state.
func NewInspectionTask(id, cabinID, zone, inspectorID string, assignedAt, shiftEnd time.Time) (*InspectionTask, error) {
	if id == "" || cabinID == "" || inspectorID == "" {
		return nil, ErrInspectionNotFound
	}
	if !shiftEnd.After(assignedAt) {
		return nil, ErrInvalidShiftEnd
	}
	return &InspectionTask{
		ID:          id,
		CabinID:     cabinID,
		Zone:        zone,
		InspectorID: inspectorID,
		Status:      InspectionAssigned,
		AssignedAt:  assignedAt,
		ShiftEnd:    shiftEnd,
	}, nil
}

// Start transitions the task from Assigned to InProgress.
func (t *InspectionTask) Start(operatorID string, now time.Time) error {
	if operatorID != t.InspectorID {
		return fmt.Errorf("%w: expected %q, got %q", ErrInspectorMismatch, t.InspectorID, operatorID)
	}
	switch t.Status {
	case InspectionInProgress:
		return nil // idempotent
	case InspectionAssigned:
		t.Status = InspectionInProgress
		ts := now
		t.StartedAt = &ts
		return nil
	default:
		return fmt.Errorf("%w: current status %s", ErrInspectionNotAssigned, t.Status)
	}
}

// Fill records inspection results and transitions to Completed.
func (t *InspectionTask) Fill(results InspectionResults, now time.Time) error {
	switch t.Status {
	case InspectionCompleted:
		return ErrInspectionAlreadyFilled
	case InspectionInProgress:
		// ok
	case InspectionAssigned:
		// Allow filling directly from assigned (inspector may have acquired permission separately).
		t.Status = InspectionInProgress
		ts := now
		t.StartedAt = &ts
	default:
		return fmt.Errorf("%w: current status %s", ErrInspectionNotOngoing, t.Status)
	}
	if err := results.Validate(); err != nil {
		return err
	}
	t.Results = &results
	ts := now
	t.FilledAt = &ts
	t.Status = InspectionCompleted
	return nil
}

// Escalate transitions the task to Escalated, recording who it was escalated to.
func (t *InspectionTask) Escalate(now time.Time, escalatedTo string) error {
	if t.Status == InspectionEscalated {
		return nil // idempotent
	}
	if t.Status == InspectionCompleted {
		return fmt.Errorf("%w: inspection already completed", ErrInspectionNotOngoing)
	}
	t.Status = InspectionEscalated
	ts := now
	t.EscalatedAt = &ts
	t.EscalatedTo = escalatedTo
	return nil
}

// IsOverdue reports whether the task has not been filled before the shift ended.
func (t *InspectionTask) IsOverdue(now time.Time) bool {
	if t.Status == InspectionCompleted || t.Status == InspectionEscalated {
		return false
	}
	return now.After(t.ShiftEnd)
}

// Validate checks that the inspection results contain sensible values.
func (r InspectionResults) Validate() error {
	if r.Temperature < -50 || r.Temperature > 200 {
		return fmt.Errorf("%w: temperature out of range", ErrInvalidResults)
	}
	if r.Voltage < 0 {
		return fmt.Errorf("%w: voltage must be non-negative", ErrInvalidResults)
	}
	if r.Insulation < 0 {
		return fmt.Errorf("%w: insulation must be non-negative", ErrInvalidResults)
	}
	return nil
}
