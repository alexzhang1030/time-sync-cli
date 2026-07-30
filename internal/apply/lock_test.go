package apply

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestMutationLockSerializesProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mutation.lock")
	release, err := acquireMutationLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	if _, err := acquireMutationLock(path); !errors.Is(err, ErrMutationInProgress) {
		t.Fatalf("second lock error = %v", err)
	}

	release()
	nextRelease, err := acquireMutationLock(path)
	if err != nil {
		t.Fatal(err)
	}
	nextRelease()
}

func TestWithMutationLockRequiresOperation(t *testing.T) {
	if err := WithMutationLock(nil); err == nil {
		t.Fatal("nil mutation operation accepted")
	}
}
