package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"projectdoro/internal/config"
)

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaults(t *testing.T) {
	cfg, err := config.Load(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Target != 25 || cfg.BreakTarget != 5 || cfg.GridDays != 14 {
		t.Errorf("defaults = %+v", cfg)
	}
	if !cfg.AutoAdvance {
		t.Error("auto_advance should default to true")
	}
	if cfg.Icons.Running != "\uf04b" || cfg.Icons.Break != "\uf0f4" {
		t.Errorf("icons = %+v", cfg.Icons)
	}
	if !cfg.Notify.Enabled || len(cfg.Notify.Events) != 4 {
		t.Errorf("notify = %+v", cfg.Notify)
	}
}

func TestAutoAdvanceCanBeTurnedOff(t *testing.T) {
	cfg, err := config.Load(write(t, "auto_advance = false\n"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AutoAdvance {
		t.Error("auto_advance = false was ignored")
	}
}

func TestFileOverridesDefaults(t *testing.T) {
	path := write(t, `
target = 45
break_target = 10
grid_days = 7

[notify]
enabled = false
events = ["start"]

[icons]
running = ">"
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Target != 45 || cfg.BreakTarget != 10 || cfg.GridDays != 7 {
		t.Errorf("file values = %+v", cfg)
	}
	if cfg.Notify.Enabled {
		t.Error("notify should be disabled")
	}
	if got := cfg.Icons.Running; got != ">" {
		t.Errorf("running icon = %q", got)
	}
	if got := cfg.Icons.Break; got != "\uf0f4" {
		t.Errorf("unspecified icon should fall back to default, got %q", got)
	}
}

func TestEnvBeatsFile(t *testing.T) {
	path := write(t, "target = 45\n")
	t.Setenv("PD_TARGET", "90")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Target != 90 {
		t.Errorf("target = %d, want 90 from PD_TARGET", cfg.Target)
	}
}

func TestUnknownKeyIsRejected(t *testing.T) {
	path := write(t, "targett = 45\n")
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "targett") {
		t.Fatalf("err = %v, want an unknown key error", err)
	}
}

func TestValidation(t *testing.T) {
	if _, err := config.Load(write(t, "grid_days = 0\n")); err == nil {
		t.Error("grid_days = 0 should be rejected")
	}
	if _, err := config.Load(write(t, "target = -1\n")); err == nil {
		t.Error("negative target should be rejected")
	}
}

func TestDBPathPrecedence(t *testing.T) {
	cfg := config.Default()
	if got := config.DBPath(cfg, "/tmp/flag.db"); got != "/tmp/flag.db" {
		t.Errorf("flag path = %q", got)
	}
	cfg.DBPath = "/tmp/config.db"
	if got := config.DBPath(cfg, ""); got != "/tmp/config.db" {
		t.Errorf("config path = %q", got)
	}
	cfg.DBPath = ""
	if got := config.DBPath(cfg, ""); !strings.HasSuffix(got, filepath.Join("projectdoro", "projectdoro.db")) {
		t.Errorf("xdg path = %q", got)
	}
}
