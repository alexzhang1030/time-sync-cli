package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/control"
	"github.com/alexzhang1030/time-sync-cli/internal/model"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

const testControlToken = "0123456789abcdef0123456789abcdef"

func TestControlEndpointRequiresBearerAuthentication(t *testing.T) {
	controller := &fakeControlService{}
	server := controlTestServer(t, controller)
	request := httptest.NewRequest(http.MethodPost, controlJobsPath, strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "request-0001")
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("WWW-Authenticate") == "" || controller.createCalls != 0 {
		t.Fatalf("authenticate header = %q, create calls = %d", response.Header().Get("WWW-Authenticate"), controller.createCalls)
	}
}

func TestControlEndpointCreatesAndReplaysJob(t *testing.T) {
	replayed := false
	controller := &fakeControlService{
		create: func(_ context.Context, key string, request control.Request) (control.Job, bool, error) {
			if key != "deploy-host-0001" || request.Operation != control.OperationApply || request.Apply.Role != model.RoleAuto {
				t.Fatalf("key=%q request=%+v", key, request)
			}
			return control.Job{
				SchemaVersion: control.SchemaVersion,
				ID:            "job-test-0001",
				Operation:     request.Operation,
				Status:        control.JobQueued,
				DryRun:        request.EffectiveDryRun(),
			}, replayed, nil
		},
	}
	server := controlTestServer(t, controller)

	response := performControlRequest(server.Handler(), http.MethodPost, controlJobsPath, `{
		"operation": "apply",
		"apply": {"role": "auto", "ptp": false}
	}`, "deploy-host-0001")
	if response.Code != http.StatusAccepted || response.Header().Get("Location") != "/v1/control/jobs/job-test-0001" {
		t.Fatalf("status=%d location=%q body=%s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"replayed":false`) {
		t.Fatalf("body = %s", response.Body.String())
	}

	replayed = true
	response = performControlRequest(server.Handler(), http.MethodPost, controlJobsPath, `{
		"operation": "apply",
		"apply": {"role": "auto", "ptp": false}
	}`, "deploy-host-0001")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"replayed":true`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestControlEndpointGetsJob(t *testing.T) {
	controller := &fakeControlService{
		jobs: map[string]control.Job{
			"job-test-0001": {
				SchemaVersion: control.SchemaVersion,
				ID:            "job-test-0001",
				Operation:     control.OperationRollback,
				Status:        control.JobSucceeded,
				DryRun:        true,
			},
		},
	}
	server := controlTestServer(t, controller)
	request := httptest.NewRequest(http.MethodGet, controlJobPathPrefix+"job-test-0001", nil)
	request.Header.Set("Authorization", "Bearer "+testControlToken)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"succeeded"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestControlEndpointValidatesBodyAndExecutionConfirmation(t *testing.T) {
	server := controlTestServer(t, &fakeControlService{})
	for name, body := range map[string]string{
		"unknown field": `{"operation":"rollback","extra":true}`,
		"unconfirmed":   `{"operation":"rollback","dry_run":false}`,
		"injection":     `{"operation":"apply","apply":{"role":"client","iface":"eth0\nbad","source":"master-host"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			response := performControlRequest(server.Handler(), http.MethodPost, controlJobsPath, body, "validate-0001")
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestControlEndpointMapsIdempotencyConflict(t *testing.T) {
	controller := &fakeControlService{
		create: func(context.Context, string, control.Request) (control.Job, bool, error) {
			return control.Job{}, false, control.ErrIdempotencyConflict
		},
	}
	server := controlTestServer(t, controller)
	response := performControlRequest(server.Handler(), http.MethodPost, controlJobsPath, `{"operation":"rollback"}`, "conflict-0001")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "IDEMPOTENCY_CONFLICT") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestControlEndpointRejectsOversizedBody(t *testing.T) {
	server := controlTestServer(t, &fakeControlService{})
	body := `{"operation":"rollback","padding":"` + strings.Repeat("a", maxControlRequestBody) + `"}`
	response := performControlRequest(server.Handler(), http.MethodPost, controlJobsPath, body, "oversize-0001")
	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), "REQUEST_TOO_LARGE") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestControlEndpointRunsDurableDryRunEndToEnd(t *testing.T) {
	stateDirectory := filepath.Join(t.TempDir(), "control")
	if err := os.Mkdir(stateDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	controlService, err := control.New(control.Options{
		StateDirectory: stateDirectory,
		GenerateID: func() (string, error) {
			return "job-e2e-0001", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controlService.Start(ctx)
	server := controlTestServer(t, controlService)

	response := performControlRequest(server.Handler(), http.MethodPost, controlJobsPath, `{
		"operation": "apply",
		"apply": {"role": "auto", "ntp_pool": "pool.ntp.org", "ptp": false}
	}`, "e2e-dry-run-0001")
	if response.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Job control.Job `json:"job"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		request := httptest.NewRequest(http.MethodGet, controlJobPathPrefix+envelope.Job.ID, nil)
		request.Header.Set("Authorization", "Bearer "+testControlToken)
		getResponse := httptest.NewRecorder()
		server.Handler().ServeHTTP(getResponse, request)
		if getResponse.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", getResponse.Code, getResponse.Body.String())
		}
		var job control.Job
		if err := json.Unmarshal(getResponse.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.Status == control.JobSucceeded {
			if job.Result == nil || job.Result.Plan == nil || job.Result.Plan.Role != model.RoleAuto {
				t.Fatalf("job = %+v", job)
			}
			return
		}
		if job.Status == control.JobFailed {
			t.Fatalf("job failed: %+v", job)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("control job did not complete")
}

func controlTestServer(t *testing.T, controller ControlService) *Server {
	t.Helper()
	server, err := New(func() (*status.Report, error) {
		return apiHealthyReport(), nil
	}, Options{
		PollInterval: time.Hour,
		BootID:       "test-boot",
		Control:      controller,
		ControlToken: []byte(testControlToken),
	})
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func performControlRequest(handler http.Handler, method, path, body, idempotencyKey string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer "+testControlToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

type fakeControlService struct {
	create      func(context.Context, string, control.Request) (control.Job, bool, error)
	jobs        map[string]control.Job
	createCalls int
}

func (f *fakeControlService) Create(ctx context.Context, key string, request control.Request) (control.Job, bool, error) {
	f.createCalls++
	if f.create != nil {
		return f.create(ctx, key, request)
	}
	return control.Job{}, false, errors.New("unexpected create")
}

func (f *fakeControlService) Get(id string) (control.Job, bool) {
	job, exists := f.jobs[id]
	return job, exists
}
