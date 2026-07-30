package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

const (
	statusPath    = "/v1/status"
	readinessPath = "/v1/readiness"
	eventsPath    = "/v1/events"
	metricsPath   = "/metrics"

	DefaultHeartbeat       = 15 * time.Second
	DefaultMaxEventClients = 32
	DefaultReplayCapacity  = 256
)

// Options controls status observation for the HTTP interface.
type Options struct {
	PollInterval    time.Duration
	StableFor       time.Duration
	Heartbeat       time.Duration
	MaxEventClients int
	ReplayCapacity  int
	BootID          string
	Logger          *slog.Logger
	Control         ControlService
	ControlToken    []byte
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
	bootID    string
	history   []publishedEvent

	collectionErrors uint64
	lastTransition   time.Time

	nextSubscriberID uint64
	subscribers      map[uint64]*eventSubscriber
	logger           *slog.Logger
	control          ControlService
	controlTokenHash [sha256.Size]byte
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
	if options.ReplayCapacity == 0 {
		options.ReplayCapacity = DefaultReplayCapacity
	}
	if options.ReplayCapacity < 0 {
		return nil, errors.New("event replay capacity must be greater than zero")
	}
	if (options.Control == nil) != (len(options.ControlToken) == 0) {
		return nil, errors.New("control service and token must be configured together")
	}
	if options.Control != nil && len(options.ControlToken) < 32 {
		return nil, errors.New("control token must contain at least 32 bytes")
	}
	controlToken := options.ControlToken
	options.ControlToken = nil
	bootID, err := resolveBootID(options.BootID)
	if err != nil {
		return nil, err
	}
	tracker, err := readiness.NewTracker(options.StableFor)
	if err != nil {
		return nil, err
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	server := &Server{
		collect:     collect,
		options:     options,
		tracker:     tracker,
		bootID:      bootID,
		subscribers: make(map[uint64]*eventSubscriber),
		logger:      logger,
		control:     options.Control,
	}
	if options.Control != nil {
		server.controlTokenHash = sha256.Sum256(controlToken)
	}
	return server, nil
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
	mux.HandleFunc(metricsPath, s.handleMetrics)
	if s.control != nil {
		mux.HandleFunc(controlJobsPath, s.handleControlJobs)
		mux.HandleFunc(controlJobPathPrefix, s.handleControlJobs)
	}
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

	var published *publishedEvent
	s.mu.Lock()
	s.latest = snapshot
	s.observed = true
	if collectErr != nil {
		s.collectionErrors++
	}
	if event != nil {
		s.sequence++
		event.BootID = s.bootID
		event.Snapshot = publicSnapshot(event.Snapshot)
		next := publishedEvent{
			ID:       formatEventID(s.bootID, s.sequence),
			Sequence: s.sequence,
			Event:    *event,
		}
		s.lastTransition = observedAt
		s.appendHistoryLocked(next)
		s.broadcastLocked(next)
		published = &next
	}
	s.mu.Unlock()
	if published != nil {
		s.logTransition(*published)
	}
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

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if !allowGET(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.prometheusMetrics())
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

	initial, events, unsubscribe, ok := s.subscribe(r.Header.Get("Last-Event-ID"))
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
	for _, event := range initial {
		if err := writeSSE(w, event); err != nil {
			return
		}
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
	ID       string
	Sequence uint64
	Event    readiness.Event
}

type eventSubscriber struct {
	events chan publishedEvent
	closed bool
}

func (s *Server) subscribe(lastEventID string) ([]publishedEvent, <-chan publishedEvent, func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.observed || len(s.subscribers) >= s.options.MaxEventClients {
		return nil, nil, func() {}, false
	}

	s.nextSubscriberID++
	subscriberID := s.nextSubscriberID
	subscriber := &eventSubscriber{events: make(chan publishedEvent, 8)}
	s.subscribers[subscriberID] = subscriber
	initial := s.replayLocked(lastEventID)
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

func (s *Server) replayLocked(lastEventID string) []publishedEvent {
	lastEventID = strings.TrimSpace(lastEventID)
	if lastEventID == "" {
		return []publishedEvent{s.snapshotEventLocked("connection_snapshot", true)}
	}

	bootID, sequence, ok := parseEventID(lastEventID)
	if !ok {
		return []publishedEvent{s.snapshotEventLocked("invalid_last_event_id", true)}
	}
	if bootID != s.bootID {
		return []publishedEvent{s.snapshotEventLocked("boot_changed", true)}
	}
	if sequence > s.sequence {
		return []publishedEvent{s.snapshotEventLocked("replay_reset", true)}
	}
	if len(s.history) > 0 && sequence+1 < s.history[0].Sequence {
		return []publishedEvent{s.snapshotEventLocked("replay_reset", true)}
	}

	replay := make([]publishedEvent, 0, len(s.history)+1)
	for _, event := range s.history {
		if event.Sequence > sequence {
			replay = append(replay, event)
		}
	}
	replay = append(replay, s.snapshotEventLocked("reconnect_snapshot", false))
	return replay
}

func (s *Server) snapshotEventLocked(reason string, includeCursor bool) publishedEvent {
	event := publishedEvent{
		Sequence: s.sequence,
		Event: readiness.Event{
			Type:           readiness.EventSnapshot,
			BootID:         s.bootID,
			PreviousHealth: s.latest.Health,
			Reason:         reason,
			Snapshot:       publicSnapshot(s.latest),
		},
	}
	if includeCursor {
		event.ID = formatEventID(s.bootID, s.sequence)
	}
	return event
}

func (s *Server) appendHistoryLocked(event publishedEvent) {
	s.history = append(s.history, event)
	overflow := len(s.history) - s.options.ReplayCapacity
	if overflow <= 0 {
		return
	}
	copy(s.history, s.history[overflow:])
	s.history = s.history[:s.options.ReplayCapacity]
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

func (s *Server) logTransition(event publishedEvent) {
	s.logger.Info(
		"time synchronization readiness transition",
		"event_id", event.ID,
		"boot_id", event.Event.BootID,
		"event_type", event.Event.Type,
		"health", event.Event.Health,
		"previous_health", event.Event.PreviousHealth,
		"ready", event.Event.Ready,
		"reason", event.Event.Reason,
		"observed_at", event.Event.ObservedAt,
	)
}

func (s *Server) prometheusMetrics() []byte {
	s.mu.RLock()
	snapshot := s.latest
	observed := s.observed
	collectionErrors := s.collectionErrors
	lastTransition := s.lastTransition
	eventClients := len(s.subscribers)
	s.mu.RUnlock()

	health := snapshot.Health
	if !observed {
		health = status.HealthUnknown
	}
	ready := 0
	if observed && snapshot.Ready {
		ready = 1
	}

	var body bytes.Buffer
	fmt.Fprintln(&body, "# HELP timesync_ready Whether stable time synchronization readiness is satisfied.")
	fmt.Fprintln(&body, "# TYPE timesync_ready gauge")
	fmt.Fprintf(&body, "timesync_ready %d\n", ready)
	fmt.Fprintln(&body, "# HELP timesync_health_state One-hot representation of overall time synchronization health.")
	fmt.Fprintln(&body, "# TYPE timesync_health_state gauge")
	for _, state := range allHealthStates {
		value := 0
		if health == state {
			value = 1
		}
		fmt.Fprintf(&body, "timesync_health_state{state=%q} %d\n", state, value)
	}
	if source, offset, ok := statusOffsetSeconds(snapshot.Status); ok {
		fmt.Fprintln(&body, "# HELP timesync_offset_seconds Best available signed clock offset in seconds.")
		fmt.Fprintln(&body, "# TYPE timesync_offset_seconds gauge")
		fmt.Fprintf(
			&body,
			"timesync_offset_seconds{source=%q} %s\n",
			source,
			strconv.FormatFloat(offset, 'g', -1, 64),
		)
	}
	fmt.Fprintln(&body, "# HELP timesync_last_transition_timestamp_seconds Unix timestamp of the last readiness transition.")
	fmt.Fprintln(&body, "# TYPE timesync_last_transition_timestamp_seconds gauge")
	transitionTimestamp := float64(0)
	if !lastTransition.IsZero() {
		transitionTimestamp = float64(lastTransition.UnixNano()) / float64(time.Second)
	}
	fmt.Fprintf(
		&body,
		"timesync_last_transition_timestamp_seconds %s\n",
		strconv.FormatFloat(transitionTimestamp, 'f', -1, 64),
	)
	fmt.Fprintln(&body, "# HELP timesync_status_collection_errors_total Total failed status collections.")
	fmt.Fprintln(&body, "# TYPE timesync_status_collection_errors_total counter")
	fmt.Fprintf(&body, "timesync_status_collection_errors_total %d\n", collectionErrors)
	fmt.Fprintln(&body, "# HELP timesync_sse_clients Current connected readiness event clients.")
	fmt.Fprintln(&body, "# TYPE timesync_sse_clients gauge")
	fmt.Fprintf(&body, "timesync_sse_clients %d\n", eventClients)
	return body.Bytes()
}

var allHealthStates = []status.HealthState{
	status.HealthHealthy,
	status.HealthDegraded,
	status.HealthUnhealthy,
	status.HealthUnknown,
	status.HealthDisabled,
	status.HealthInactive,
	status.HealthNotApplicable,
	status.HealthUnmanaged,
}

func statusOffsetSeconds(report *status.Report) (string, float64, bool) {
	if report == nil {
		return "", 0, false
	}
	if report.Clock.PHCResidualNS != nil {
		return "phc_residual", float64(*report.Clock.PHCResidualNS) / float64(time.Second), true
	}
	for _, value := range []string{report.PTP.MasterOffset, report.PTP.OffsetFromMaster} {
		if offset, ok := finiteFloat(value); ok {
			return "ptp", offset / float64(time.Second), true
		}
	}
	if offset, ok := finiteFloat(report.Chrony.Offset); ok {
		return "chrony", offset, true
	}
	return "", 0, false
}

func finiteFloat(value string) (float64, bool) {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
		return 0, false
	}
	return parsed, true
}

func writeSSE(w http.ResponseWriter, event publishedEvent) error {
	data, err := json.Marshal(event.Event)
	if err != nil {
		return err
	}
	if event.ID != "" {
		if _, err = fmt.Fprintf(w, "id: %s\n", event.ID); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Event.Type, data)
	return err
}

func formatEventID(bootID string, sequence uint64) string {
	return bootID + ":" + strconv.FormatUint(sequence, 10)
}

func parseEventID(value string) (string, uint64, bool) {
	if len(value) > 256 || strings.ContainsAny(value, "\r\n") {
		return "", 0, false
	}
	separator := strings.LastIndexByte(value, ':')
	if separator <= 0 || separator == len(value)-1 {
		return "", 0, false
	}
	sequence, err := strconv.ParseUint(value[separator+1:], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return value[:separator], sequence, true
}

func resolveBootID(configured string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured != "" {
		if !validBootID(configured) {
			return "", errors.New("boot ID must contain only letters, numbers, dots, underscores, or hyphens")
		}
		return configured, nil
	}
	hostBootID := ""
	if data, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		if value := strings.TrimSpace(string(data)); validBootID(value) {
			hostBootID = value
		}
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err == nil {
		instanceID := fmt.Sprintf("%x", random)
		if hostBootID != "" {
			return hostBootID + "." + instanceID, nil
		}
		return "process-" + instanceID, nil
	}
	instanceID := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	if hostBootID != "" {
		return hostBootID + "." + instanceID, nil
	}
	return "process-" + instanceID, nil
}

func validBootID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char >= '0' && char <= '9':
		case char == '.', char == '_', char == '-':
		default:
			return false
		}
	}
	return true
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
