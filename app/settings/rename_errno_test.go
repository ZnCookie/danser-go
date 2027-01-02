package settings

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestTransientRenameErrnoClassification(t *testing.T) {
	cases := []struct {
		name  string
		errno syscall.Errno
		want  bool
	}{
		{"sharing violation is transient", winErrorSharingViolation, true},
		{"lock violation is transient", winErrorLockViolation, true},
		{"access denied is transient", winErrorAccessDenied, true},
		{"other errno is not transient", syscall.Errno(2), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientRenameErrno(tc.errno); got != tc.want {
				t.Fatalf("isTransientRenameErrno(%d) = %v, want %v", tc.errno, got, tc.want)
			}
		})
	}
}

func TestClassifyRenameErrorUnwrapsErrno(t *testing.T) {
	sharing := &os.LinkError{Op: "rename", Old: "old", New: "new", Err: winErrorSharingViolation}
	if !classifyRenameError(sharing) {
		t.Fatal("classifyRenameError did not recognize a wrapped sharing violation")
	}

	locked := errors.Join(errors.New("rename failed"), winErrorLockViolation)
	if !classifyRenameError(locked) {
		t.Fatal("classifyRenameError did not recognize a joined lock violation")
	}

	denied := &os.LinkError{Op: "rename", Old: "old", New: "new", Err: winErrorAccessDenied}
	if !classifyRenameError(denied) {
		t.Fatal("classifyRenameError did not recognize a wrapped access denied error")
	}

	if classifyRenameError(nil) {
		t.Fatal("classifyRenameError(nil) = true, want false")
	}
	if classifyRenameError(errors.New("plain error")) {
		t.Fatal("classifyRenameError treated a plain error as transient")
	}
	if classifyRenameError(os.ErrPermission) {
		t.Fatal("classifyRenameError treated os.ErrPermission as transient")
	}
}
