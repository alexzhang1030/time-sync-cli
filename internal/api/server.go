package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

const (
	statusPath    = "/v1/status"
	readinessPath = "/v1/readiness"
	eventsPath    = "/v1/events"

	DefaultHeartbeat       = 15 * time.Second
	DefaultMaxEventClients = 32
)

// Options controls status observation for the HTTP interface.
type Options struct {
	PollInterval    time.Duration
	StableFor       time.Duration
	Heartbeat       time.Duration
	MaxEventClients int
}

// Server exposes cached, read-only time synchronization state over HTTP.
type Server struct {
	collect readiness.Collector
	options Options
	tracker *readiness.Tracker

	startOnce sync.Once
	mu        sync.RWMutex
	latest    readiness.Snapshot
	observed  bool
	sequence  uint64

	nextSubscriberID uint64
	subscribers      map[uint64]*eventSubscriber
}

// New creates a read-only time synchronization HTTP server.
func New(collect readiness.Collector, options Options) (*Server, error) {
	if collect == nil {
		return nil, errors.New("status collector is required")
	}
	if options.PollInterval <= 0 {
		return nil, errors.New("poll interval must be greater than zero")
	}
	if options.Heartbeat == 0 {
		options.Heartbeat = DefaultHeartbeat
	}
	if options.Heartbeat < 0 {
		return nil, errors.New("event heartbeat must be greater than zero")
	}
	if options.MaxEventClients == 0 {
		options.MaxEventClients = DefaultMaxEventClients
	}
	if options.MaxEventClients < 0 {
		return nil, errors.New("maximum event clients must be greater than zero")
	}
	tracker, err := readiness.NewTracker(options.StableFor)
	if err != nil {
		return nil, err
	}
	return &Server{
		collect:     collect,
		options:     options,
		tracker:     tracker,
		subscribers: make(map[uint64]*eventSubscriber),
	}, nil
}

// Start performs an initial observation and keeps the cached state fresh until
// the context ends.
func (s *Server) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		s.observe()
		go s.observeLoop(ctx)
	})
}

// Handler returns the versioned read-only HTTP interface.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(statusPath, s.handleStatus)
	mux.HandleFunc(readinessPath, s.handleReadiness)
	mux.HandleFunc(eventsPath, s.handleEvents)
	return securityHeaders(mux)
}

func (s *Server) observeLoop(ctx context.Context) {
	ticker := time.NewTicker(s.options.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.observe()
		}
	}
}

func (s *Server) observe() {
	report, err := s.collect()
	s.recordObservation(time.Now(), report, err)
}

func (s *Server) observeAt(observedAt time.Time) {
	report, err := s.collect()
	s.recordObservation(observedAt, report, err)
}

func (s *Server) recordObservation(observedAt time.Time, report *status.Report, collectErr error) {
	snapshot, event := s.tracker.Observe(observedAt, report, collectErr)

	s.mu.Lock()
	s.latest = snapshot
	s.observed = true
	s.sequence++
	if event != nil {
		s.broadcastLocked(publishedEvent{ID: s.sequence, Event: *event})
	}
	s.mu.Unlock()
}

func (s *Server) snapshot() (readiness.Snapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.latest, s.observed
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !allowGET(w, r) {
		return
	}
	snapshot, observed := s.snapshot()
	if !observed || snapshot.Status == nil || snapshot.Error != "" {
		writeAPIError(w, http.StatusServiceUnavailable, "STATUS_UNAVAILABLE", "time synchronization status is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, snapshot.Status)
}

func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	if !allowGET(w, r) {
		return
	}
	snapshot, observed := s.snapshot()
	if !observed {
		writeAPIError(w, http.StatusServiceUnavailable, "READINESS_STARTING", "time synchronization readiness is starting")
		return
	}
	snapshot = publicSnapshot(snapshot)
	code := http.StatusServiceUnavailable
	if snapshot.Ready {
		code = http.StatusOK
	}
	writeJSON(w, code, snapshot)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if !allowGET(w, r) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "STREAM_UNAVAILABLE", "event streaming is unavailable")
		return
	}

	initial, events, unsubscribe, ok := s.subscribe()
	if !ok {
		writeAPIError(w, http.StatusServiceUnavailable, "EVENT_CAPACITY_REACHED", "event client capacity is reached")
		return
	}
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, "retry: 1000\n"); err != nil {
		return
	}
	if err := writeSSE(w, initial); err != nil {
		return
	}
	flusher.Flush()

	heartbeat := time.NewTicker(s.options.Heartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case event, open := <-events:
			if !open {
				return
			}
			if err := writeSSE(w, event); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

type publishedEvent struct {
	ID    uint64
	Event readiness.Event
}

type eventSubscriber struct {
	events chan publishedEvent
	closed bool
}

func (s *Server) subscribe() (publishedEvent, <-chan publishedEvent, func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.observed || len(s.subscribers) >= s.options.MaxEventClients {
		return publishedEvent{}, nil, func() {}, false
	}

	s.nextSubscriberID++
	subscriberID := s.nextSubscriberID
	subscriber := &eventSubscriber{events: make(chan publishedEvent, 8)}
	s.subscribers[subscriberID] = subscriber
	initial := publishedEvent{
		ID: s.sequence,
		Event: readiness.Event{
			Type:     readiness.EventSnapshot,
			Snapshot: publicSnapshot(s.latest),
		},
	}
	unsubscribe := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if current, exists := s.subscribers[subscriberID]; exists {
			delete(s.subscribers, subscriberID)
			if !current.closed {
				current.closed = true
				close(current.events)
			}
		}
	}
	return initial, subscriber.events, unsubscribe, true
}

func (s *Server) broadcastLocked(event publishedEvent) {
	event.Event.Snapshot = publicSnapshot(event.Event.Snapshot)
	for _, subscriber := range s.subscribers {
		if subscriber.closed {
			continue
		}
		select {
		case subscriber.events <- event:
		default:
			subscriber.closed = true
			close(subscriber.events)
		}
	}
}

func writeSSE(w http.ResponseWriter, event publishedEvent) error {
	data, err := json.Marshal(event.Event)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(
		w,
		"id: %s\nevent: %s\ndata: %s\n\n",
		strconv.FormatUint(event.ID, 10),
		event.Event.Type,
		data,
	)
	return err
}

func publicSnapshot(snapshot readiness.Snapshot) readiness.Snapshot {
	if snapshot.Error != "" {
		snapshot.Error = "status collection failed"
	}
	return snapshot
}

func allowGET(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet {
		return true
	}
	w.Header().Set("Allow", http.MethodGet)
	writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "this endpoint accepts GET requests")
	return false
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeAPIError(w http.ResponseWriter, statusCode int, code, message string) {
	body := apiError{}
	body.Error.Code = code
	body.Error.Message = message
	writeJSON(w, statusCode, body)
}

func writeJSON(w http.ResponseWriter, statusCode int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(value)
}
