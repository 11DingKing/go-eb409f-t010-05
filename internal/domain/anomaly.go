package domain

import (
	"errors"
	"fmt"
	"time"
)

// AnomalyLevel represents the severity assigned by the duty officer.
type AnomalyLevel int

const (
	AnomalyLevelUnknown AnomalyLevel = iota
	AnomalyLevelLow
	AnomalyLevelMedium
	AnomalyLevelHigh
)

func (l AnomalyLevel) String() string {
	switch l {
	case AnomalyLevelLow:
		return "low"
	case AnomalyLevelMedium:
		return "medium"
	case AnomalyLevelHigh:
		return "high"
	default:
		return "unknown"
	}
}

// AnomalyStatus represents the lifecycle of an equipment anomaly ticket.
type AnomalyStatus int

const (
	AnomalyReported AnomalyStatus = iota
	AnomalyConfirmed
	AnomalyDispatched
	AnomalyClosed
	AnomalyOverdue
)

func (s AnomalyStatus) String() string {
	switch s {
	case AnomalyReported:
		return "reported"
	case AnomalyConfirmed:
		return "confirmed"
	case AnomalyDispatched:
		return "dispatched"
	case AnomalyClosed:
		return "closed"
	case AnomalyOverdue:
		return "overdue"
	default:
		return "unknown"
	}
}

// AnomalyType categorises the kind of equipment defect found.
type AnomalyType string

const (
	AnomalyTypeTemperature AnomalyType = "temperature"
	AnomalyTypeVoltage     AnomalyType = "voltage"
	AnomalyTypeInsulation  AnomalyType = "insulation"
)

// Anomaly-level errors.
var (
	ErrAnomalyNotFound          = errors.New("anomaly not found")
	ErrAnomalyNotReported       = errors.New("anomaly is not in reported state")
	ErrAnomalyAlreadyConfirmed  = errors.New("anomaly already confirmed")
	ErrAnomalyNotConfirmed      = errors.New("anomaly must be confirmed first")
	ErrAnomalyNotHighRisk       = errors.New("anomaly is not high risk, cannot dispatch repair")
	ErrAnomalyAlreadyDispatched = errors.New("anomaly already dispatched")
	ErrInvalidAnomalyType       = errors.New("invalid anomaly type")
	ErrEmptyReporter            = errors.New("reporter id is required")
	ErrNoConfirmDeadline        = errors.New("anomaly has no confirm deadline")
)

// Anomaly is an equipment defect ticket created from an inspection finding.
type Anomaly struct {
	ID              string        `json:"id"`
	CabinID         string        `json:"cabin_id"`
	InspectionID    string        `json:"inspection_id"`
	ReporterID      string        `json:"reporter_id"`
	Type            AnomalyType   `json:"type"`
	Description     string        `json:"description"`
	Level           AnomalyLevel  `json:"level"`
	Status          AnomalyStatus `json:"status"`
	ReportedAt      time.Time     `json:"reported_at"`
	ConfirmDeadline time.Time     `json:"confirm_deadline,omitempty"`
	ConfirmedAt     *time.Time    `json:"confirmed_at,omitempty"`
	ConfirmedBy     string        `json:"confirmed_by,omitempty"`
	RepairID        string        `json:"repair_id,omitempty"`
	EscalatedLevels int           `json:"escalated_levels,omitempty"`
}

// NewAnomaly creates a new anomaly ticket in the Reported state.
// If confirmTimeout is positive the anomaly carries a confirmation deadline
// (reportedAt + timeout); a zero timeout means no deadline (non-high-risk).
func NewAnomaly(id, cabinID, inspectionID, reporterID string, typ AnomalyType, description string, reportedAt time.Time, confirmTimeout time.Duration) (*Anomaly, error) {
	if id == "" || cabinID == "" {
		return nil, ErrAnomalyNotFound
	}
	if reporterID == "" {
		return nil, ErrEmptyReporter
	}
	switch typ {
	case AnomalyTypeTemperature, AnomalyTypeVoltage, AnomalyTypeInsulation:
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidAnomalyType, typ)
	}
	a := &Anomaly{
		ID:           id,
		CabinID:      cabinID,
		InspectionID: inspectionID,
		ReporterID:   reporterID,
		Type:         typ,
		Description:  description,
		Level:        AnomalyLevelUnknown,
		Status:       AnomalyReported,
		ReportedAt:   reportedAt,
	}
	if confirmTimeout > 0 {
		a.ConfirmDeadline = reportedAt.Add(confirmTimeout)
	}
	return a, nil
}

// HasConfirmDeadline reports whether the anomaly carries a confirmation deadline
// (i.e. it is flagged for the 15-minute high-risk window).
func (a *Anomaly) HasConfirmDeadline() bool {
	return !a.ConfirmDeadline.IsZero()
}

// IsConfirmOverdue reports whether the confirmation deadline has passed without
// the anomaly being confirmed or dispatched.
func (a *Anomaly) IsConfirmOverdue(now time.Time) bool {
	if !a.HasConfirmDeadline() {
		return false
	}
	if a.Status == AnomalyConfirmed || a.Status == AnomalyDispatched || a.Status == AnomalyClosed {
		return false
	}
	return now.After(a.ConfirmDeadline)
}

// Confirm records the duty officer's confirmation and assigned severity level.
func (a *Anomaly) Confirm(by string, level AnomalyLevel, now time.Time) error {
	if by == "" {
		return ErrEmptyReporter
	}
	switch a.Status {
	case AnomalyConfirmed, AnomalyDispatched:
		return nil // idempotent: keep existing level
	case AnomalyReported, AnomalyOverdue:
		ts := now
		a.ConfirmedAt = &ts
		a.ConfirmedBy = by
		a.Level = level
		a.Status = AnomalyConfirmed
		return nil
	default:
		return fmt.Errorf("%w: current status %s", ErrAnomalyNotReported, a.Status)
	}
}

// Dispatch links the anomaly to a repair work order and transitions to Dispatched.
// Only high-risk anomalies may be dispatched.
func (a *Anomaly) Dispatch(repairID string, now time.Time) error {
	if repairID == "" {
		return ErrRepairNotFound
	}
	switch a.Status {
	case AnomalyDispatched:
		return nil // idempotent
	case AnomalyConfirmed:
		if a.Level != AnomalyLevelHigh {
			return ErrAnomalyNotHighRisk
		}
		a.RepairID = repairID
		a.Status = AnomalyDispatched
		return nil
	default:
		return fmt.Errorf("%w: current status %s", ErrAnomalyNotConfirmed, a.Status)
	}
}

// Close transitions the anomaly to Closed. Called after the linked repair is
// closed (for dispatched anomalies) or when a non-high-risk anomaly is resolved.
func (a *Anomaly) Close() error {
	if a.Status == AnomalyClosed {
		return nil
	}
	a.Status = AnomalyClosed
	return nil
}

// MarkOverdue flags the anomaly as past its confirmation deadline and records
// how many management levels have been notified.
func (a *Anomaly) MarkOverdue(levels int) error {
	if !a.HasConfirmDeadline() {
		return ErrNoConfirmDeadline
	}
	if a.Status == AnomalyConfirmed || a.Status == AnomalyDispatched || a.Status == AnomalyClosed {
		return fmt.Errorf("%w: current status %s", ErrAnomalyNotReported, a.Status)
	}
	a.Status = AnomalyOverdue
	a.EscalatedLevels = levels
	return nil
}
