package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	storeFileName = "jobs.json"
	auditFileName = "audit.jsonl"
	maxStoreBytes = 8 << 20
)

type storedRecord struct {
	Job             Job     `json:"job"`
	Request         Request `json:"request"`
	IdempotencyHash string  `json:"idempotency_hash"`
	RequestHash     string  `json:"request_hash"`
}

type diskState struct {
	SchemaVersion string                  `json:"schema_version"`
	Records       map[string]storedRecord `json:"records"`
}

type fileStore struct {
	directory string
	statePath string
	auditPath string
}

type auditEntry struct {
	Timestamp       time.Time `json:"timestamp"`
	JobID           string    `json:"job_id"`
	Operation       Operation `json:"operation"`
	Status          JobStatus `json:"status"`
	DryRun          bool      `json:"dry_run"`
	Role            string    `json:"role,omitempty"`
	IdempotencyHash string    `json:"idempotency_hash"`
	RequestHash     string    `json:"request_hash"`
	Error           string    `json:"error,omitempty"`
}

func newFileStore(directory string) (*fileStore, map[string]storedRecord, error) {
	directory = filepath.Clean(directory)
	if !filepath.IsAbs(directory) || directory == string(filepath.Separator) {
		return nil, nil, errors.New("control state directory must be an absolute dedicated directory")
	}
	if err := ensurePrivateDirectory(directory); err != nil {
		return nil, nil, err
	}
	store := &fileStore{
		directory: directory,
		statePath: filepath.Join(directory, storeFileName),
		auditPath: filepath.Join(directory, auditFileName),
	}
	records, err := store.load()
	if err != nil {
		return nil, nil, err
	}
	if err := store.ensureAuditFile(); err != nil {
		return nil, nil, err
	}
	return store, records, nil
}

func ensurePrivateDirectory(path string) error {
	info, err := os.Lstat(path)
	switch {
	case os.IsNotExist(err):
		if err := os.MkdirAll(path, 0o700); err != nil {
			return fmt.Errorf("create control state directory: %w", err)
		}
		info, err = os.Lstat(path)
	case err != nil:
		return fmt.Errorf("inspect control state directory: %w", err)
	}
	if err != nil {
		return fmt.Errorf("inspect control state directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("control state path must be a directory")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("control state directory %s must use owner-only permissions", path)
	}
	return nil
}

func (s *fileStore) load() (map[string]storedRecord, error) {
	info, err := os.Lstat(s.statePath)
	if os.IsNotExist(err) {
		return make(map[string]storedRecord), nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect control job store: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("control job store must be a private regular file")
	}
	file, err := os.Open(s.statePath)
	if err != nil {
		return nil, fmt.Errorf("open control job store: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, maxStoreBytes+1))
	var state diskState
	if err := decoder.Decode(&state); err != nil {
		return nil, fmt.Errorf("decode control job store: %w", err)
	}
	if state.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("unsupported control job store schema %q", state.SchemaVersion)
	}
	if state.Records == nil {
		state.Records = make(map[string]storedRecord)
	}
	return state.Records, nil
}

func (s *fileStore) save(records map[string]storedRecord) error {
	temp, err := os.CreateTemp(s.directory, ".jobs-*.tmp")
	if err != nil {
		return fmt.Errorf("create control job store temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("protect control job store temporary file: %w", err)
	}
	encoder := json.NewEncoder(temp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(diskState{
		SchemaVersion: SchemaVersion,
		Records:       records,
	}); err != nil {
		_ = temp.Close()
		return fmt.Errorf("encode control job store: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync control job store: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close control job store: %w", err)
	}
	if err := os.Rename(tempPath, s.statePath); err != nil {
		return fmt.Errorf("replace control job store: %w", err)
	}
	return syncDirectory(s.directory)
}

func (s *fileStore) ensureAuditFile() error {
	info, err := os.Lstat(s.auditPath)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return errors.New("control audit log must be a private regular file")
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("inspect control audit log: %w", err)
	}
	file, err := os.OpenFile(s.auditPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create control audit log: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync control audit log: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close control audit log: %w", err)
	}
	return syncDirectory(s.directory)
}

func (s *fileStore) appendAudit(entry auditEntry) error {
	info, err := os.Lstat(s.auditPath)
	if err != nil {
		return fmt.Errorf("inspect control audit log: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("control audit log must be a private regular file")
	}
	file, err := os.OpenFile(s.auditPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open control audit log: %w", err)
	}
	writer := bufio.NewWriter(file)
	if err := json.NewEncoder(writer).Encode(entry); err != nil {
		_ = file.Close()
		return fmt.Errorf("encode control audit entry: %w", err)
	}
	if err := writer.Flush(); err != nil {
		_ = file.Close()
		return fmt.Errorf("flush control audit entry: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync control audit entry: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close control audit entry: %w", err)
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open control state directory for sync: %w", err)
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil {
		return fmt.Errorf("sync control state directory: %w", err)
	}
	return nil
}
