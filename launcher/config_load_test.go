package launcher

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func resolvedTempDir(t *testing.T) string {
	t.Helper()

	dir := os.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}

	return abs
}

func isWithinDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}

	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// initTempConfigDir points env at the test binary's temporary directory and
// refuses to run when that directory is not under the system temporary
// directory, so the test can never create settings directories in the
// repository or in the user's config directory.
func initTempConfigDir(t *testing.T) {
	t.Helper()

	tmp := resolvedTempDir(t)

	execDir := env.GetExecDir()
	if !isWithinDir(execDir, tmp) {
		t.Fatalf("test executable directory %q is not under the temporary directory %q; refusing to create settings directories", execDir, tmp)
	}

	env.Init("danser")

	if cfgDir := env.ConfigDir(); !isWithinDir(cfgDir, tmp) {
		t.Fatalf("env.ConfigDir() = %q, want a directory under %q", cfgDir, tmp)
	}
}

func TestLoadConfigReportsInvalidProfile(t *testing.T) {
	initTempConfigDir(t)

	const name = "review-invalid-profile"
	path := filepath.Join(env.ConfigDir(), name+".json")
	if err := os.WriteFile(path, []byte(`{"General": `), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })

	l := &launcher{}
	cfg, err := l.loadConfig(name)
	if cfg != nil || err == nil || !strings.Contains(err.Error(), "Failed to parse") {
		t.Fatalf("loadConfig() = (cfg %v, err %v), want (nil, Failed to parse error)", cfg, err)
	}
}

// JSON null sections are repaired, so a hand-edited or partially written
// profile loads with its remaining values intact and without rewriting the file.
func TestLoadConfigRepairsNullSection(t *testing.T) {
	initTempConfigDir(t)

	const name = "review-null-section"
	path := filepath.Join(env.ConfigDir(), name+".json")
	body := []byte(`{"General": null, "Graphics": {"Width": 1234}}`)
	if err := os.WriteFile(path, body, 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })

	l := &launcher{}
	cfg, err := l.loadConfig(name)
	if err != nil || cfg == nil {
		t.Fatalf("loadConfig() = (cfg %v, err %v), want a repaired config", cfg, err)
	}
	if cfg.General == nil {
		t.Fatal("null General section was not repaired")
	}
	if cfg.Graphics == nil || cfg.Graphics.Width != 1234 {
		t.Fatalf("Graphics.Width = %v, want the value 1234 preserved", cfg.Graphics.Width)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, body) {
		t.Fatalf("loadConfig rewrote the profile file: %q", after)
	}
}

func TestLoadConfigWithDefaultFallback(t *testing.T) {
	selectedCfg := &settings.Config{}
	defaultCfg := &settings.Config{}
	selectedErr := errors.New("selected profile is broken")
	defaultErr := errors.New("default profile is broken")

	t.Run("selected profile loads", func(t *testing.T) {
		calls := []string{}
		cfg, selected, err := loadConfigWithDefaultFallback("custom", func(name string) (*settings.Config, error) {
			calls = append(calls, name)
			return selectedCfg, nil
		})

		if cfg != selectedCfg || selected != nil || err != nil {
			t.Fatalf("loadConfigWithDefaultFallback() = (%v, %v, %v), want the selected config", cfg, selected, err)
		}
		if !slices.Equal(calls, []string{"custom"}) {
			t.Fatalf("loaded profiles = %v, want [custom]", calls)
		}
	})

	t.Run("selected profile falls back to default", func(t *testing.T) {
		calls := []string{}
		cfg, selected, err := loadConfigWithDefaultFallback("custom", func(name string) (*settings.Config, error) {
			calls = append(calls, name)
			if name == "custom" {
				return nil, selectedErr
			}
			return defaultCfg, nil
		})

		if cfg != defaultCfg || !errors.Is(selected, selectedErr) || err != nil {
			t.Fatalf("loadConfigWithDefaultFallback() = (%v, %v, %v), want the default config after a selected failure", cfg, selected, err)
		}
		if !slices.Equal(calls, []string{"custom", "default"}) {
			t.Fatalf("loaded profiles = %v, want [custom default]", calls)
		}
	})

	t.Run("failed default profile is fatal", func(t *testing.T) {
		calls := []string{}
		cfg, selected, err := loadConfigWithDefaultFallback("default", func(name string) (*settings.Config, error) {
			calls = append(calls, name)
			return nil, defaultErr
		})

		if cfg != nil || !errors.Is(selected, defaultErr) || !errors.Is(err, defaultErr) {
			t.Fatalf("loadConfigWithDefaultFallback() = (%v, %v, %v), want the default load error", cfg, selected, err)
		}
		if !slices.Equal(calls, []string{"default"}) {
			t.Fatalf("loaded profiles = %v, want [default]", calls)
		}
	})

	t.Run("selected and default failures are both reported", func(t *testing.T) {
		calls := []string{}
		cfg, selected, err := loadConfigWithDefaultFallback("custom", func(name string) (*settings.Config, error) {
			calls = append(calls, name)
			if name == "custom" {
				return nil, selectedErr
			}
			return nil, defaultErr
		})

		if cfg != nil || !errors.Is(selected, selectedErr) || !errors.Is(err, defaultErr) {
			t.Fatalf("loadConfigWithDefaultFallback() = (%v, %v, %v), want both errors", cfg, selected, err)
		}
		if !slices.Equal(calls, []string{"custom", "default"}) {
			t.Fatalf("loaded profiles = %v, want [custom default]", calls)
		}
	})
}
