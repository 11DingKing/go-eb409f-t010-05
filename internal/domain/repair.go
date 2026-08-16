package domain

import (
	"errors"
	"fmt"
	"time"
)

// RepairStatus represents the lifecycle of a repair work order.
type RepairStatus int

const (
	RepairDispatched RepairStatus = iota
	RepairAccepted
	RepairInProgress
	RepairPendingReview
	RepairApproved
	RepairClosed
	RepairRejected
	RepairReopened
)

func (s RepairStatus) String() string {
	switch s {
	case RepairDispatched:
		return "dispatched"
	case RepairAccepted:
		return "accepted"
	case RepairInProgress:
		return "in_progress"
	case RepairPendingReview:
		return "pending_review"
	case RepairApproved:
		return "approved"
	case RepairClosed:
		return "closed"
	case RepairRejected:
		return "rejected"
	case RepairReopened:
		return "reopened"
	default:
		return "unknown"
	}
}

// Repair-level errors.
var (
	ErrRepairNotFound         = errors.New("repair not found")
	ErrRepairNotDispatched    = errors.New("repair is not in dispatched state")
	ErrRepairAlreadyAccepted  = errors.New("repair already accepted")
	ErrEngineerMismatch       = errors.New("operator is not the assigned engineer")
	ErrRepairNotInProgress    = errors.New("repair is not in an active working state")
	ErrRepairPhotosRequired   = errors.New("at least one disposal photo is required")
	ErrRepairNotPendingReview = errors.New("repair is not pending review")
	ErrRepairNotApproved      = errors.New("repair must be approved before closing")
	ErrRepairAlreadyClosed    = errors.New("repair already closed")
)

// RepairOrder is a maintenance work order derived from a high-risk anomaly.
type RepairOrder struct {
	ID           string       `json:"id"`
	AnomalyID    string       `json:"anomaly_id"`
	CabinID      string       `json:"cabin_id"`
	EngineerID   string       `json:"engineer_id,omitempty"`
	Status       RepairStatus `json:"status"`
	DispatchedAt time.Time    `json:"dispatched_at"`
	AcceptedAt   *time.Time   `json:"accepted_at,omitempty"`
	CompletedAt  *time.Time   `json:"completed_at,omitempty"`
	Photos       []string     `json:"photos,omitempty"`
	DisposalNote string       `json:"disposal_note,omitempty"`
	ReviewedBy   string       `json:"reviewed_by,omitempty"`
	ReviewedAt   *time.Time   `json:"reviewed_at,omitempty"`
	ReviewPassed bool         `json:"review_passed"`
	ReopenCount  int          `json:"reopen_count"`
}

// NewRepairOrder creates a new repair order in the Dispatched state.
func NewRepairOrder(id, anomalyID, cabinID string, dispatchedAt time.Time) (*RepairOrder, error) {
	if id == "" || anomalyID == "" || cabinID == "" {
		return nil, ErrRepairNotFound
	}
	return &RepairOrder{
		ID:           id,
		AnomalyID:    anomalyID,
		CabinID:      cabinID,
		Status:       RepairDispatched,
		DispatchedAt: dispatchedAt,
	}, nil
}

// Accept transitions the order from Dispatched to Accepted, recording the
// engineer who claimed it.
func (r *RepairOrder) Accept(engineerID string, now time.Time) error {
	if engineerID == "" {
		return ErrEngineerMismatch
	}
	switch r.Status {
	case RepairAccepted, RepairInProgress, RepairPendingReview:
		if r.EngineerID != engineerID {
			return fmt.Errorf("%w: expected %q, got %q", ErrEngineerMismatch, r.EngineerID, engineerID)
		}
		return nil // idempotent
	case RepairDispatched, RepairReopened:
		r.EngineerID = engineerID
		ts := now
		r.AcceptedAt = &ts
		r.Status = RepairAccepted
		return nil
	default:
		return fmt.Errorf("%w: current status %s", ErrRepairNotDispatched, r.Status)
	}
}

// BeginWork transitions from Accepted to InProgress.
func (r *RepairOrder) BeginWork(now time.Time) error {
	switch r.Status {
	case RepairInProgress:
		return nil
	case RepairAccepted:
		r.Status = RepairInProgress
		return nil
	default:
		return fmt.Errorf("%w: current status %s", ErrRepairNotInProgress, r.Status)
	}
}

// Complete records disposal photos and notes, transitioning to PendingReview.
// At least one photo is required; otherwise the order stays InProgress and an
// error is returned.
func (r *RepairOrder) Complete(photos []string, note string, now time.Time) error {
	switch r.Status {
	case RepairPendingReview:
		return nil // idempotent
	case RepairAccepted, RepairInProgress, RepairReopened:
		if len(photos) == 0 {
			return ErrRepairPhotosRequired
		}
		r.Photos = append(r.Photos, photos...)
		r.DisposalNote = note
		ts := now
		r.CompletedAt = &ts
		r.Status = RepairPendingReview
		return nil
	default:
		return fmt.Errorf("%w: current status %s", ErrRepairNotInProgress, r.Status)
	}
}

// Review records the inspector's re-verification result. If passed, the order
// transitions to Approved; if failed, it transitions to Rejected and then
// Reopened so the engineer can redo the work.
func (r *RepairOrder) Review(reviewerID string, passed bool, now time.Time) error {
	if reviewerID == "" {
		return ErrEmptyReporter
	}
	if r.Status != RepairPendingReview {
		return fmt.Errorf("%w: current status %s", ErrRepairNotPendingReview, r.Status)
	}
	r.ReviewedBy = reviewerID
	ts := now
	r.ReviewedAt = &ts
	r.ReviewPassed = passed
	if passed {
		r.Status = RepairApproved
	} else {
		r.Status = RepairRejected
		r.ReopenCount++
	}
	return nil
}

// Reopen transitions a rejected order back to a working state so the engineer
// can redo the repair. This is the "退回重开" (return and reopen) path.
func (r *RepairOrder) Reopen(now time.Time) error {
	switch r.Status {
	case RepairReopened:
		return nil
	case RepairRejected:
		r.Status = RepairReopened
		r.CompletedAt = nil
		r.Photos = nil
		return nil
	default:
		return fmt.Errorf("can only reopen a rejected repair, current status %s", r.Status)
	}
}

// Close finalises an approved order. Only approved orders may be closed.
func (r *RepairOrder) Close() error {
	if r.Status == RepairClosed {
		return nil
	}
	if r.Status != RepairApproved {
		return fmt.Errorf("%w: current status %s", ErrRepairNotApproved, r.Status)
	}
	r.Status = RepairClosed
	return nil
}

// CanClose reports whether the order has passed review and may be closed.
func (r *RepairOrder) CanClose() bool {
	return r.Status == RepairApproved
}
