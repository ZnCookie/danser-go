package settings

import (
	"errors"
	"testing"
	"time"
)

func TestRenameAtomicFileRetriesTransientErrors(t *testing.T) {
	origRename := renameFileFn
	origIsTransient := isTransientRenameErrFn
	origWait := renameRetryWait
	t.Cleanup(func() {
		renameFileFn = origRename
		isTransientRenameErrFn = origIsTransient
		renameRetryWait = origWait
	})

	transientErr := errors.New("sharing violation")
	permanentErr := errors.New("invalid path")

	isTransientRenameErrFn = func(err error) bool {
		return errors.Is(err, transientErr)
	}

	t.Run("succeeds after transient failures", func(t *testing.T) {
		attempts := 0
		waits := 0
		renameFileFn = func(oldpath, newpath string) error {
			attempts++
			if attempts < 3 {
				return transientErr
			}
			return nil
		}
		renameRetryWait = func(time.Duration) { waits++ }

		if err := renameAtomicFile("tmp", "target"); err != nil {
			t.Fatalf("renameAtomicFile returned %v, want nil", err)
		}
		if attempts != 3 || waits != 2 {
			t.Fatalf("attempts=%d waits=%d, want 3 and 2", attempts, waits)
		}
	})

	t.Run("does not retry permanent error", func(t *testing.T) {
		attempts := 0
		waits := 0
		renameFileFn = func(oldpath, newpath string) error {
			attempts++
			return permanentErr
		}
		renameRetryWait = func(time.Duration) { waits++ }

		err := renameAtomicFile("tmp", "target")
		if !errors.Is(err, permanentErr) {
			t.Fatalf("renameAtomicFile returned %v, want %v", err, permanentErr)
		}
		if attempts != 1 || waits != 0 {
			t.Fatalf("attempts=%d waits=%d, want 1 and 0", attempts, waits)
		}
	})

	t.Run("returns last error after exhausting retries", func(t *testing.T) {
		attempts := 0
		waits := 0
		renameFileFn = func(oldpath, newpath string) error {
			attempts++
			return transientErr
		}
		renameRetryWait = func(time.Duration) { waits++ }

		err := renameAtomicFile("tmp", "target")
		if !errors.Is(err, transientErr) {
			t.Fatalf("renameAtomicFile returned %v, want %v", err, transientErr)
		}
		wantAttempts := 1 + len(renameRetryBackoffs)
		if attempts != wantAttempts || waits != len(renameRetryBackoffs) {
			t.Fatalf("attempts=%d waits=%d, want %d and %d", attempts, waits, wantAttempts, len(renameRetryBackoffs))
		}
	})
}
