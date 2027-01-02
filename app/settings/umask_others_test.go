//go:build !windows

package settings

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWriteSaveAtomicNewFileRespectsUmask(t *testing.T) {
	oldMask := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(oldMask) })

	cases := []struct {
		name string
		mask int
		want os.FileMode
	}{
		{"077", 0o077, 0o600},
		{"022", 0o022, 0o644},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prevMask := syscall.Umask(tc.mask)
			t.Cleanup(func() { syscall.Umask(prevMask) })

			target := filepath.Join(t.TempDir(), "default.json")
			if err := writeSaveAtomic(pendingSave{path: target, data: []byte("{}")}); err != nil {
				t.Fatal(err)
			}

			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != tc.want {
				t.Fatalf("new settings file mode = %04o, want %04o under umask %s", got, tc.want, tc.name)
			}
		})
	}
}

func TestCreateSaveTempForReplacementUsesPrivateMode(t *testing.T) {
	oldMask := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(oldMask) })

	tmp, err := createSaveTemp(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()

	info, err := tmp.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("temporary settings file mode = %04o, want 0600 before writing", got)
	}
}

func TestWriteSaveAtomicExistingFileKeepsModeUnderUmask(t *testing.T) {
	oldMask := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(oldMask) })

	target := filepath.Join(t.TempDir(), "default.json")
	if err := os.WriteFile(target, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0640); err != nil {
		t.Fatal(err)
	}

	if err := writeSaveAtomic(pendingSave{path: target, data: []byte(`{"General":{}}`)}); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0640 {
		t.Fatalf("existing settings file mode = %04o, want 0640", got)
	}
}
