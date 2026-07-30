package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

func TestStatusEndpointReturnsCachedStatus(t *testing.T) {
	server := startTestServer(t, func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, 0)

	response := performRequest(server.Handler(), http.MethodGet, statusPath)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"schema_version":"1.2"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestReadinessEndpointUsesHTTPHealthSemantics(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		server := startTestServer(t, func() (*status.Report, error) {
			return apiHealthyReport(), nil
		}, 0)

		response := performRequest(server.Handler(), http.MethodGet, readinessPath)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"ready":true`) {
			t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
		}
	})

	t.Run("degraded", func(t *testing.T) {
		server := startTestServer(t, func() (*status.Report, error) {
			report := apiHealthyReport()
			report.Healthy = false
			report.Health.Overall = status.HealthDegraded
			return report, nil
		}, 0)

		response := performRequest(server.Handler(), http.MethodGet, readinessPath)
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"health":"degraded"`) {
			t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
		}
	})
}

func TestReadinessEndpointSanitizesCollectorError(t *testing.T) {
	server := startTestServer(t, func() (*status.Report, error) {
		return nil, errors.New("private command detail")
	}, 0)

	response := performRequest(server.Handler(), http.MethodGet, readinessPath)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", response.Code)
	}
	if strings.Contains(response.Body.String(), "private command detail") || !strings.Contains(response.Body.String(), "status collection failed") {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestAPIRejectsMutationMethods(t *testing.T) {
	server := startTestServer(t, func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, 0)

	response := performRequest(server.Handler(), http.MethodPost, statusPath)
	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("status = %d, allow = %q", response.Code, response.Header().Get("Allow"))
	}
}

func TestEventsEndpointSendsInitialSnapshot(t *testing.T) {
	server := startTestServer(t, func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, 0)
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, eventsPath, nil).WithContext(ctx)
	response := &cancelOnFlushRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		cancel:           cancel,
	}

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, "retry: 1000\n") || !strings.Contains(body, "event: snapshot\n") || !strings.Contains(body, `"ready":true`) {
		t.Fatalf("body = %s", body)
	}
	if got := response.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content type = %q", got)
	}
}

func TestSubscribersReceiveReadyAndLostTransitions(t *testing.T) {
	reports := []*status.Report{apiDegradedReport(), apiHealthyReport(), apiDegradedReport()}
	index := 0
	server, err := New(func() (*status.Report, error) {
		report := reports[index]
		index++
		return report, nil
	}, Options{
		PollInterval: time.Hour,
		StableFor:    0,
		BootID:       "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	server.observeAt(time.Unix(1_700_000_000, 0))
	_, events, unsubscribe, ok := server.subscribe("")
	if !ok {
		t.Fatal("subscription rejected")
	}
	defer unsubscribe()

	server.observeAt(time.Unix(1_700_000_001, 0))
	ready := <-events
	if ready.Event.Type != readiness.EventReady || !ready.Event.Ready {
		t.Fatalf("ready event = %+v", ready)
	}

	server.observeAt(time.Unix(1_700_000_002, 0))
	lost := <-events
	if lost.Event.Type != readiness.EventLost || lost.Event.Ready {
		t.Fatalf("lost event = %+v", lost)
	}
	if lost.Sequence <= ready.Sequence {
		t.Fatalf("event sequences ready=%d lost=%d", ready.Sequence, lost.Sequence)
	}
	if ready.ID != "test-boot:2" || lost.ID != "test-boot:3" {
		t.Fatalf("event IDs ready=%q lost=%q", ready.ID, lost.ID)
	}
}

func TestEventClientCapacityIsBounded(t *testing.T) {
	server, err := New(func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, Options{
		PollInterval:    time.Hour,
		MaxEventClients: 1,
		BootID:          "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	server.observeAt(time.Unix(1_700_000_000, 0))
	_, _, unsubscribe, ok := server.subscribe("")
	if !ok {
		t.Fatal("first subscription rejected")
	}
	defer unsubscribe()

	if _, _, _, ok := server.subscribe(""); ok {
		t.Fatal("subscription above capacity accepted")
	}
}

func TestSlowEventSubscriberIsDisconnected(t *testing.T) {
	observation := 0
	server, err := New(func() (*status.Report, error) {
		observation++
		if observation%2 == 0 {
			return apiHealthyReport(), nil
		}
		return apiDegradedReport(), nil
	}, Options{
		PollInterval:    time.Hour,
		MaxEventClients: 1,
		BootID:          "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	server.observeAt(time.Unix(1_700_000_000, 0))
	_, events, unsubscribe, ok := server.subscribe("")
	if !ok {
		t.Fatal("subscription rejected")
	}

	for i := 1; i <= 9; i++ {
		server.observeAt(time.Unix(1_700_000_000+int64(i), 0))
	}
	received := 0
	for range events {
		received++
	}
	if received != 8 {
		t.Fatalf("buffered events = %d, want 8", received)
	}
	if _, _, _, ok := server.subscribe(""); ok {
		t.Fatal("overflowed client released capacity before handler exit")
	}
	unsubscribe()
	if _, _, replacementUnsubscribe, ok := server.subscribe(""); !ok {
		t.Fatal("replacement subscription rejected after handler exit")
	} else {
		replacementUnsubscribe()
	}
}

func TestEventReplayResumesAfterLastEventID(t *testing.T) {
	reports := []*status.Report{
		apiDegradedReport(),
		apiHealthyReport(),
		apiDegradedReport(),
	}
	index := 0
	server, err := New(func() (*status.Report, error) {
		report := reports[index]
		index++
		return report, nil
	}, Options{
		PollInterval:   time.Hour,
		ReplayCapacity: 8,
		BootID:         "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range reports {
		server.observeAt(time.Unix(1_700_000_000+int64(i), 0))
	}

	replay, _, unsubscribe, ok := server.subscribe("test-boot:1")
	if !ok {
		t.Fatal("subscription rejected")
	}
	defer unsubscribe()

	if len(replay) != 3 {
		t.Fatalf("replay length = %d, want 3", len(replay))
	}
	if replay[0].ID != "test-boot:2" || replay[0].Event.Type != readiness.EventReady {
		t.Fatalf("first replay event = %+v", replay[0])
	}
	if replay[1].ID != "test-boot:3" || replay[1].Event.Type != readiness.EventLost {
		t.Fatalf("second replay event = %+v", replay[1])
	}
	if replay[2].ID != "" || replay[2].Event.Reason != "reconnect_snapshot" {
		t.Fatalf("reconnect snapshot = %+v", replay[2])
	}
}

func TestEventReplayResetsOutsideRetainedRange(t *testing.T) {
	observation := 0
	server, err := New(func() (*status.Report, error) {
		observation++
		if observation%2 == 0 {
			return apiHealthyReport(), nil
		}
		return apiDegradedReport(), nil
	}, Options{
		PollInterval:   time.Hour,
		ReplayCapacity: 2,
		BootID:         "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		server.observeAt(time.Unix(1_700_000_000+int64(i), 0))
	}

	replay, _, unsubscribe, ok := server.subscribe("test-boot:1")
	if !ok {
		t.Fatal("subscription rejected")
	}
	defer unsubscribe()
	if len(replay) != 1 || replay[0].Event.Reason != "replay_reset" || replay[0].ID != "test-boot:4" {
		t.Fatalf("replay reset = %+v", replay)
	}
}

func TestEventReplayDetectsBootChange(t *testing.T) {
	server := startTestServer(t, func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, 0)

	replay, _, unsubscribe, ok := server.subscribe("old-boot:42")
	if !ok {
		t.Fatal("subscription rejected")
	}
	defer unsubscribe()
	if len(replay) != 1 || replay[0].Event.Reason != "boot_changed" {
		t.Fatalf("boot change replay = %+v", replay)
	}
}

func TestAPISetsSecurityHeaders(t *testing.T) {
	server := startTestServer(t, func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, 0)

	response := performRequest(server.Handler(), http.MethodGet, statusPath)
	for header, want := range map[string]string{
		"Cache-Control":           "no-store",
		"Content-Security-Policy": "default-src 'none'",
		"Referrer-Policy":         "no-referrer",
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
	} {
		if got := response.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestMetricsEndpointExportsCachedHealthAndOffset(t *testing.T) {
	report := apiHealthyReport()
	residual := int64(2_500_000)
	report.Clock.PHCResidualNS = &residual
	server := startTestServer(t, func() (*status.Report, error) {
		return report, nil
	}, 0)

	response := performRequest(server.Handler(), http.MethodGet, metricsPath)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	for _, metric := range []string{
		"timesync_ready 1",
		`timesync_health_state{state="healthy"} 1`,
		`timesync_offset_seconds{source="phc_residual"} 0.0025`,
		"timesync_status_collection_errors_total 0",
		"timesync_sse_clients 0",
	} {
		if !strings.Contains(response.Body.String(), metric) {
			t.Errorf("metrics body is missing %q:\n%s", metric, response.Body.String())
		}
	}
}

func TestMetricsEndpointCountsCollectionErrorsAndClients(t *testing.T) {
	server, err := New(func() (*status.Report, error) {
		return nil, errors.New("collector detail")
	}, Options{
		PollInterval:    time.Hour,
		MaxEventClients: 1,
		BootID:          "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	server.observeAt(time.Unix(1_700_000_000, 0))
	_, _, unsubscribe, ok := server.subscribe("")
	if !ok {
		t.Fatal("subscription rejected")
	}
	defer unsubscribe()

	response := performRequest(server.Handler(), http.MethodGet, metricsPath)
	for _, metric := range []string{
		"timesync_status_collection_errors_total 1",
		"timesync_sse_clients 1",
	} {
		if !strings.Contains(response.Body.String(), metric) {
			t.Errorf("metrics body is missing %q:\n%s", metric, response.Body.String())
		}
	}
	if strings.Contains(response.Body.String(), "collector detail") {
		t.Fatal("metrics exposed collector error detail")
	}
}

func TestTransitionLogUsesStructuredAllowlistedFields(t *testing.T) {
	var output bytes.Buffer
	server, err := New(func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, Options{
		PollInterval: time.Hour,
		BootID:       "test-boot",
		Logger: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{
			Level: slog.LevelInfo,
		})),
	})
	if err != nil {
		t.Fatal(err)
	}
	server.observeAt(time.Unix(1_700_000_000, 0))

	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatalf("log is not JSON: %v; output=%s", err, output.String())
	}
	if record["event_id"] != "test-boot:1" || record["event_type"] != "snapshot" || record["reason"] != "initial_observation" {
		t.Fatalf("log record = %#v", record)
	}
}

func TestReplaySanitizesCollectorErrors(t *testing.T) {
	collection := 0
	server, err := New(func() (*status.Report, error) {
		collection++
		if collection == 1 {
			return apiHealthyReport(), nil
		}
		return nil, errors.New("private collector detail")
	}, Options{
		PollInterval: time.Hour,
		BootID:       "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	server.observeAt(time.Unix(1_700_000_000, 0))
	server.observeAt(time.Unix(1_700_000_001, 0))

	replay, _, unsubscribe, ok := server.subscribe("test-boot:1")
	if !ok {
		t.Fatal("subscription rejected")
	}
	defer unsubscribe()
	if len(replay) < 1 || replay[0].Event.Error != "status collection failed" {
		t.Fatalf("replay = %+v", replay)
	}
}

func TestNewValidatesObservationOptions(t *testing.T) {
	collector := func() (*status.Report, error) { return apiHealthyReport(), nil }
	if _, err := New(nil, Options{PollInterval: time.Second}); err == nil {
		t.Fatal("nil collector accepted")
	}
	if _, err := New(collector, Options{}); err == nil {
		t.Fatal("zero poll interval accepted")
	}
	if _, err := New(collector, Options{PollInterval: time.Second, StableFor: -time.Second}); err == nil {
		t.Fatal("negative stable duration accepted")
	}
	if _, err := New(collector, Options{PollInterval: time.Second, Heartbeat: -time.Second}); err == nil {
		t.Fatal("negative heartbeat accepted")
	}
	if _, err := New(collector, Options{PollInterval: time.Second, MaxEventClients: -1}); err == nil {
		t.Fatal("negative event client limit accepted")
	}
	if _, err := New(collector, Options{PollInterval: time.Second, ReplayCapacity: -1}); err == nil {
		t.Fatal("negative replay capacity accepted")
	}
	if _, err := New(collector, Options{PollInterval: time.Second, BootID: "bad:boot"}); err == nil {
		t.Fatal("invalid boot ID accepted")
	}
}

func TestNewDoesNotRetainRawControlToken(t *testing.T) {
	server, err := New(
		func() (*status.Report, error) { return apiHealthyReport(), nil },
		Options{
			PollInterval: time.Second,
			Control:      &fakeControlService{},
			ControlToken: []byte(testControlToken),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if server.options.ControlToken != nil {
		t.Fatal("server options retained the raw control token")
	}
}

func TestResolveBootIDIsUniquePerServerProcess(t *testing.T) {
	first, err := resolveBootID("")
	if err != nil {
		t.Fatal(err)
	}
	second, err := resolveBootID("")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !validBootID(first) || !validBootID(second) {
		t.Fatalf("boot IDs = %q, %q", first, second)
	}
}

func startTestServer(t *testing.T, collector func() (*status.Report, error), stableFor time.Duration) *Server {
	t.Helper()
	server, err := New(collector, Options{
		PollInterval: time.Hour,
		StableFor:    stableFor,
		BootID:       "test-boot",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server.Start(ctx)
	return server
}

func performRequest(handler http.Handler, method, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func apiHealthyReport() *status.Report {
	return &status.Report{
		SchemaVersion: "1.2",
		Healthy:       true,
		Health: status.HealthSummary{
			Overall: status.HealthHealthy,
		},
	}
}

func apiDegradedReport() *status.Report {
	report := apiHealthyReport()
	report.Healthy = false
	report.Health.Overall = status.HealthDegraded
	return report
}

type cancelOnFlushRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (r *cancelOnFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.cancel()
}
