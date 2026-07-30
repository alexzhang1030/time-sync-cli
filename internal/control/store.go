package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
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
	if err := requireEffectiveOwner(info, "control state directory"); err != nil {
		return err
	}
	if info.Mode().Perm() != 0o700 {
		return fmt.Errorf("control state directory %s must use mode 0700", path)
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
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return nil, errors.New("control job store must be a regular file with mode 0600")
	}
	if err := requireEffectiveOwner(info, "control job store"); err != nil {
		return nil, err
	}
	if info.Size() > maxStoreBytes {
		return nil, errors.New("control job store exceeds 8 MiB")
	}
	file, err := os.Open(s.statePath)
	if err != nil {
		return nil, fmt.Errorf("open control job store: %w", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect opened control job store: %w", err)
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("control job store changed while opening")
	}
	decoder := json.NewDecoder(io.LimitReader(file, maxStoreBytes+1))
	var state diskState
	if err := decoder.Decode(&state); err != nil {
		return nil, fmt.Errorf("decode control job store: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("control job store must contain one JSON object")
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
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			return errors.New("control audit log must be a regular file with mode 0600")
		}
		if err := requireEffectiveOwner(info, "control audit log"); err != nil {
			return err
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
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return errors.New("control audit log must be a regular file with mode 0600")
	}
	if err := requireEffectiveOwner(info, "control audit log"); err != nil {
		return err
	}
	file, err := os.OpenFile(s.auditPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open control audit log: %w", err)
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("inspect opened control audit log: %w", err)
	}
	if !os.SameFile(info, opened) {
		_ = file.Close()
		return errors.New("control audit log changed while opening")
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

func requireEffectiveOwner(info os.FileInfo, description string) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("inspect %s ownership", description)
	}
	if int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("%s owner must match the control process user", description)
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
