package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	DefaultStateDirectory = "/var/lib/timesync-api"
	DefaultQueueCapacity  = 32
	DefaultMaxJobs        = 1000
)

var (
	ErrIdempotencyConflict = errors.New("idempotency key was already used with a different request")
	ErrQueueFull           = errors.New("control job queue is full")
	ErrJobCapacity         = errors.New("control job store reached its capacity")
)

// Options configures the durable serialized control service.
type Options struct {
	StateDirectory string
	QueueCapacity  int
	MaxJobs        int
	Runner         Runner
	Logger         *slog.Logger
	Now            func() time.Time
	GenerateID     func() (string, error)
}

// Service stores, audits, and serializes privileged control jobs.
type Service struct {
	mu          sync.RWMutex
	store       *fileStore
	records     map[string]storedRecord
	idempotency map[string]string
	queue       chan string
	maxJobs     int
	runner      Runner
	logger      *slog.Logger
	now         func() time.Time
	generateID  func() (string, error)
	startOnce   sync.Once
	workerWG    sync.WaitGroup
}

// New creates a control service and marks interrupted jobs for operator review.
func New(options Options) (*Service, error) {
	if strings.TrimSpace(options.StateDirectory) == "" {
		options.StateDirectory = DefaultStateDirectory
	}
	if options.QueueCapacity == 0 {
		options.QueueCapacity = DefaultQueueCapacity
	}
	if options.QueueCapacity < 0 {
		return nil, errors.New("control queue capacity must be greater than zero")
	}
	if options.MaxJobs == 0 {
		options.MaxJobs = DefaultMaxJobs
	}
	if options.MaxJobs < 1 {
		return nil, errors.New("control maximum jobs must be greater than zero")
	}
	if options.Runner == nil {
		options.Runner = SystemRunner{}
	}
	if options.Logger == nil {
		options.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.GenerateID == nil {
		options.GenerateID = randomJobID
	}

	store, records, err := newFileStore(options.StateDirectory)
	if err != nil {
		return nil, err
	}
	service := &Service{
		store:       store,
		records:     records,
		idempotency: make(map[string]string),
		queue:       make(chan string, options.QueueCapacity),
		maxJobs:     options.MaxJobs,
		runner:      options.Runner,
		logger:      options.Logger,
		now:         options.Now,
		generateID:  options.GenerateID,
	}
	if err := service.rebuildIndexAndFailInterrupted(); err != nil {
		return nil, err
	}
	return service, nil
}

// Start runs one serialized worker until the context ends.
func (s *Service) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		s.workerWG.Add(1)
		go func() {
			defer s.workerWG.Done()
			s.worker(ctx)
		}()
	})
}

// Wait blocks until the serialized worker exits.
func (s *Service) Wait() {
	s.workerWG.Wait()
}

// Create persists and queues a validated job. replayed is true when the
// idempotency key resolves to an existing request.
func (s *Service) Create(ctx context.Context, idempotencyKey string, request Request) (job Job, replayed bool, err error) {
	if err := ctx.Err(); err != nil {
		return Job{}, false, err
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if err := ValidateIdempotencyKey(idempotencyKey); err != nil {
		return Job{}, false, err
	}
	request = normalizeRequest(request)
	if err := ValidateRequest(request); err != nil {
		return Job{}, false, err
	}
	idempotencyHash := hashString(idempotencyKey)
	requestHash, err := hashRequest(request)
	if err != nil {
		return Job{}, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existingID, exists := s.idempotency[idempotencyHash]; exists {
		existing := s.records[existingID]
		if existing.RequestHash != requestHash {
			return Job{}, false, ErrIdempotencyConflict
		}
		return cloneJob(existing.Job), true, nil
	}
	if len(s.queue) >= cap(s.queue) {
		return Job{}, false, ErrQueueFull
	}
	pruned := s.pruneCompletedLocked()
	if len(s.records) >= s.maxJobs {
		s.restorePrunedLocked(pruned)
		return Job{}, false, ErrJobCapacity
	}

	jobID, err := s.generateUniqueIDLocked()
	if err != nil {
		s.restorePrunedLocked(pruned)
		return Job{}, false, err
	}
	now := s.now().UTC()
	record := storedRecord{
		Job: Job{
			SchemaVersion: SchemaVersion,
			ID:            jobID,
			Operation:     request.Operation,
			Status:        JobQueued,
			DryRun:        request.EffectiveDryRun(),
			Confirmed:     request.Confirm,
			Apply:         request.Apply,
			RequestedAt:   now,
		},
		Request:         request,
		IdempotencyHash: idempotencyHash,
		RequestHash:     requestHash,
	}
	s.records[jobID] = record
	s.idempotency[idempotencyHash] = jobID
	if err := s.store.save(s.records); err != nil {
		delete(s.records, jobID)
		delete(s.idempotency, idempotencyHash)
		s.restorePrunedLocked(pruned)
		return Job{}, false, err
	}
	if err := s.auditLocked(record); err != nil {
		s.failBeforeRunLocked(jobID, "audit log unavailable")
		return cloneJob(s.records[jobID].Job), false, err
	}
	select {
	case s.queue <- jobID:
	default:
		s.failBeforeRunLocked(jobID, ErrQueueFull.Error())
		return cloneJob(s.records[jobID].Job), false, ErrQueueFull
	}
	s.logJob(record.Job)
	return cloneJob(record.Job), false, nil
}

// Get returns a job by its opaque identifier.
func (s *Service) Get(id string) (Job, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, exists := s.records[id]
	return cloneJob(record.Job), exists
}

func (s *Service) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.queue:
			s.runJob(ctx, id)
		}
	}
}

func (s *Service) runJob(ctx context.Context, id string) {
	request, ok := s.beginJob(ctx, id)
	if !ok {
		return
	}
	result, runErr := s.runner.Run(ctx, request)
	s.completeJob(id, result, runErr)
}

func (s *Service) beginJob(ctx context.Context, id string) (Request, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[id]
	if !exists || record.Job.Status != JobQueued {
		return Request{}, false
	}
	if err := ctx.Err(); err != nil {
		s.failBeforeRunLocked(id, err.Error())
		return Request{}, false
	}
	now := s.now().UTC()
	record.Job.Status = JobRunning
	record.Job.StartedAt = &now
	s.records[id] = record
	if err := s.store.save(s.records); err != nil {
		s.failBeforeRunLocked(id, "persist running state: "+err.Error())
		s.logger.Error("control job persistence failed", "job_id", id, "error", err)
		return Request{}, false
	}
	if err := s.auditLocked(record); err != nil {
		s.failBeforeRunLocked(id, "audit log unavailable")
		s.logger.Error("control job audit failed", "job_id", id, "error", err)
		return Request{}, false
	}
	s.logJob(record.Job)
	return record.Request, true
}

func (s *Service) completeJob(id string, result Result, runErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[id]
	if !exists {
		return
	}
	now := s.now().UTC()
	record.Job.CompletedAt = &now
	record.Job.Result = &result
	if runErr != nil {
		record.Job.Status = JobFailed
		record.Job.Error = runErr.Error()
	} else {
		record.Job.Status = JobSucceeded
		record.Job.Error = ""
	}
	s.records[id] = record
	if err := s.store.save(s.records); err != nil {
		s.logger.Error("control job completion persistence failed", "job_id", id, "error", err)
	}
	if err := s.auditLocked(record); err != nil {
		s.logger.Error("control job completion audit failed", "job_id", id, "error", err)
	}
	s.logJob(record.Job)
}

func (s *Service) failBeforeRunLocked(id, message string) {
	record, exists := s.records[id]
	if !exists {
		return
	}
	now := s.now().UTC()
	record.Job.Status = JobFailed
	record.Job.CompletedAt = &now
	record.Job.Error = message
	s.records[id] = record
	if err := s.store.save(s.records); err != nil {
		s.logger.Error("persist failed control job", "job_id", id, "error", err)
	}
	if err := s.auditLocked(record); err != nil {
		s.logger.Error("audit failed control job", "job_id", id, "error", err)
	}
	s.logJob(record.Job)
}

func (s *Service) rebuildIndexAndFailInterrupted() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	var interrupted []storedRecord
	for id, record := range s.records {
		if err := validateStoredRecord(id, record); err != nil {
			return err
		}
		if existing, duplicate := s.idempotency[record.IdempotencyHash]; duplicate && existing != id {
			return errors.New("control job store contains duplicate idempotency hashes")
		}
		s.idempotency[record.IdempotencyHash] = id
		if record.Job.Status == JobQueued || record.Job.Status == JobRunning {
			now := s.now().UTC()
			record.Job.Status = JobFailed
			record.Job.CompletedAt = &now
			record.Job.Error = "service restarted before job completion; inspect host state before submitting a new key"
			s.records[id] = record
			interrupted = append(interrupted, record)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := s.store.save(s.records); err != nil {
		return err
	}
	for _, record := range interrupted {
		if err := s.auditLocked(record); err != nil {
			return err
		}
	}
	return nil
}

func validateStoredRecord(id string, record storedRecord) error {
	if record.Job.ID != id || record.Job.SchemaVersion != SchemaVersion {
		return fmt.Errorf("control job store contains an invalid record %q", id)
	}
	switch record.Job.Status {
	case JobQueued, JobRunning, JobSucceeded, JobFailed:
	default:
		return fmt.Errorf("control job store contains invalid status %q for %s", record.Job.Status, id)
	}
	normalized := normalizeRequest(record.Request)
	if err := ValidateRequest(normalized); err != nil {
		return fmt.Errorf("control job store contains invalid request for %s: %w", id, err)
	}
	requestHash, err := hashRequest(normalized)
	if err != nil {
		return err
	}
	if requestHash != record.RequestHash ||
		!validStoredHash(record.IdempotencyHash) ||
		record.Job.Operation != normalized.Operation ||
		record.Job.DryRun != normalized.EffectiveDryRun() ||
		record.Job.Confirmed != normalized.Confirm ||
		!sameApplyParameters(record.Job.Apply, normalized.Apply) ||
		record.Job.RequestedAt.IsZero() {
		return fmt.Errorf("control job store contains inconsistent data for %s", id)
	}
	switch record.Job.Status {
	case JobQueued:
		if record.Job.StartedAt != nil || record.Job.CompletedAt != nil {
			return fmt.Errorf("control job store contains invalid queued lifecycle for %s", id)
		}
	case JobRunning:
		if record.Job.StartedAt == nil || record.Job.CompletedAt != nil {
			return fmt.Errorf("control job store contains invalid running lifecycle for %s", id)
		}
	case JobSucceeded, JobFailed:
		if record.Job.CompletedAt == nil {
			return fmt.Errorf("control job store contains incomplete terminal lifecycle for %s", id)
		}
	}
	return nil
}

func sameApplyParameters(first, second *ApplyParameters) bool {
	if first == nil || second == nil {
		return first == nil && second == nil
	}
	return *first == *second
}

func validStoredHash(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func (s *Service) pruneCompletedLocked() []storedRecord {
	if len(s.records) < s.maxJobs {
		return nil
	}
	type candidate struct {
		id          string
		requestedAt time.Time
	}
	var completed []candidate
	for id, record := range s.records {
		if record.Job.Status == JobSucceeded || record.Job.Status == JobFailed {
			completed = append(completed, candidate{id: id, requestedAt: record.Job.RequestedAt})
		}
	}
	sort.Slice(completed, func(i, j int) bool {
		return completed[i].requestedAt.Before(completed[j].requestedAt)
	})
	pruned := make([]storedRecord, 0, len(completed))
	for _, candidate := range completed {
		if len(s.records) < s.maxJobs {
			break
		}
		record := s.records[candidate.id]
		pruned = append(pruned, record)
		delete(s.idempotency, record.IdempotencyHash)
		delete(s.records, candidate.id)
	}
	return pruned
}

func (s *Service) restorePrunedLocked(records []storedRecord) {
	for _, record := range records {
		s.records[record.Job.ID] = record
		s.idempotency[record.IdempotencyHash] = record.Job.ID
	}
}

func (s *Service) auditLocked(record storedRecord) error {
	role := ""
	if record.Request.Apply != nil {
		role = string(record.Request.Apply.Role)
	}
	return s.store.appendAudit(auditEntry{
		Timestamp:       s.now().UTC(),
		JobID:           record.Job.ID,
		Operation:       record.Job.Operation,
		Status:          record.Job.Status,
		DryRun:          record.Job.DryRun,
		Role:            role,
		IdempotencyHash: record.IdempotencyHash,
		RequestHash:     record.RequestHash,
		Error:           record.Job.Error,
	})
}

func (s *Service) logJob(job Job) {
	s.logger.Info(
		"time synchronization control job transition",
		"job_id", job.ID,
		"operation", job.Operation,
		"status", job.Status,
		"dry_run", job.DryRun,
	)
}

func (s *Service) generateUniqueIDLocked() (string, error) {
	for attempt := 0; attempt < 4; attempt++ {
		id, err := s.generateID()
		if err != nil {
			return "", err
		}
		if _, exists := s.records[id]; !exists {
			return id, nil
		}
	}
	return "", errors.New("generate unique control job ID")
}

func normalizeRequest(request Request) Request {
	dryRun := request.EffectiveDryRun()
	request.DryRun = &dryRun
	if request.Apply != nil {
		copy := *request.Apply
		copy.Iface = strings.TrimSpace(copy.Iface)
		copy.NTPPool = strings.TrimSpace(copy.NTPPool)
		copy.NTPServeCIDR = strings.TrimSpace(copy.NTPServeCIDR)
		copy.Source = strings.TrimSpace(copy.Source)
		request.Apply = &copy
	}
	return request
}

func hashRequest(request Request) (string, error) {
	data, err := json.Marshal(request)
	if err != nil {
		return "", fmt.Errorf("encode control request for idempotency: %w", err)
	}
	return hashBytes(data), nil
}

func hashString(value string) string {
	return hashBytes([]byte(value))
}

func hashBytes(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func randomJobID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate control job ID: %w", err)
	}
	return "job-" + hex.EncodeToString(value), nil
}

func cloneJob(job Job) Job {
	data, err := json.Marshal(job)
	if err != nil {
		return job
	}
	var cloned Job
	if err := json.Unmarshal(data, &cloned); err != nil {
		return job
	}
	return cloned
}
