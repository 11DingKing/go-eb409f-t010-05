package app

import (
	"context"
	"fmt"
	"time"

	"github.com/ejina/esd/internal/domain"
	"github.com/ejina/esd/internal/notify"
	"github.com/ejina/esd/internal/store"
)

// Service orchestrates the inspection / anomaly / repair workflow.
// It coordinates domain state transitions, cabin permission control,
// freeze enforcement, and notification dispatch.
type Service struct {
	store            *store.Store
	notifier         *notify.Notifier
	clock            func() time.Time
	anomalyTimeout   time.Duration
	shiftDuration    time.Duration
	escalationTarget string
}

// Config holds tunable parameters for the Service.
type Config struct {
	AnomalyConfirmTimeout time.Duration
	ShiftDuration         time.Duration
	EscalationTarget      string
}

// NewService creates a Service with the given dependencies and config.
func NewService(s *store.Store, n *notify.Notifier, cfg Config) *Service {
	svc := &Service{
		store:            s,
		notifier:         n,
		clock:            time.Now,
		anomalyTimeout:   cfg.AnomalyConfirmTimeout,
		shiftDuration:    cfg.ShiftDuration,
		escalationTarget: cfg.EscalationTarget,
	}
	if svc.anomalyTimeout == 0 {
		svc.anomalyTimeout = 15 * time.Minute
	}
	if svc.shiftDuration == 0 {
		svc.shiftDuration = 8 * time.Hour
	}
	if svc.escalationTarget == "" {
		svc.escalationTarget = "duty_chief"
	}
	return svc
}

// SetClock overrides the internal clock (for testing).
func (s *Service) SetClock(fn func() time.Time) {
	s.clock = fn
}

func (s *Service) now() time.Time {
	return s.clock()
}

// notify wraps the notifier, logging but never failing the business operation.
func (s *Service) notify(msgType, payload string) {
	_, _ = s.notifier.Notify(context.Background(), msgType, payload)
}

// --- Cabin management ---

// RegisterCabin creates and stores a new cabin.
func (s *Service) RegisterCabin(id, zone string) (*domain.Cabin, error) {
	if id == "" || zone == "" {
		return nil, fmt.Errorf("cabin id and zone are required")
	}
	if c, ok := s.store.GetCabin(id); ok {
		return c, nil
	}
	c := domain.NewCabin(id, zone)
	s.store.SaveCabin(c)
	return c, nil
}

// AcquirePermission acquires cabin operation permission for an operator.
// Blocks until the permission is granted, the context is cancelled, or the
// cabin is frozen.
func (s *Service) AcquirePermission(ctx context.Context, cabinID, operatorID string) error {
	cabin, ok := s.store.GetCabin(cabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", cabinID, store.ErrNotFound)
	}
	return cabin.AcquirePermission(ctx, operatorID)
}

// ReleasePermission releases the cabin permission held by operatorID.
func (s *Service) ReleasePermission(cabinID, operatorID string) error {
	cabin, ok := s.store.GetCabin(cabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", cabinID, store.ErrNotFound)
	}
	return cabin.ReleasePermission(operatorID)
}

// FreezeCabin freezes a cabin for black-start or grid-parallel switching.
func (s *Service) FreezeCabin(cabinID string, kind domain.FreezeKind) error {
	cabin, ok := s.store.GetCabin(cabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", cabinID, store.ErrNotFound)
	}
	if err := cabin.Freeze(kind); err != nil {
		return err
	}
	s.notify("cabin_frozen", fmt.Sprintf(`{"cabin_id":"%s","reason":"%s"}`, cabinID, kind))
	return nil
}

// UnfreezeCabin clears a cabin's freeze state.
func (s *Service) UnfreezeCabin(cabinID string) error {
	cabin, ok := s.store.GetCabin(cabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", cabinID, store.ErrNotFound)
	}
	if err := cabin.Unfreeze(); err != nil {
		return err
	}
	s.notify("cabin_unfrozen", fmt.Sprintf(`{"cabin_id":"%s"}`, cabinID))
	return nil
}

// CabinInfo is a snapshot of a cabin's current state.
type CabinInfo struct {
	ID           string `json:"id"`
	Zone         string `json:"zone"`
	Holder       string `json:"holder"`
	Frozen       bool   `json:"frozen"`
	FreezeReason string `json:"freeze_reason,omitempty"`
	QueueLen     int    `json:"queue_len"`
}

// GetCabinInfo returns the current state of a cabin.
func (s *Service) GetCabinInfo(cabinID string) (CabinInfo, error) {
	cabin, ok := s.store.GetCabin(cabinID)
	if !ok {
		return CabinInfo{}, fmt.Errorf("cabin %s: %w", cabinID, store.ErrNotFound)
	}
	return CabinInfo{
		ID:           cabin.ID(),
		Zone:         cabin.Zone(),
		Holder:       cabin.Holder(),
		Frozen:       cabin.IsFrozen(),
		FreezeReason: cabin.FreezeState().String(),
		QueueLen:     cabin.QueueLen(),
	}, nil
}

// ListCabins returns info for all cabins.
func (s *Service) ListCabins() []CabinInfo {
	cabins := s.store.ListCabins()
	out := make([]CabinInfo, 0, len(cabins))
	for _, c := range cabins {
		out = append(out, CabinInfo{
			ID:           c.ID(),
			Zone:         c.Zone(),
			Holder:       c.Holder(),
			Frozen:       c.IsFrozen(),
			FreezeReason: c.FreezeState().String(),
			QueueLen:     c.QueueLen(),
		})
	}
	return out
}

// --- Inspection ---

// AssignInspection creates a new inspection task for a cabin and zone.
// The shift end defaults to now + shiftDuration.
func (s *Service) AssignInspection(cabinID, zone, inspectorID string) (*domain.InspectionTask, error) {
	now := s.now()
	task, err := domain.NewInspectionTask(
		domain.NewID("insp"), cabinID, zone, inspectorID, now, now.Add(s.shiftDuration),
	)
	if err != nil {
		return nil, err
	}
	s.store.SaveInspection(task)
	s.notify("inspection_assigned", fmt.Sprintf(`{"task_id":"%s","cabin_id":"%s","inspector":"%s"}`,
		task.ID, cabinID, inspectorID))
	return task, nil
}

// StartInspection transitions a task to InProgress. The caller must already
// hold the cabin permission, and the cabin must not be frozen.
func (s *Service) StartInspection(taskID, operatorID string) error {
	task, err := s.store.GetInspection(taskID)
	if err != nil {
		return err
	}
	cabin, ok := s.store.GetCabin(task.CabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", task.CabinID, store.ErrNotFound)
	}
	if cabin.IsFrozen() {
		return domain.ErrCabinFrozen
	}
	if cabin.Holder() != operatorID {
		return domain.ErrNotPermissionHolder
	}
	return s.store.UpdateInspection(taskID, func(t *domain.InspectionTask) error {
		return t.Start(operatorID, s.now())
	})
}

// FillInspection records inspection results and completes the task.
// The cabin must not be frozen (prevents data writes during switching).
func (s *Service) FillInspection(taskID string, results domain.InspectionResults) error {
	task, err := s.store.GetInspection(taskID)
	if err != nil {
		return err
	}
	cabin, ok := s.store.GetCabin(task.CabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", task.CabinID, store.ErrNotFound)
	}
	if cabin.IsFrozen() {
		return domain.ErrCabinFrozen
	}
	if err := results.Validate(); err != nil {
		return err
	}
	return s.store.UpdateInspection(taskID, func(t *domain.InspectionTask) error {
		return t.Fill(results, s.now())
	})
}

// ListInspections returns all inspection tasks.
func (s *Service) ListInspections() []domain.InspectionTask {
	return s.store.ListInspections()
}

// --- Anomaly ---

// ReportAnomaly creates a new anomaly ticket from an inspection finding.
// If highRisk is true the 15-minute confirmation deadline applies.
func (s *Service) ReportAnomaly(cabinID, inspectionID, reporterID, typ, description string, highRisk bool) (*domain.Anomaly, error) {
	var anomalyType domain.AnomalyType
	switch typ {
	case "temperature":
		anomalyType = domain.AnomalyTypeTemperature
	case "voltage":
		anomalyType = domain.AnomalyTypeVoltage
	case "insulation":
		anomalyType = domain.AnomalyTypeInsulation
	default:
		return nil, fmt.Errorf("%w: %q", domain.ErrInvalidAnomalyType, typ)
	}
	timeout := time.Duration(0)
	if highRisk {
		timeout = s.anomalyTimeout
	}
	a, err := domain.NewAnomaly(
		domain.NewID("anom"), cabinID, inspectionID, reporterID,
		anomalyType, description, s.now(), timeout,
	)
	if err != nil {
		return nil, err
	}
	s.store.SaveAnomaly(a)
	s.notify("anomaly_reported", fmt.Sprintf(`{"anomaly_id":"%s","cabin_id":"%s","type":"%s","high_risk":%v}`,
		a.ID, cabinID, typ, highRisk))
	return a, nil
}

// ConfirmAnomaly records the duty officer's confirmation and severity level.
func (s *Service) ConfirmAnomaly(anomalyID, confirmerID string, level domain.AnomalyLevel) error {
	if err := s.store.UpdateAnomaly(anomalyID, func(a *domain.Anomaly) error {
		return a.Confirm(confirmerID, level, s.now())
	}); err != nil {
		return err
	}
	s.notify("anomaly_confirmed", fmt.Sprintf(`{"anomaly_id":"%s","level":"%s","by":"%s"}`,
		anomalyID, level, confirmerID))
	return nil
}

// ListAnomalies returns all anomaly tickets.
func (s *Service) ListAnomalies() []domain.Anomaly {
	return s.store.ListAnomalies()
}

// --- Repair ---

// DispatchRepair creates a repair work order from a confirmed high-risk anomaly.
// The anomaly must be confirmed with a high severity level.
func (s *Service) DispatchRepair(anomalyID string) (*domain.RepairOrder, error) {
	a, err := s.store.GetAnomaly(anomalyID)
	if err != nil {
		return nil, err
	}
	r, err := domain.NewRepairOrder(domain.NewID("repair"), anomalyID, a.CabinID, s.now())
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateAnomaly(anomalyID, func(a *domain.Anomaly) error {
		return a.Dispatch(r.ID, s.now())
	}); err != nil {
		return nil, err
	}
	s.store.SaveRepair(r)
	s.notify("repair_dispatched", fmt.Sprintf(`{"repair_id":"%s","anomaly_id":"%s","cabin_id":"%s"}`,
		r.ID, anomalyID, a.CabinID))
	return r, nil
}

// AcceptRepair lets an engineer claim a dispatched repair order.
func (s *Service) AcceptRepair(repairID, engineerID string) error {
	if err := s.store.UpdateRepair(repairID, func(r *domain.RepairOrder) error {
		return r.Accept(engineerID, s.now())
	}); err != nil {
		return err
	}
	s.notify("repair_accepted", fmt.Sprintf(`{"repair_id":"%s","engineer":"%s"}`, repairID, engineerID))
	return nil
}

// CompleteRepair records disposal photos and transitions to pending review.
// The cabin must not be frozen and at least one photo is required.
func (s *Service) CompleteRepair(repairID string, photos []string, note string) error {
	r, err := s.store.GetRepair(repairID)
	if err != nil {
		return err
	}
	cabin, ok := s.store.GetCabin(r.CabinID)
	if !ok {
		return fmt.Errorf("cabin %s: %w", r.CabinID, store.ErrNotFound)
	}
	if cabin.IsFrozen() {
		return domain.ErrCabinFrozen
	}
	if len(photos) == 0 {
		return domain.ErrRepairPhotosRequired
	}
	return s.store.UpdateRepair(repairID, func(r *domain.RepairOrder) error {
		return r.Complete(photos, note, s.now())
	})
}

// ReviewRepair records the inspector's re-verification. If the review passes
// the order is closed and the linked anomaly is also closed. If the review
// fails the order is reopened so the engineer can redo the work.
func (s *Service) ReviewRepair(repairID, reviewerID string, passed bool) error {
	r, err := s.store.GetRepair(repairID)
	if err != nil {
		return err
	}
	if err := s.store.UpdateRepair(repairID, func(r *domain.RepairOrder) error {
		return r.Review(reviewerID, passed, s.now())
	}); err != nil {
		return err
	}
	if !passed {
		_ = s.store.UpdateRepair(repairID, func(r *domain.RepairOrder) error {
			return r.Reopen(s.now())
		})
		s.notify("repair_rejected", fmt.Sprintf(`{"repair_id":"%s","reviewer":"%s"}`, repairID, reviewerID))
		return nil
	}
	// Approved: close the repair and the linked anomaly.
	_ = s.store.UpdateRepair(repairID, func(r *domain.RepairOrder) error {
		return r.Close()
	})
	_ = s.store.UpdateAnomaly(r.AnomalyID, func(a *domain.Anomaly) error {
		return a.Close()
	})
	s.notify("repair_closed", fmt.Sprintf(`{"repair_id":"%s","reviewer":"%s"}`, repairID, reviewerID))
	return nil
}

// ListRepairs returns all repair orders.
func (s *Service) ListRepairs() []domain.RepairOrder {
	return s.store.ListRepairs()
}

// --- Single-entity getters (for HTTP layer) ---

// GetInspection returns a copy of the inspection task.
func (s *Service) GetInspection(id string) (domain.InspectionTask, error) {
	return s.store.GetInspection(id)
}

// GetAnomaly returns a copy of the anomaly.
func (s *Service) GetAnomaly(id string) (domain.Anomaly, error) {
	return s.store.GetAnomaly(id)
}

// GetRepair returns a copy of the repair order.
func (s *Service) GetRepair(id string) (domain.RepairOrder, error) {
	return s.store.GetRepair(id)
}
