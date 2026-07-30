package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/model"
)

func TestServicePersistsIdempotentJobLifecycle(t *testing.T) {
	stateDirectory := privateTempDir(t)
	service := newTestService(t, stateDirectory, RunnerFunc(func(_ context.Context, request Request) (Result, error) {
		return Result{Plan: &model.Plan{Role: request.Apply.Role}}, nil
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.Start(ctx)

	request := applyDryRunRequest()
	job, replayed, err := service.Create(ctx, "deploy-host-001", request)
	if err != nil || replayed {
		t.Fatalf("create job = %+v, replayed=%v, err=%v", job, replayed, err)
	}
	completed := waitForJob(t, service, job.ID)
	if completed.Status != JobSucceeded || completed.Result == nil || completed.Result.Plan.Role != model.RoleAuto {
		t.Fatalf("completed job = %+v", completed)
	}

	replay, replayed, err := service.Create(ctx, "deploy-host-001", request)
	if err != nil || !replayed || replay.ID != job.ID {
		t.Fatalf("replay = %+v, replayed=%v, err=%v", replay, replayed, err)
	}
	if _, _, err := service.Create(ctx, "deploy-host-001", Request{Operation: OperationRollback}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflict error = %v", err)
	}

	data, err := os.ReadFile(filepath.Join(stateDirectory, storeFileName))
	if err != nil {
		t.Fatal(err)
	}
	var state diskState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Records[job.ID].Job.Status != JobSucceeded {
		t.Fatalf("persisted job = %+v", state.Records[job.ID].Job)
	}
}

func TestServiceSerializesRunnerCalls(t *testing.T) {
	stateDirectory := privateTempDir(t)
	var mu sync.Mutex
	active := 0
	maxActive := 0
	runner := RunnerFunc(func(context.Context, Request) (Result, error) {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return Result{}, nil
	})
	service := newTestService(t, stateDirectory, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.Start(ctx)

	first, _, err := service.Create(ctx, "serialize-job-01", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := service.Create(ctx, "serialize-job-02", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, service, first.ID)
	waitForJob(t, service, second.ID)
	mu.Lock()
	defer mu.Unlock()
	if maxActive != 1 {
		t.Fatalf("maximum active runners = %d", maxActive)
	}
}

func TestServiceWaitsForActiveRunnerAfterCancellation(t *testing.T) {
	stateDirectory := privateTempDir(t)
	started := make(chan struct{})
	release := make(chan struct{})
	service := newTestService(t, stateDirectory, RunnerFunc(func(context.Context, Request) (Result, error) {
		close(started)
		<-release
		return Result{}, nil
	}))
	ctx, cancel := context.WithCancel(context.Background())
	service.Start(ctx)
	job, _, err := service.Create(ctx, "shutdown-job-001", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()

	waited := make(chan struct{})
	go func() {
		service.Wait()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("service wait returned while the runner was active")
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatalf("service wait timed out for job %s", job.ID)
	}
}

func TestServiceMarksInterruptedJobFailedOnRestart(t *testing.T) {
	stateDirectory := privateTempDir(t)
	first := newTestService(t, stateDirectory, RunnerFunc(func(context.Context, Request) (Result, error) {
		return Result{}, nil
	}))
	job, _, err := first.Create(context.Background(), "restart-job-001", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}

	second := newTestService(t, stateDirectory, RunnerFunc(func(context.Context, Request) (Result, error) {
		t.Fatal("interrupted job executed after restart")
		return Result{}, nil
	}))
	recovered, exists := second.Get(job.ID)
	if !exists || recovered.Status != JobFailed || recovered.CompletedAt == nil {
		t.Fatalf("recovered job = %+v, exists=%v", recovered, exists)
	}
}

func TestServiceRejectsCorruptPersistedJob(t *testing.T) {
	stateDirectory := privateTempDir(t)
	first := newTestService(t, stateDirectory, RunnerFunc(func(context.Context, Request) (Result, error) {
		return Result{}, nil
	}))
	job, _, err := first.Create(context.Background(), "corrupt-job-001", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(stateDirectory, storeFileName)
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state diskState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	record := state.Records[job.ID]
	record.Job.Status = JobStatus("corrupt")
	state.Records[job.ID] = record
	data, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{StateDirectory: stateDirectory}); err == nil {
		t.Fatal("corrupt persisted job accepted")
	}
}

func TestServiceWritesPrivateAuditTransitions(t *testing.T) {
	stateDirectory := privateTempDir(t)
	service := newTestService(t, stateDirectory, RunnerFunc(func(context.Context, Request) (Result, error) {
		return Result{}, errors.New("runner failed")
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.Start(ctx)
	job, _, err := service.Create(ctx, "audit-job-0001", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}
	completed := waitForJob(t, service, job.ID)
	if completed.Status != JobFailed {
		t.Fatalf("completed job = %+v", completed)
	}
	auditPath := filepath.Join(stateDirectory, auditFileName)
	info, err := os.Stat(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("audit mode = %o", info.Mode().Perm())
	}
	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{`"status":"queued"`, `"status":"running"`, `"status":"failed"`} {
		if !containsLine(data, status) {
			t.Errorf("audit is missing %s:\n%s", status, data)
		}
	}
	if containsLine(data, "audit-job-0001") {
		t.Fatal("audit log exposed the raw idempotency key")
	}
}

func TestServiceRestoresPrunedJobWhenIDGenerationFails(t *testing.T) {
	stateDirectory := privateTempDir(t)
	nextID := "job-original-0001"
	service, err := New(Options{
		StateDirectory: stateDirectory,
		QueueCapacity:  1,
		MaxJobs:        1,
		Runner: RunnerFunc(func(context.Context, Request) (Result, error) {
			return Result{}, nil
		}),
		GenerateID: func() (string, error) {
			return nextID, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.Start(ctx)
	original, _, err := service.Create(ctx, "original-job-001", applyDryRunRequest())
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, service, original.ID)

	service.generateID = func() (string, error) {
		return "", errors.New("ID source failed")
	}
	if _, _, err := service.Create(ctx, "replacement-job-001", applyDryRunRequest()); err == nil {
		t.Fatal("ID generation failure returned success")
	}
	replayed, replay, err := service.Create(ctx, "original-job-001", applyDryRunRequest())
	if err != nil || !replay || replayed.ID != original.ID {
		t.Fatalf("original replay = %+v, replay=%v, err=%v", replayed, replay, err)
	}
}

func TestServiceRejectsSharedStateDirectory(t *testing.T) {
	path := t.TempDir()
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{StateDirectory: path}); err == nil {
		t.Fatal("shared state directory accepted")
	}
}

func TestServiceRejectsSharedStateFile(t *testing.T) {
	path := privateTempDir(t)
	state := diskState{
		SchemaVersion: SchemaVersion,
		Records:       map[string]storedRecord{},
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, storeFileName), data, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{StateDirectory: path}); err == nil {
		t.Fatal("shared state file accepted")
	}
}

func TestRequireEffectiveOwner(t *testing.T) {
	info, err := os.Stat(privateTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := requireEffectiveOwner(info, "test directory"); err != nil {
		t.Fatal(err)
	}
}

type RunnerFunc func(context.Context, Request) (Result, error)

func (f RunnerFunc) Run(ctx context.Context, request Request) (Result, error) {
	return f(ctx, request)
}

func newTestService(t *testing.T, stateDirectory string, runner Runner) *Service {
	t.Helper()
	nextID := 0
	service, err := New(Options{
		StateDirectory: stateDirectory,
		QueueCapacity:  4,
		MaxJobs:        16,
		Runner:         runner,
		GenerateID: func() (string, error) {
			nextID++
			return "job-test-" + string(rune('0'+nextID)), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func privateTempDir(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func applyDryRunRequest() Request {
	return Request{
		Operation: OperationApply,
		Apply: &ApplyParameters{
			Role: model.RoleAuto,
		},
	}
}

func waitForJob(t *testing.T, service *Service, id string) Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		job, exists := service.Get(id)
		if !exists {
			t.Fatalf("job %s disappeared", id)
		}
		if job.Status == JobSucceeded || job.Status == JobFailed {
			return job
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("job %s did not complete", id)
	return Job{}
}

func containsLine(data []byte, value string) bool {
	return string(data) != "" && strings.Contains(string(data), value)
}
