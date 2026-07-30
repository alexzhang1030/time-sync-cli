package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

func TestOpenAPIContractHasVersionedReadSurface(t *testing.T) {
	document := readContractDocument(t, "openapi.json")
	if got := stringValue(document, "openapi"); got != "3.1.1" {
		t.Fatalf("openapi = %q", got)
	}
	paths := objectValue(t, document, "paths")
	for _, path := range []string{
		statusPath,
		readinessPath,
		eventsPath,
		metricsPath,
		controlJobsPath,
		controlJobPathPrefix + "{job_id}",
	} {
		if _, exists := paths[path]; !exists {
			t.Errorf("OpenAPI path %q is missing", path)
		}
	}
	schemas := nestedObjectValue(t, document, "components", "schemas")
	for _, schema := range []string{
		"StatusReport",
		"ReadinessSnapshot",
		"ReadinessEvent",
		"ControlJobRequest",
		"ControlJob",
		"APIError",
	} {
		if _, exists := schemas[schema]; !exists {
			t.Errorf("OpenAPI schema %q is missing", schema)
		}
	}
}

func TestAsyncAPIContractHasSSEReplaySurface(t *testing.T) {
	document := readContractDocument(t, "asyncapi.json")
	if got := stringValue(document, "asyncapi"); got != "3.0.0" {
		t.Fatalf("asyncapi = %q", got)
	}
	channels := objectValue(t, document, "channels")
	if _, exists := channels["readinessEvents"]; !exists {
		t.Fatal("readinessEvents channel is missing")
	}
	operations := objectValue(t, document, "operations")
	receive, ok := operations["receiveReadinessEvents"].(map[string]any)
	if !ok {
		t.Fatal("receiveReadinessEvents operation is missing")
	}
	extension, ok := receive["x-sse"].(map[string]any)
	if !ok || extension["reconnectHeader"] != "Last-Event-ID" {
		t.Fatalf("SSE replay extension = %#v", extension)
	}
}

func TestReadinessSnapshotGolden(t *testing.T) {
	snapshot := readiness.Snapshot{
		SchemaVersion: readiness.SchemaVersion,
		ObservedAt:    time.Unix(1_700_000_000, 0).UTC(),
		Ready:         false,
		Health:        status.HealthUnknown,
		StableFor:     "5s",
		Error:         "status collection failed",
	}
	assertJSONGolden(t, "readiness.golden.json", snapshot)
}

func TestReadinessEventGolden(t *testing.T) {
	event := readiness.Event{
		Type:           readiness.EventLost,
		BootID:         "test-boot",
		PreviousHealth: status.HealthHealthy,
		Reason:         "collection_failed",
		Snapshot: readiness.Snapshot{
			SchemaVersion: readiness.SchemaVersion,
			ObservedAt:    time.Unix(1_700_000_000, 0).UTC(),
			Ready:         false,
			Health:        status.HealthUnknown,
			StableFor:     "5s",
			Error:         "status collection failed",
		},
	}
	assertJSONGolden(t, "event.golden.json", event)
}

func readContractDocument(t *testing.T, name string) map[string]any {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve contract test source")
	}
	path := filepath.Join(filepath.Dir(source), "..", "..", "api", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return document
}

func assertJSONGolden(t *testing.T, name string, value any) {
	t.Helper()
	got, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s mismatch\nwant:\n%s\ngot:\n%s", name, want, got)
	}
}

func objectValue(t *testing.T, document map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := document[key].(map[string]any)
	if !ok {
		t.Fatalf("%s is missing or has the wrong type", key)
	}
	return value
}

func nestedObjectValue(t *testing.T, document map[string]any, keys ...string) map[string]any {
	t.Helper()
	current := document
	for _, key := range keys {
		current = objectValue(t, current, key)
	}
	return current
}

func stringValue(document map[string]any, key string) string {
	value, _ := document[key].(string)
	return value
}
