package settings

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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

func TestRenameAtomicFileRetriesWrappedAccessDenied(t *testing.T) {
	origRename := renameFileFn
	origIsTransient := isTransientRenameErrFn
	origWait := renameRetryWait
	t.Cleanup(func() {
		renameFileFn = origRename
		isTransientRenameErrFn = origIsTransient
		renameRetryWait = origWait
	})

	// classifyRenameError is platform-independent, so this exercises the
	// Windows access-denied classification on every host.
	isTransientRenameErrFn = classifyRenameError

	attempts := 0
	waits := 0
	renameFileFn = func(oldpath, newpath string) error {
		attempts++
		if attempts == 1 {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: winErrorAccessDenied}
		}
		return nil
	}
	renameRetryWait = func(time.Duration) { waits++ }

	if err := renameAtomicFile("tmp", "target"); err != nil {
		t.Fatalf("renameAtomicFile returned %v, want nil", err)
	}
	if attempts != 2 || waits != 1 {
		t.Fatalf("attempts=%d waits=%d, want 2 and 1", attempts, waits)
	}
}

func TestWriteSaveAtomicRechecksBeforeRenameOnRetry(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "default.json")
	initial := []byte(`{"General":{}}`)
	if err := os.WriteFile(target, initial, 0644); err != nil {
		t.Fatal(err)
	}

	origRename := renameFileFn
	origIsTransient := isTransientRenameErrFn
	origWait := renameRetryWait
	t.Cleanup(func() {
		renameFileFn = origRename
		isTransientRenameErrFn = origIsTransient
		renameRetryWait = origWait
	})

	transientErr := errors.New("sharing violation")
	isTransientRenameErrFn = func(err error) bool {
		return errors.Is(err, transientErr)
	}
	renameRetryWait = func(time.Duration) {}

	editorData := []byte(`{"General":{"OsuSkinsDir":"edited-by-editor"}}`)
	guardCalls := 0
	beforeRename := func(string) error {
		guardCalls++
		onDisk, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if !bytes.Equal(onDisk, initial) {
			return errDiskChangedDuringReload
		}
		return nil
	}

	renameCalls := 0
	renameFileFn = func(oldpath, newpath string) error {
		renameCalls++
		if renameCalls == 1 {
			// The external editor replaces the file during the retry backoff
			// and releases it before the next attempt.
			if err := os.WriteFile(newpath, editorData, 0644); err != nil {
				return err
			}
			return transientErr
		}
		return os.Rename(oldpath, newpath)
	}

	save := pendingSave{
		path:     target,
		data:     []byte(`{"General":{"OsuSkinsDir":"stale-normalized"}}`),
		baseline: initial,
	}
	err := writeSaveAtomicChecked(save, beforeRename)
	if !errors.Is(err, errDiskChangedDuringReload) {
		t.Fatalf("writeSaveAtomicChecked returned %v, want %v", err, errDiskChangedDuringReload)
	}
	if guardCalls != 2 {
		t.Fatalf("beforeRename calls = %d, want 2 (initial attempt and retry)", guardCalls)
	}
	if renameCalls != 1 {
		t.Fatalf("rename attempts = %d, want 1 (retry aborted by guard)", renameCalls)
	}

	final, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(final, editorData) {
		t.Fatalf("editor content was overwritten: got %s, want %s", final, editorData)
	}
}
