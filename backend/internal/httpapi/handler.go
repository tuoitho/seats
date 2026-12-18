// Package httpapi exposes the service over JSON HTTP and serves the SPA.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"seats/internal/service"
)

const maxBodyBytes = 64 << 10

type Pinger interface {
	Ping(ctx context.Context) error
}

type Server struct {
	svc    *service.Service
	db     Pinger
	logger *slog.Logger
}

// NewHandler builds the full HTTP handler. When staticDir is non-empty, the
// built React app is served from it with an index.html fallback for client
// side routes.
func NewHandler(svc *service.Service, db Pinger, logger *slog.Logger, staticDir string) http.Handler {
	s := &Server{svc: svc, db: db, logger: logger}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/events", s.listEvents)
	mux.HandleFunc("POST /api/events", s.createEvent)
	mux.HandleFunc("GET /api/events/{id}", s.getEvent)
	mux.HandleFunc("POST /api/events/{id}/registrations", s.register)
	mux.HandleFunc("GET /api/cancellations/{token}", s.previewCancellation)
	mux.HandleFunc("POST /api/cancellations/{token}", s.cancel)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "Not found.", nil)
	})
	if staticDir != "" {
		mux.Handle("/", spaHandler(staticDir))
	}
	return securityHeaders(mux)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "db_unavailable", "Database unavailable.", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.svc.ListEvents(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

type createEventRequest struct {
	Title    string `json:"title"`
	StartsAt string `json:"starts_at"`
	Capacity int    `json:"capacity"`
}

func (s *Server) createEvent(w http.ResponseWriter, r *http.Request) {
	var req createEventRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var startsAt time.Time
	if req.StartsAt != "" {
		t, err := time.Parse(time.RFC3339, req.StartsAt)
		if err != nil {
			s.fail(w, r, &service.ValidationError{Fields: map[string]string{"starts_at": "Must be an RFC 3339 timestamp."}})
			return
		}
		startsAt = t
	}
	event, err := s.svc.CreateEvent(r.Context(), service.CreateEventInput{
		Title: req.Title, StartsAt: startsAt, Capacity: req.Capacity,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) getEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := eventID(w, r)
	if !ok {
		return
	}
	detail, err := s.svc.GetEventDetail(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

type registerRequest struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type registerResponse struct {
	service.RegistrationResult
	CancelPath string `json:"cancel_path"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	id, ok := eventID(w, r)
	if !ok {
		return
	}
	var req registerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := s.svc.Register(r.Context(), id, req.Name, req.Email)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, registerResponse{RegistrationResult: res, CancelPath: "/cancel/" + res.CancelToken})
}

func (s *Server) previewCancellation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	preview, err := s.svc.PreviewCancellation(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	res, err := s.svc.Cancel(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// eventID parses the path id; malformed ids are reported as 404 because they
// can never match an event.
func eventID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Event not found.", nil)
		return uuid.Nil, false
	}
	return id, true
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve *service.ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, "validation_failed", "Some fields are invalid.", ve.Fields)
	case errors.Is(err, service.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Not found.", nil)
	case errors.Is(err, service.ErrAlreadyRegistered):
		writeError(w, http.StatusConflict, "already_registered", "This email is already signed up for this event.", nil)
	case errors.Is(err, service.ErrAlreadyCancelled):
		writeError(w, http.StatusConflict, "already_cancelled", "This registration has already been cancelled.", nil)
	case errors.Is(err, service.ErrEventStarted):
		writeError(w, http.StatusConflict, "event_started", "This event has already started, so signups are closed.", nil)
	default:
		s.logger.Error("request failed", "method", r.Method, "path", redactPath(r.URL.Path), "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Please try again.", nil)
	}
}

// redactPath keeps cancel tokens out of logs.
func redactPath(p string) string {
	if strings.HasPrefix(p, "/api/cancellations/") {
		return "/api/cancellations/[redacted]"
	}
	return p
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Request body must be a valid JSON object.", nil)
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "Request body must contain a single JSON object.", nil)
		return false
	}
	return true
}

type errorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func writeError(w http.ResponseWriter, status int, code, msg string, fields map[string]string) {
	writeJSON(w, status, map[string]errorBody{"error": {Code: code, Message: msg, Fields: fields}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		// Cancel links carry a secret token in the URL; never leak it via Referer.
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func spaHandler(dir string) http.Handler {
	fsys := os.DirFS(dir)
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" {
			if info, err := fs.Stat(fsys, name); err == nil && !info.IsDir() {
				files.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, fsys, "index.html")
	})
}
