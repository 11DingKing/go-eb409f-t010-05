package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/ejina/esd/internal/domain"
)

// EscalationWorker runs periodic background checks for overdue inspections
// and anomalies past their confirmation deadline.
//
// Rule 1: inspection tasks not filled before the shift end are auto-escalated
//
//	to the duty chief.
//
// Rule 2: high-risk anomalies not confirmed within the confirm timeout are
//
//	marked overdue and escalated two management levels up.
type EscalationWorker struct {
	service  *Service
	interval time.Duration
	clock    func() time.Time

	mu     sync.Mutex
	stopCh chan struct{}
	doneCh chan struct{}
}

// NewEscalationWorker creates a background worker with the given check interval.
func NewEscalationWorker(svc *Service, interval time.Duration) *EscalationWorker {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &EscalationWorker{
		service:  svc,
		interval: interval,
		clock:    time.Now,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
}

// SetClock overrides the worker's clock (for testing).
func (w *EscalationWorker) SetClock(fn func() time.Time) {
	w.clock = fn
}

// Run starts the periodic check loop. It blocks until ctx is cancelled or
// Stop is called.
func (w *EscalationWorker) Run(ctx context.Context) {
	defer close(w.doneCh)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.CheckOnce(ctx)
		}
	}
}

// Stop signals the worker to stop and waits for it to finish.
func (w *EscalationWorker) Stop() {
	w.mu.Lock()
	select {
	case <-w.stopCh:
		// already closed
	default:
		close(w.stopCh)
	}
	w.mu.Unlock()
	<-w.doneCh
}

// CheckOnce performs a single escalation pass for both inspections and
// anomalies, using the worker's clock.
func (w *EscalationWorker) CheckOnce(ctx context.Context) (inspectionsEscalated, anomaliesEscalated int) {
	now := w.clock()
	inspectionsEscalated = w.checkInspections(now)
	anomaliesEscalated = w.checkAnomalies(now)
	return
}

// checkInspections escalates any inspection task that is overdue (not filled
// before shift end and not yet escalated). Returns the count escalated.
func (w *EscalationWorker) checkInspections(now time.Time) int {
	count := 0
	for _, t := range w.service.ListInspections() {
		if !t.IsOverdue(now) {
			continue
		}
		target := w.service.escalationTarget
		if err := w.service.store.UpdateInspection(t.ID, func(task *domain.InspectionTask) error {
			return task.Escalate(now, target)
		}); err != nil {
			continue
		}
		count++
		w.service.notify("inspection_escalated",
			fmt.Sprintf(`{"task_id":"%s","inspector":"%s","escalated_to":"%s"}`,
				t.ID, t.InspectorID, target))
	}
	return count
}

// checkAnomalies marks high-risk anomalies past their confirmation deadline as
// overdue and escalates the reminder two management levels up. Returns the
// count escalated.
func (w *EscalationWorker) checkAnomalies(now time.Time) int {
	count := 0
	for _, a := range w.service.ListAnomalies() {
		if !a.IsConfirmOverdue(now) {
			continue
		}
		if err := w.service.store.UpdateAnomaly(a.ID, func(an *domain.Anomaly) error {
			return an.MarkOverdue(2) // two levels up
		}); err != nil {
			continue
		}
		count++
		w.service.notify("anomaly_overdue_escalation",
			fmt.Sprintf(`{"anomaly_id":"%s","cabin_id":"%s","levels_up":2}`,
				a.ID, a.CabinID))
	}
	return count
}
