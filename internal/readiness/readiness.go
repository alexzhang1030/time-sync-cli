package readiness

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

const (
	// SchemaVersion identifies the readiness event envelope.
	SchemaVersion = "1.1"

	DefaultInterval  = time.Second
	DefaultStableFor = 5 * time.Second
)

// EventType identifies a readiness stream event.
type EventType string

const (
	EventSnapshot EventType = "snapshot"
	EventReady    EventType = "ready"
	EventLost     EventType = "lost"
)

// Collector returns the current role-aware time synchronization status.
type Collector func() (*status.Report, error)

// Snapshot is the shared machine contract for CLI waits and HTTP readiness.
type Snapshot struct {
	SchemaVersion string             `json:"schema_version"`
	ObservedAt    time.Time          `json:"observed_at"`
	Ready         bool               `json:"ready"`
	Health        status.HealthState `json:"health"`
	StableFor     string             `json:"stable_for"`
	Status        *status.Report     `json:"status,omitempty"`
	Error         string             `json:"error,omitempty"`
}

// Event records an initial snapshot or a readiness state transition.
type Event struct {
	Type           EventType          `json:"type"`
	BootID         string             `json:"boot_id"`
	PreviousHealth status.HealthState `json:"previous_health"`
	Reason         string             `json:"reason"`
	Snapshot
}

// Options controls status polling and readiness stabilization.
type Options struct {
	Interval  time.Duration
	StableFor time.Duration
}

// Tracker turns status observations into stable ready/lost transitions.
type Tracker struct {
	stableFor   time.Duration
	readySince  time.Time
	ready       bool
	initialized bool
	lastHealth  status.HealthState
}

// NewTracker creates a readiness state tracker.
func NewTracker(stableFor time.Duration) (*Tracker, error) {
	if stableFor < 0 {
		return nil, fmt.Errorf("stable duration must be zero or greater")
	}
	return &Tracker{stableFor: stableFor}, nil
}

// Observe evaluates one status sample and returns any resulting transition.
func (t *Tracker) Observe(observedAt time.Time, report *status.Report, collectErr error) (Snapshot, *Event) {
	wasInitialized := t.initialized
	wasReady := t.ready
	previousHealth := t.lastHealth
	if !wasInitialized {
		previousHealth = status.HealthUnknown
	}
	t.initialized = true

	rawReady := collectErr == nil && report != nil && report.Health.Overall == status.HealthHealthy
	if rawReady {
		if t.readySince.IsZero() {
			t.readySince = observedAt
		}
		t.ready = observedAt.Sub(t.readySince) >= t.stableFor
	} else {
		t.readySince = time.Time{}
		t.ready = false
	}

	snapshot := Snapshot{
		SchemaVersion: SchemaVersion,
		ObservedAt:    observedAt,
		Ready:         t.ready,
		Health:        status.HealthUnknown,
		StableFor:     t.stableFor.String(),
		Status:        report,
	}
	if report != nil {
		snapshot.Health = report.Health.Overall
	}
	if collectErr != nil {
		snapshot.Error = collectErr.Error()
	} else if report == nil {
		snapshot.Error = "status collector returned an empty report"
	}
	t.lastHealth = snapshot.Health

	eventType := EventType("")
	reason := ""
	switch {
	case !wasInitialized:
		eventType = EventSnapshot
		reason = "initial_observation"
	case !wasReady && t.ready:
		eventType = EventReady
		reason = "stable_window_satisfied"
	case wasReady && !t.ready:
		eventType = EventLost
		switch {
		case collectErr != nil:
			reason = "collection_failed"
		case report == nil:
			reason = "status_unavailable"
		default:
			reason = "health_" + string(snapshot.Health)
		}
	}
	if eventType == "" {
		return snapshot, nil
	}
	return snapshot, &Event{
		Type:           eventType,
		PreviousHealth: previousHealth,
		Reason:         reason,
		Snapshot:       snapshot,
	}
}

// Wait blocks until overall time synchronization health remains ready for the
// configured stable duration or the context ends.
func Wait(ctx context.Context, collect Collector, options Options) (Snapshot, error) {
	if collect == nil {
		return Snapshot{}, errors.New("status collector is required")
	}
	if options.Interval <= 0 {
		return Snapshot{}, errors.New("poll interval must be greater than zero")
	}
	tracker, err := NewTracker(options.StableFor)
	if err != nil {
		return Snapshot{}, err
	}

	var last Snapshot
	for {
		select {
		case <-ctx.Done():
			return last, &WaitError{Cause: ctx.Err(), Last: last}
		default:
		}

		report, collectErr := collect()
		last, _ = tracker.Observe(time.Now(), report, collectErr)
		if last.Ready {
			return last, nil
		}

		timer := time.NewTimer(options.Interval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return last, &WaitError{Cause: ctx.Err(), Last: last}
		case <-timer.C:
		}
	}
}

// WaitError preserves the last readiness observation when a wait ends.
type WaitError struct {
	Cause error
	Last  Snapshot
}

func (e *WaitError) Error() string {
	if e.Last.Error != "" {
		return fmt.Sprintf("%v; last status error: %s", e.Cause, e.Last.Error)
	}
	if e.Last.SchemaVersion != "" {
		return fmt.Sprintf("%v; last overall health: %s", e.Cause, e.Last.Health)
	}
	return e.Cause.Error()
}

func (e *WaitError) Unwrap() error {
	return e.Cause
}
