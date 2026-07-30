package apply

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
)

const DefaultMutationLockPath = "/run/lock/time-sync-cli.lock"

var ErrMutationInProgress = errors.New("another time-sync configuration mutation is already running")

func acquireMutationLock(path string) (func(), error) {
	fd, err := syscall.Open(
		path,
		syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW,
		0o600,
	)
	if err != nil {
		return nil, fmt.Errorf("open mutation lock: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	closeOnError := func(err error) (func(), error) {
		_ = file.Close()
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return closeOnError(fmt.Errorf("inspect mutation lock: %w", err))
	}
	if !info.Mode().IsRegular() {
		return closeOnError(errors.New("mutation lock must be a regular file"))
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Geteuid() {
		return closeOnError(errors.New("mutation lock owner must match the process user"))
	}
	if err := file.Chmod(0o600); err != nil {
		return closeOnError(fmt.Errorf("protect mutation lock: %w", err))
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return closeOnError(ErrMutationInProgress)
		}
		return closeOnError(fmt.Errorf("lock mutation file: %w", err))
	}
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			_ = syscall.Flock(fd, syscall.LOCK_UN)
			_ = file.Close()
		})
	}
	return release, nil
}

// WithMutationLock serializes one configuration operation across processes.
func WithMutationLock(operation func() error) error {
	if operation == nil {
		return errors.New("configuration mutation operation is required")
	}
	release, err := acquireMutationLock(DefaultMutationLockPath)
	if err != nil {
		return fmt.Errorf("acquire configuration mutation lock: %w", err)
	}
	defer release()
	return operation()
}
