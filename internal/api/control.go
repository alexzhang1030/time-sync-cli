package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/alexzhang1030/time-sync-cli/internal/control"
)

const (
	controlJobsPath       = "/v1/control/jobs"
	controlJobPathPrefix  = "/v1/control/jobs/"
	maxControlRequestBody = 16 << 10
)

// ControlService is the durable job surface consumed by the HTTP adapter.
type ControlService interface {
	Create(context.Context, string, control.Request) (control.Job, bool, error)
	Get(string) (control.Job, bool)
}

func (s *Server) handleControlJobs(w http.ResponseWriter, r *http.Request) {
	if !s.authenticateControl(w, r) {
		return
	}
	if r.URL.Path == controlJobsPath {
		s.handleCreateControlJob(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, controlJobPathPrefix) {
		s.handleGetControlJob(w, r)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) handleCreateControlJob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "this endpoint accepts POST requests")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "CONTENT_TYPE_REQUIRED", "Content-Type must be application/json")
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if err := control.ValidateIdempotencyKey(idempotencyKey); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", err.Error())
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxControlRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request control.Request
	if err := decoder.Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "request body exceeds 16 KiB")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "request body must be one valid control job object")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "request body exceeds 16 KiB")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "request body must contain one JSON object")
		return
	}
	if err := control.ValidateRequest(request); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	job, replayed, err := s.control.Create(r.Context(), idempotencyKey, request)
	if err != nil {
		s.writeControlError(w, err)
		return
	}
	w.Header().Set("Location", controlJobPathPrefix+job.ID)
	statusCode := http.StatusAccepted
	if replayed {
		statusCode = http.StatusOK
	}
	writeJSON(w, statusCode, struct {
		Job      control.Job `json:"job"`
		Replayed bool        `json:"replayed"`
	}{
		Job:      job,
		Replayed: replayed,
	})
}

func (s *Server) handleGetControlJob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "this endpoint accepts GET requests")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, controlJobPathPrefix)
	if !validControlJobID(id) {
		writeAPIError(w, http.StatusNotFound, "JOB_NOT_FOUND", "control job was not found")
		return
	}
	job, exists := s.control.Get(id)
	if !exists {
		writeAPIError(w, http.StatusNotFound, "JOB_NOT_FOUND", "control job was not found")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) authenticateControl(w http.ResponseWriter, r *http.Request) bool {
	values := r.Header.Values("Authorization")
	authorized := false
	if len(values) == 1 && strings.HasPrefix(values[0], "Bearer ") {
		candidate := strings.TrimPrefix(values[0], "Bearer ")
		candidateHash := sha256.Sum256([]byte(candidate))
		authorized = subtle.ConstantTimeCompare(candidateHash[:], s.controlTokenHash[:]) == 1
	}
	if authorized {
		return true
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="timesync-control"`)
	writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "valid bearer authentication is required")
	return false
}

func (s *Server) writeControlError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, control.ErrIdempotencyConflict):
		writeAPIError(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", err.Error())
	case errors.Is(err, control.ErrQueueFull), errors.Is(err, control.ErrJobCapacity):
		writeAPIError(w, http.StatusServiceUnavailable, "CONTROL_CAPACITY_REACHED", err.Error())
	default:
		s.logger.Error("control job request failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "CONTROL_UNAVAILABLE", "control job service is unavailable")
	}
}

func validControlJobID(value string) bool {
	if len(value) < 8 || len(value) > 64 || strings.Contains(value, "/") {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char >= '0' && char <= '9':
		case char == '-':
		default:
			return false
		}
	}
	return true
}
