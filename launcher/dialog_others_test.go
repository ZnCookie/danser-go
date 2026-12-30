//go:build !darwin

package launcher

import (
	"fmt"
	"testing"

	"github.com/sqweek/dialog"
)

func TestIsFileDialogErrorPlatformCancelled(t *testing.T) {
	err := fmt.Errorf("wrap: %w", dialog.ErrCancelled)
	if isFileDialogError(err) {
		t.Fatalf("isFileDialogError(%v) = true, want false", err)
	}
}
