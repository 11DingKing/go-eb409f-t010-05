package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ejina/esd/internal/app"
	"github.com/ejina/esd/internal/domain"
	"github.com/ejina/esd/internal/notify"
)

// Handler wires HTTP endpoints to the application Service.
type Handler struct {
	svc      *app.Service
	notifier *notify.Notifier
}

// New creates a new Handler.
func New(svc *app.Service, n *notify.Notifier) *Handler {
	return &Handler{svc: svc, notifier: n}
}

// Router returns an http.Handler with all endpoints registered.
func (h *Handler) Router() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", h.healthz)

	// Cabins
	mux.HandleFunc("POST /api/cabins", h.registerCabin)
	mux.HandleFunc("GET /api/cabins", h.listCabins)
	mux.HandleFunc("GET /api/cabins/{id}", h.getCabin)
	mux.HandleFunc("POST /api/cabins/{id}/permission", h.acquirePermission)
	mux.HandleFunc("DELETE /api/cabins/{id}/permission", h.releasePermission)
	mux.HandleFunc("POST /api/cabins/{id}/freeze", h.freezeCabin)
	mux.HandleFunc("POST /api/cabins/{id}/unfreeze", h.unfreezeCabin)

	// Inspections
	mux.HandleFunc("POST /api/inspections", h.assignInspection)
	mux.HandleFunc("GET /api/inspections", h.listInspections)
	mux.HandleFunc("POST /api/inspections/{id}/start", h.startInspection)
	mux.HandleFunc("POST /api/inspections/{id}/fill", h.fillInspection)

	// Anomalies
	mux.HandleFunc("POST /api/anomalies", h.reportAnomaly)
	mux.HandleFunc("GET /api/anomalies", h.listAnomalies)
	mux.HandleFunc("POST /api/anomalies/{id}/confirm", h.confirmAnomaly)

	// Repairs
	mux.HandleFunc("POST /api/repairs", h.dispatchRepair)
	mux.HandleFunc("GET /api/repairs", h.listRepairs)
	mux.HandleFunc("POST /api/repairs/{id}/accept", h.acceptRepair)
	mux.HandleFunc("POST /api/repairs/{id}/complete", h.completeRepair)
	mux.HandleFunc("POST /api/repairs/{id}/review", h.reviewRepair)

	// Notifications (diagnostics)
	mux.HandleFunc("GET /api/notifications", h.listNotifications)
	mux.HandleFunc("POST /api/notifications/recover", h.recoverNotifications)

	return h.withRecover(h.withLogger(mux))
}

// --- Middleware ---

func (h *Handler) withLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		_ = start
	})
}

func (h *Handler) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeError(w, http.StatusInternalServerError, fmt.Sprintf("panic: %v", rec))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// --- Helpers ---

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(r *http.Request, v interface{}) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func pathID(r *http.Request, param string) string {
	return r.PathValue(param)
}

func statusForError(err error) int {
	switch {
	case errors.Is(err, domain.ErrCabinFrozen),
		errors.Is(err, domain.ErrPermissionHeld),
		errors.Is(err, domain.ErrNotPermissionHolder),
		errors.Is(err, domain.ErrAlreadyWaiting):
		return http.StatusConflict
	case errors.Is(err, domain.ErrInspectionNotFound),
		errors.Is(err, domain.ErrAnomalyNotFound),
		errors.Is(err, domain.ErrRepairNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrInspectionNotAssigned),
		errors.Is(err, domain.ErrInspectionAlreadyFilled),
		errors.Is(err, domain.ErrInspectorMismatch),
		errors.Is(err, domain.ErrAnomalyNotReported),
		errors.Is(err, domain.ErrAnomalyNotConfirmed),
		errors.Is(err, domain.ErrAnomalyNotHighRisk),
		errors.Is(err, domain.ErrAnomalyAlreadyConfirmed),
		errors.Is(err, domain.ErrAnomalyAlreadyDispatched),
		errors.Is(err, domain.ErrRepairNotDispatched),
		errors.Is(err, domain.ErrRepairAlreadyAccepted),
		errors.Is(err, domain.ErrRepairNotInProgress),
		errors.Is(err, domain.ErrRepairNotPendingReview),
		errors.Is(err, domain.ErrRepairNotApproved),
		errors.Is(err, domain.ErrRepairAlreadyClosed),
		errors.Is(err, domain.ErrRepairPhotosRequired),
		errors.Is(err, domain.ErrInvalidResults),
		errors.Is(err, domain.ErrInvalidAnomalyType),
		errors.Is(err, domain.ErrInvalidFreezeKind),
		errors.Is(err, domain.ErrCabinNotFrozen),
		errors.Is(err, domain.ErrEmptyOperatorID),
		errors.Is(err, domain.ErrEmptyReporter):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// --- Endpoints ---

func (h *Handler) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type registerCabinReq struct {
	ID   string `json:"id"`
	Zone string `json:"zone"`
}

func (h *Handler) registerCabin(w http.ResponseWriter, r *http.Request) {
	var req registerCabinReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := h.svc.RegisterCabin(req.ID, req.Zone)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, app.CabinInfo{
		ID:   c.ID(),
		Zone: c.Zone(),
	})
}

func (h *Handler) listCabins(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.ListCabins())
}

func (h *Handler) getCabin(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	info, err := h.svc.GetCabinInfo(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type permissionReq struct {
	OperatorID string `json:"operator_id"`
}

func (h *Handler) acquirePermission(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req permissionReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Allow up to 30 seconds for the queue to drain.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := h.svc.AcquirePermission(ctx, id, req.OperatorID); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusRequestTimeout, "permission acquisition timed out")
			return
		}
		writeError(w, statusForError(err), err.Error())
		return
	}
	info, _ := h.svc.GetCabinInfo(id)
	writeJSON(w, http.StatusOK, info)
}

func (h *Handler) releasePermission(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	opID := r.URL.Query().Get("operator_id")
	if opID == "" {
		writeError(w, http.StatusBadRequest, "operator_id query parameter required")
		return
	}
	if err := h.svc.ReleasePermission(id, opID); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "released"})
}

type freezeReq struct {
	Reason string `json:"reason"` // "black_start" or "grid_parallel"
}

func (h *Handler) freezeCabin(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req freezeReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var kind domain.FreezeKind
	switch strings.ToLower(req.Reason) {
	case "black_start":
		kind = domain.FreezeBlackStart
	case "grid_parallel":
		kind = domain.FreezeGridParallel
	default:
		writeError(w, http.StatusBadRequest, `reason must be "black_start" or "grid_parallel"`)
		return
	}
	if err := h.svc.FreezeCabin(id, kind); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	info, _ := h.svc.GetCabinInfo(id)
	writeJSON(w, http.StatusOK, info)
}

func (h *Handler) unfreezeCabin(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	if err := h.svc.UnfreezeCabin(id); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	info, _ := h.svc.GetCabinInfo(id)
	writeJSON(w, http.StatusOK, info)
}

type assignInspectionReq struct {
	CabinID     string `json:"cabin_id"`
	Zone        string `json:"zone"`
	InspectorID string `json:"inspector_id"`
}

func (h *Handler) assignInspection(w http.ResponseWriter, r *http.Request) {
	var req assignInspectionReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	task, err := h.svc.AssignInspection(req.CabinID, req.Zone, req.InspectorID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (h *Handler) listInspections(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.ListInspections())
}

type startInspectionReq struct {
	OperatorID string `json:"operator_id"`
}

func (h *Handler) startInspection(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req startInspectionReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.StartInspection(id, req.OperatorID); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	task, _ := h.svc.GetInspection(id)
	writeJSON(w, http.StatusOK, task)
}

type fillInspectionReq struct {
	Temperature float64 `json:"temperature"`
	Voltage     float64 `json:"voltage"`
	Insulation  float64 `json:"insulation"`
	Notes       string  `json:"notes"`
}

func (h *Handler) fillInspection(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req fillInspectionReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	results := domain.InspectionResults{
		Temperature: req.Temperature,
		Voltage:     req.Voltage,
		Insulation:  req.Insulation,
		Notes:       req.Notes,
	}
	if err := h.svc.FillInspection(id, results); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	task, _ := h.svc.GetInspection(id)
	writeJSON(w, http.StatusOK, task)
}

type reportAnomalyReq struct {
	CabinID      string `json:"cabin_id"`
	InspectionID string `json:"inspection_id"`
	ReporterID   string `json:"reporter_id"`
	Type         string `json:"type"`
	Description  string `json:"description"`
	HighRisk     bool   `json:"high_risk"`
}

func (h *Handler) reportAnomaly(w http.ResponseWriter, r *http.Request) {
	var req reportAnomalyReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, err := h.svc.ReportAnomaly(req.CabinID, req.InspectionID, req.ReporterID,
		req.Type, req.Description, req.HighRisk)
	if err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (h *Handler) listAnomalies(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.ListAnomalies())
}

type confirmAnomalyReq struct {
	ConfirmerID string `json:"confirmer_id"`
	Level       string `json:"level"` // low, medium, high
}

func (h *Handler) confirmAnomaly(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req confirmAnomalyReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var level domain.AnomalyLevel
	switch strings.ToLower(req.Level) {
	case "low":
		level = domain.AnomalyLevelLow
	case "medium":
		level = domain.AnomalyLevelMedium
	case "high":
		level = domain.AnomalyLevelHigh
	default:
		writeError(w, http.StatusBadRequest, `level must be "low", "medium", or "high"`)
		return
	}
	if err := h.svc.ConfirmAnomaly(id, req.ConfirmerID, level); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	a, _ := h.svc.GetAnomaly(id)
	writeJSON(w, http.StatusOK, a)
}

type dispatchRepairReq struct {
	AnomalyID string `json:"anomaly_id"`
}

func (h *Handler) dispatchRepair(w http.ResponseWriter, r *http.Request) {
	var req dispatchRepairReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rp, err := h.svc.DispatchRepair(req.AnomalyID)
	if err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rp)
}

func (h *Handler) listRepairs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.ListRepairs())
}

type acceptRepairReq struct {
	EngineerID string `json:"engineer_id"`
}

func (h *Handler) acceptRepair(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req acceptRepairReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.AcceptRepair(id, req.EngineerID); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	rp, _ := h.svc.GetRepair(id)
	writeJSON(w, http.StatusOK, rp)
}

type completeRepairReq struct {
	Photos       []string `json:"photos"`
	DisposalNote string   `json:"disposal_note"`
}

func (h *Handler) completeRepair(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req completeRepairReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.CompleteRepair(id, req.Photos, req.DisposalNote); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	rp, _ := h.svc.GetRepair(id)
	writeJSON(w, http.StatusOK, rp)
}

type reviewRepairReq struct {
	ReviewerID string `json:"reviewer_id"`
	Passed     bool   `json:"passed"`
}

func (h *Handler) reviewRepair(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var req reviewRepairReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.ReviewRepair(id, req.ReviewerID, req.Passed); err != nil {
		writeError(w, statusForError(err), err.Error())
		return
	}
	rp, _ := h.svc.GetRepair(id)
	writeJSON(w, http.StatusOK, rp)
}

func (h *Handler) listNotifications(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.notifier.AllMessages())
}

func (h *Handler) recoverNotifications(w http.ResponseWriter, r *http.Request) {
	n := h.notifier.RecoverPending(r.Context())
	writeJSON(w, http.StatusOK, map[string]int{"recovered": n})
}
