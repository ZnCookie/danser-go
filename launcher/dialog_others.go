//go:build !darwin

package launcher

import (
	"errors"

	"github.com/sqweek/dialog"
)

const crashDialogNeedsMainLoop = false

func isPlatformDialogCancelled(err error) bool {
	return errors.Is(err, dialog.ErrCancelled)
}

func showInfoDialog(message string) {
	dialog.Message("%s", message).Info()
}

func showErrorDialog(message string) {
	dialog.Message("%s", message).Error()
}

func showCrashErrorDialog(message string, cb crashDialogCallbacks) {
	if !cb.allowDisplay() {
		return
	}
	showErrorDialog(message)
}

func showYesNoDialog(message string) bool {
	return dialog.Message("%s", message).YesNo()
}

func showErrorYesNoDialog(message string) bool {
	return dialog.Message("%s", message).ErrorYesNo()
}

func showCrashErrorYesNoDialog(message string, cb crashDialogCallbacks) bool {
	if !cb.allowDisplay() {
		return false
	}
	return showErrorYesNoDialog(message)
}

func applyDialogFilters(b *dialog.FileBuilder, filters []dialogFilter) *dialog.FileBuilder {
	for _, f := range filters {
		exts := f.extensions
		if len(exts) == 0 {
			exts = []string{"*"}
		}
		b = b.Filter(f.name, exts...)
	}

	return b
}

func showOpenFileDialog(title, startDir string, filters ...dialogFilter) (string, error) {
	return applyDialogFilters(dialog.File(), filters).Title(title).SetStartDir(startDir).Load()
}

func showOpenFilesDialog(title, startDir string, filters ...dialogFilter) ([]string, error) {
	return applyDialogFilters(dialog.File(), filters).Title(title).SetStartDir(startDir).LoadMultiple()
}

func showOpenDirectoryDialog(title, startDir string) (string, error) {
	return dialog.Directory().Title(title).SetStartDir(startDir).Browse()
}

func showOpenFileDialogOrAsync(title, startDir string, _ func(string, error), filters ...dialogFilter) (string, error) {
	return showOpenFileDialog(title, startDir, filters...)
}

func showOpenFilesDialogOrAsync(title, startDir string, _ func([]string, error), filters ...dialogFilter) ([]string, error) {
	return showOpenFilesDialog(title, startDir, filters...)
}

func showOpenDirectoryDialogOrAsync(title, startDir string, _ func(string, error)) (string, error) {
	return showOpenDirectoryDialog(title, startDir)
}
