// Package clock provides the two clocks Projectdoro measures with.
//
// Wall time places a span in the calendar; the monotonic clock measures how
// long it lasted. On Linux CLOCK_MONOTONIC does not advance while the machine
// is suspended, which is what makes a closed lid stop measurement without any
// process watching for it (ADR-0004).
package clock

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	clockRealtime  = 0
	clockMonotonic = 1
	clockBoottime  = 7
)

// Clock is the time source every layer depends on. Tests inject Fake.
type Clock interface {
	// Now returns wall time in UTC.
	Now() time.Time
	// Mono returns CLOCK_MONOTONIC in nanoseconds.
	Mono() int64
	// Boottime returns CLOCK_BOOTTIME in nanoseconds. Unlike Mono it keeps
	// advancing while the machine is suspended, so the difference between the
	// two is the time spent asleep (ADR-0006).
	Boottime() int64
	// BootID identifies the current boot session. It changes on reboot and
	// makes a monotonic delta comparable across processes.
	BootID() string
}

// System is the real clock.
type System struct {
	bootID  string
	useWall bool // set when CLOCK_MONOTONIC is unavailable
}

// NewSystem reads boot identity once. The value is stable for the boot.
func NewSystem() *System {
	if _, err := mono(); err != nil {
		return &System{bootID: readBootID(), useWall: true}
	}
	return &System{bootID: readBootID()}
}

func (s *System) Now() time.Time { return time.Now().UTC() }

func (s *System) Mono() int64 {
	ns, err := mono()
	if err != nil {
		// Degraded mode: wall time cannot detect suspends, but durations stay
		// monotonic enough to be usable.
		return time.Now().UnixNano()
	}
	return ns
}

func (s *System) Boottime() int64 {
	ns, err := clockGet(clockBoottime)
	if err != nil {
		// Degraded mode: wall time advances through suspend identically to
		// itself, so the gap is zero and no pause is inferred.
		return time.Now().UnixNano()
	}
	return ns
}

func (s *System) BootID() string { return s.bootID }

func mono() (int64, error) { return clockGet(clockMonotonic) }

func clockGet(id int32) (int64, error) {
	var ts syscall.Timespec
	_, _, errno := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, uintptr(id), uintptr(unsafe.Pointer(&ts)), 0)
	if errno != 0 {
		return 0, errno
	}
	return ts.Nano(), nil
}

func readBootID() string {
	if b, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		if id := strings.TrimSpace(string(b)); id != "" {
			return id
		}
	}
	// Fallback: boot time from /proc/stat, distinct per boot.
	if f, err := os.Open("/proc/stat"); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "btime ") {
				return "btime-" + strings.TrimSpace(strings.TrimPrefix(sc.Text(), "btime "))
			}
		}
	}
	return "unknown-boot"
}

// Fake is a controllable clock for tests.
type Fake struct {
	WallTime time.Time
	MonoNs   int64
	BootNs   int64
	Boot     string
}

// NewFake starts a fake clock at t on boot "boot-1".
func NewFake(t time.Time) *Fake {
	return &Fake{WallTime: t.UTC(), MonoNs: 0, BootNs: 0, Boot: "boot-1"}
}

func (f *Fake) Now() time.Time { return f.WallTime }

func (f *Fake) Mono() int64 { return f.MonoNs }

func (f *Fake) Boottime() int64 { return f.BootNs }

func (f *Fake) BootID() string { return f.Boot }

// Advance moves all three clocks forward: ordinary running time.
func (f *Fake) Advance(d time.Duration) {
	f.WallTime = f.WallTime.Add(d)
	f.MonoNs += d.Nanoseconds()
	f.BootNs += d.Nanoseconds()
}

// Suspend moves wall and boot time forward but not the monotonic clock: the
// machine slept.
func (f *Fake) Suspend(d time.Duration) {
	f.WallTime = f.WallTime.Add(d)
	f.BootNs += d.Nanoseconds()
}

// Reboot starts a new boot session; both monotonic clocks restart.
func (f *Fake) Reboot(bootID string) {
	f.Boot = bootID
	f.MonoNs = 0
	f.BootNs = 0
}

func (f *Fake) String() string {
	return fmt.Sprintf("%s mono=%d boottime=%d boot=%s", f.WallTime.Format(time.RFC3339), f.MonoNs, f.BootNs, f.Boot)
}
