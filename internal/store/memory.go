package store

import (
	"errors"
	"sync"

	"github.com/ejina/esd/internal/domain"
)

// ErrNotFound is returned when a referenced entity does not exist.
var ErrNotFound = errors.New("entity not found")

// Store is a thread-safe in-memory persistence layer for all domain entities.
// It holds pointers to cabins (which manage their own internal concurrency)
// and uses a callback-style update pattern for the plain state-machine entities.
type Store struct {
	mu          sync.RWMutex
	cabins      map[string]*domain.Cabin
	inspections map[string]*domain.InspectionTask
	anomalies   map[string]*domain.Anomaly
	repairs     map[string]*domain.RepairOrder
}

// New creates an empty Store.
func New() *Store {
	return &Store{
		cabins:      make(map[string]*domain.Cabin),
		inspections: make(map[string]*domain.InspectionTask),
		anomalies:   make(map[string]*domain.Anomaly),
		repairs:     make(map[string]*domain.RepairOrder),
	}
}

// --- Cabins ---

// SaveCabin stores or replaces a cabin.
func (s *Store) SaveCabin(c *domain.Cabin) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cabins[c.ID()] = c
}

// GetCabin returns the cabin pointer (cabin manages its own locking).
func (s *Store) GetCabin(id string) (*domain.Cabin, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.cabins[id]
	return c, ok
}

// ListCabins returns a snapshot of all cabins.
func (s *Store) ListCabins() []*domain.Cabin {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.Cabin, 0, len(s.cabins))
	for _, c := range s.cabins {
		out = append(out, c)
	}
	return out
}

// --- Inspections ---

// SaveInspection stores or replaces an inspection task.
func (s *Store) SaveInspection(t *domain.InspectionTask) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inspections[t.ID] = t
}

// GetInspection returns a copy of the inspection task.
func (s *Store) GetInspection(id string) (domain.InspectionTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.inspections[id]
	if !ok {
		return domain.InspectionTask{}, ErrNotFound
	}
	return *t, nil
}

// UpdateInspection applies fn to the stored inspection under the store lock.
func (s *Store) UpdateInspection(id string, fn func(*domain.InspectionTask) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.inspections[id]
	if !ok {
		return ErrNotFound
	}
	return fn(t)
}

// ListInspections returns copies of all inspection tasks.
func (s *Store) ListInspections() []domain.InspectionTask {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.InspectionTask, 0, len(s.inspections))
	for _, t := range s.inspections {
		out = append(out, *t)
	}
	return out
}

// --- Anomalies ---

// SaveAnomaly stores or replaces an anomaly.
func (s *Store) SaveAnomaly(a *domain.Anomaly) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.anomalies[a.ID] = a
}

// GetAnomaly returns a copy of the anomaly.
func (s *Store) GetAnomaly(id string) (domain.Anomaly, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.anomalies[id]
	if !ok {
		return domain.Anomaly{}, ErrNotFound
	}
	return *a, nil
}

// UpdateAnomaly applies fn to the stored anomaly under the store lock.
func (s *Store) UpdateAnomaly(id string, fn func(*domain.Anomaly) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.anomalies[id]
	if !ok {
		return ErrNotFound
	}
	return fn(a)
}

// ListAnomalies returns copies of all anomalies.
func (s *Store) ListAnomalies() []domain.Anomaly {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Anomaly, 0, len(s.anomalies))
	for _, a := range s.anomalies {
		out = append(out, *a)
	}
	return out
}

// --- Repairs ---

// SaveRepair stores or replaces a repair order.
func (s *Store) SaveRepair(r *domain.RepairOrder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairs[r.ID] = r
}

// GetRepair returns a copy of the repair order.
func (s *Store) GetRepair(id string) (domain.RepairOrder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.repairs[id]
	if !ok {
		return domain.RepairOrder{}, ErrNotFound
	}
	return *r, nil
}

// UpdateRepair applies fn to the stored repair under the store lock.
func (s *Store) UpdateRepair(id string, fn func(*domain.RepairOrder) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.repairs[id]
	if !ok {
		return ErrNotFound
	}
	return fn(r)
}

// ListRepairs returns copies of all repair orders.
func (s *Store) ListRepairs() []domain.RepairOrder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.RepairOrder, 0, len(s.repairs))
	for _, r := range s.repairs {
		out = append(out, *r)
	}
	return out
}
