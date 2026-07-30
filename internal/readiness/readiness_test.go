package readiness

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

func TestTrackerEmitsReadyAfterStableWindow(t *testing.T) {
	tracker, err := NewTracker(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(1_700_000_000, 0)
	report := healthyReport()

	first, event := tracker.Observe(start, report, nil)
	if first.Ready || event == nil || event.Type != EventSnapshot {
		t.Fatalf("first observation = %+v, event = %+v", first, event)
	}
	if event.PreviousHealth != status.HealthUnknown || event.Reason != "initial_observation" {
		t.Fatalf("initial event metadata = %+v", event)
	}

	pending, event := tracker.Observe(start.Add(4*time.Second), report, nil)
	if pending.Ready || event != nil {
		t.Fatalf("pending observation = %+v, event = %+v", pending, event)
	}

	ready, event := tracker.Observe(start.Add(5*time.Second), report, nil)
	if !ready.Ready || event == nil || event.Type != EventReady {
		t.Fatalf("ready observation = %+v, event = %+v", ready, event)
	}
	if event.PreviousHealth != status.HealthHealthy || event.Reason != "stable_window_satisfied" {
		t.Fatalf("ready event metadata = %+v", event)
	}
}

func TestTrackerEmitsLostImmediately(t *testing.T) {
	tracker, err := NewTracker(0)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(1_700_000_000, 0)

	ready, event := tracker.Observe(start, healthyReport(), nil)
	if !ready.Ready || event == nil || event.Type != EventSnapshot {
		t.Fatalf("initial ready observation = %+v, event = %+v", ready, event)
	}

	report := healthyReport()
	report.Health.Overall = status.HealthDegraded
	lost, event := tracker.Observe(start.Add(time.Second), report, nil)
	if lost.Ready || event == nil || event.Type != EventLost {
		t.Fatalf("lost observation = %+v, event = %+v", lost, event)
	}
	if event.PreviousHealth != status.HealthHealthy || event.Reason != "health_degraded" {
		t.Fatalf("lost event metadata = %+v", event)
	}
}

func TestTrackerTreatsCollectionErrorAsLost(t *testing.T) {
	tracker, err := NewTracker(0)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(1_700_000_000, 0)
	tracker.Observe(start, healthyReport(), nil)

	snapshot, event := tracker.Observe(start.Add(time.Second), nil, errors.New("pmc unavailable"))
	if snapshot.Ready || snapshot.Health != status.HealthUnknown || snapshot.Error != "pmc unavailable" {
		t.Fatalf("error snapshot = %+v", snapshot)
	}
	if event == nil || event.Type != EventLost {
		t.Fatalf("event = %+v", event)
	}
	if event.PreviousHealth != status.HealthHealthy || event.Reason != "collection_failed" {
		t.Fatalf("event metadata = %+v", event)
	}
}

func TestNewTrackerRejectsNegativeStableDuration(t *testing.T) {
	if _, err := NewTracker(-time.Second); err == nil {
		t.Fatal("negative stable duration accepted")
	}
}

func TestWaitReturnsImmediateReadySnapshot(t *testing.T) {
	snapshot, err := Wait(context.Background(), func() (*status.Report, error) {
		return healthyReport(), nil
	}, Options{Interval: time.Second, StableFor: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Ready || snapshot.Health != status.HealthHealthy {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func TestWaitPreservesLastObservationOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	snapshot, err := Wait(ctx, func() (*status.Report, error) {
		t.Fatal("collector called after cancellation")
		return nil, nil
	}, Options{Interval: time.Second})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if snapshot.SchemaVersion != "" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func healthyReport() *status.Report {
	return &status.Report{
		SchemaVersion: "1.2",
		Healthy:       true,
		Health: status.HealthSummary{
			Overall: status.HealthHealthy,
		},
	}
}
