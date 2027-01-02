package settings

import (
	"bytes"
	"log"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestSaveCredentialsOrWarnDoesNotPanicOnReadOnlyDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions do not block file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("read-only directory permissions do not block writes as root")
	}

	cfgDir := isolateSettingsDirs(t)
	isolateCredentials(t)

	if err := os.Chmod(cfgDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0755) })

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("SaveCredentialsOrWarn panicked: %v", r)
			}
		}()

		SaveCredentialsOrWarn(true)
	}()

	if !strings.Contains(buf.String(), "WARNING: failed to save credentials file") {
		t.Fatalf("expected credentials save warning, got: %s", buf.String())
	}
}
