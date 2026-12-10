package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliHarness runs the real CLI against a throwaway database with
// notifications disabled, and captures what it printed.
type cliHarness struct {
	t    *testing.T
	db   string
	args []string
}

func newCLI(t *testing.T) *cliHarness {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	body := "target = 1\nbreak_target = 1\ngrid_days = 3\n\n[notify]\nenabled = false\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return &cliHarness{t: t, db: filepath.Join(dir, "test.db"), args: []string{"--db", filepath.Join(dir, "test.db"), "--config", cfg}}
}

// run executes a command and returns its exit code and combined output.
func (h *cliHarness) run(args ...string) (int, string) {
	h.t.Helper()

	oldOut, oldErr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		h.t.Fatal(err)
	}
	os.Stdout, os.Stderr = w, w
	code := run(append(append([]string{}, h.args...), args...))
	w.Close()
	os.Stdout, os.Stderr = oldOut, oldErr

	out, _ := io.ReadAll(r)
	return code, string(out)
}

func TestCLILifecycle(t *testing.T) {
	h := newCLI(t)

	code, out := h.run("start", "-p", "api")
	if code != 0 || !strings.Contains(out, "\uf04b") || !strings.Contains(out, "api") {
		t.Fatalf("start: exit %d, output %q", code, out)
	}

	if code, out := h.run("start", "-p", "web"); code != 1 || !strings.Contains(out, "already active") {
		t.Fatalf("second start: exit %d, output %q", code, out)
	}

	if code, out := h.run("pause"); code != 0 || !strings.Contains(out, "\uf04c") {
		t.Fatalf("pause: exit %d, output %q", code, out)
	}

	if code, out := h.run("break"); code != 1 || !strings.Contains(out, "pd end") {
		t.Fatalf("break while active: exit %d, output %q", code, out)
	}

	if code, out := h.run("end"); code != 0 || !strings.Contains(out, "ended api") {
		t.Fatalf("end: exit %d, output %q", code, out)
	}

	if code, out := h.run("break"); code != 0 || !strings.Contains(out, "\uf0f4") {
		t.Fatalf("break: exit %d, output %q", code, out)
	}
	if code, _ := h.run("end"); code != 0 {
		t.Fatalf("ending a break failed")
	}
}

func TestCLIReportAndStatus(t *testing.T) {
	h := newCLI(t)
	if code, _ := h.run("start", "-p", "api"); code != 0 {
		t.Fatal("start failed")
	}
	if code, _ := h.run("end"); code != 0 {
		t.Fatal("end failed")
	}

	if code, out := h.run("report", "--json"); code != 0 || !strings.Contains(out, `"project": "api"`) {
		t.Fatalf("report --json: exit %d, output %q", code, out)
	}
	if code, out := h.run("report"); code != 0 || !strings.Contains(out, "project") {
		t.Fatalf("report: exit %d, output %q", code, out)
	}
	if code, out := h.run("status"); code != 0 || !strings.Contains(out, "idle") {
		t.Fatalf("status: exit %d, output %q", code, out)
	}
	if code, out := h.run("status", "--label"); code != 0 || !strings.Contains(out, "\uf017") || !strings.Contains(out, "0:00") {
		t.Fatalf("status --label: exit %d, output %q", code, out)
	}
}

func TestCLIProjectCommands(t *testing.T) {
	h := newCLI(t)
	if code, _ := h.run("start", "-p", "api"); code != 0 {
		t.Fatal("start failed")
	}
	if code, _ := h.run("end"); code != 0 {
		t.Fatal("end failed")
	}

	if code, out := h.run("project", "ls"); code != 0 || !strings.Contains(out, "api") {
		t.Fatalf("project ls: exit %d, output %q", code, out)
	}
	if code, out := h.run("project", "rename", "api", "api-v2"); code != 0 {
		t.Fatalf("rename: exit %d, output %q", code, out)
	}
	if code, out := h.run("project", "archive", "api-v2"); code != 0 {
		t.Fatalf("archive: exit %d, output %q", code, out)
	}
	if code, out := h.run("project", "ls"); code != 0 || !strings.Contains(out, "api-v2 (archived)") {
		t.Fatalf("archived listing: exit %d, output %q", code, out)
	}
	if code, out := h.run("start", "-p", "api-v2"); code != 1 || !strings.Contains(out, "archived") {
		t.Fatalf("start archived: exit %d, output %q", code, out)
	}
}

func TestCLIUsageErrors(t *testing.T) {
	h := newCLI(t)

	if code, out := h.run("nonsense"); code != 2 || !strings.Contains(out, "usage") {
		t.Fatalf("unknown command: exit %d, output %q", code, out)
	}
	if code, _ := h.run("start"); code != 2 {
		t.Fatalf("start without a project should exit 2")
	}
	if code, out := h.run("end"); code != 1 || !strings.Contains(out, "no active block") {
		t.Fatalf("end with nothing running: exit %d, output %q", code, out)
	}
	if code, _ := h.run("nonsense", "--help"); code != 2 {
		t.Fatalf("flags before an unknown command should exit 2")
	}
}

func TestCLINotifyUnknownBlockIsSilent(t *testing.T) {
	h := newCLI(t)
	if code, out := h.run("notify", "does-not-exist"); code != 0 {
		t.Fatalf("notify for an unknown block: exit %d, output %q", code, out)
	}
}
