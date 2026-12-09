// Package notify schedules the end-of-target notification outside the process.
//
// Nothing ticks in Projectdoro, so a transient systemd user timer is created
// when a block starts and cancelled when it pauses or ends (ADR-0003).
package notify

import (
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Scheduler owns external timers.
type Scheduler interface {
	Schedule(unit string, after time.Duration, blockID string) error
	Cancel(unit string) error
}

// Notifier delivers a desktop notification.
type Notifier interface {
	Send(title, body string) error
}

// UnitFor is a unique systemd unit name for one scheduling of a block. The
// name changes on every (re)schedule: the timer that is currently firing still
// exists as a unit, so reusing its name would fail with "unit already exists".
func UnitFor(blockID string) string {
	return fmt.Sprintf("projectdoro-%s-%d", blockID, time.Now().UnixNano())
}

// Systemd schedules one-shot user timers.
type Systemd struct {
	// Exe is the absolute path of the pd binary. The user manager has its own
	// PATH, so relying on "pd" would be a coin flip.
	Exe string
	// Args are global flags repeated in the timer command so the notify hook
	// reads the same config and database as the process that started the block.
	Args []string
}

// Schedule starts a transient timer that runs "pd notify <blockID>".
func (s Systemd) Schedule(unit string, after time.Duration, blockID string) error {
	secs := int((after + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	args := []string{"--user", "--collect", "--unit=" + unit, fmt.Sprintf("--on-active=%ds", secs), s.Exe}
	args = append(args, s.Args...)
	args = append(args, "notify", blockID)
	cmd := exec.Command("systemd-run", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("systemd-run: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Cancel stops the timer if it is still pending.
func (s Systemd) Cancel(unit string) error {
	if unit == "" {
		return nil
	}
	cmd := exec.Command("systemctl", "--user", "stop", unit+".timer")
	out, err := cmd.CombinedOutput()
	if err != nil {
		// A timer that already fired is gone; that is not a failure.
		for _, gone := range []string{"not loaded", "not found", "could not be found", "No such file"} {
			if strings.Contains(string(out), gone) {
				return nil
			}
		}
		return fmt.Errorf("systemctl stop: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// NoopSchedule is used when notifications are disabled.
type NoopSchedule struct{}

func (NoopSchedule) Schedule(string, time.Duration, string) error { return nil }
func (NoopSchedule) Cancel(string) error                          { return nil }

// Desktop sends notifications with notify-send, or with a configured command.
type Desktop struct {
	// Command receives the title and body as its last two arguments.
	Command string
}

func (d Desktop) Send(title, body string) error {
	if d.Command != "" {
		cmd := exec.Command("sh", "-c", d.Command+` "$1" "$2"`, "sh", title, body)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("notify command: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if out, err := exec.Command("notify-send", "-a", "Projectdoro", title, body).CombinedOutput(); err != nil {
		return fmt.Errorf("notify-send: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// NoopNotifier drops notifications.
type NoopNotifier struct{}

func (NoopNotifier) Send(string, string) error { return nil }
