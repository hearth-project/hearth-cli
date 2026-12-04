package client

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDaemonSingleInstanceLock(t *testing.T) {
	home := t.TempDir()
	if pid := DaemonPID(home); pid != 0 {
		t.Fatalf("pid %d before start", pid)
	}
	f, err := LockDaemon(home)
	if err != nil {
		t.Fatal(err)
	}
	if pid := DaemonPID(home); pid != os.Getpid() {
		t.Fatalf("pid %d, want %d", pid, os.Getpid())
	}
	if _, err := LockDaemon(home); !errors.Is(err, ErrDaemonRunning) {
		t.Fatalf("second lock: %v", err)
	}
	f.Close()
	if pid := DaemonPID(home); pid != 0 {
		t.Fatalf("pid %d after release", pid)
	}
}

func TestRestartDaemonEscalatesStuckProcess(t *testing.T) {
	home := t.TempDir()
	// Use our own test binary as a mock hearth executable via GO_WANT_DAEMON_HELPER.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Spawn a fake stuck daemon that locks daemon.lock and ignores SIGTERM.
	cmd := exec.Command(exe, "-test.run=TestHelperMockDaemon")
	cmd.Env = append(os.Environ(), "GO_WANT_DAEMON_HELPER=stuck", "HEARTH_HOME="+home)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	// Wait for stuck daemon to acquire lock.
	for i := 0; i < 50 && DaemonPID(home) == 0; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	oldPID := DaemonPID(home)
	if oldPID == 0 {
		t.Fatal("stuck daemon never acquired lock")
	}
	// Fake new daemon script that invokes our test helper binary in normal mode.
	wrapper := filepath.Join(t.TempDir(), "hearth")
	script := "#!/bin/sh\nexec " + exe + " -test.run=TestHelperMockDaemon\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_WANT_DAEMON_HELPER", "normal")
	newPID, err := RestartDaemon(home, wrapper, 0, 300*time.Millisecond)
	if err != nil {
		t.Fatalf("RestartDaemon failed: %v", err)
	}
	defer StopDaemon(home, 2*time.Second)
	if newPID == 0 || newPID == oldPID {
		t.Fatalf("expected new daemon pid != %d, got %d", oldPID, newPID)
	}
	if cur := DaemonPID(home); cur == 0 || cur == oldPID {
		t.Fatalf("DaemonPID = %d, want running new daemon", cur)
	}
}

func TestScheduleDaemonRestartDetached(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, "restarted.txt")
	fakeExe := filepath.Join(t.TempDir(), "hearth")
	script := "#!/bin/sh\nprintf '%s|%s' \"$HEARTH_HOME\" \"$*\" > " + marker + "\n"
	if err := os.WriteFile(fakeExe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleDaemonRestart(home, fakeExe, 250*time.Millisecond); err != nil {
		t.Fatalf("ScheduleDaemonRestart: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(marker); err == nil && len(b) > 0 {
			got := string(b)
			if !strings.HasPrefix(got, home+"|daemon restart --delay 250ms") {
				t.Fatalf("unexpected args: %q", got)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("detached restart helper did not run")
}

func TestHelperMockDaemon(t *testing.T) {
	mode := os.Getenv("GO_WANT_DAEMON_HELPER")
	if mode == "" {
		return
	}
	home := os.Getenv("HEARTH_HOME")
	f, err := LockDaemon(home)
	if err != nil {
		os.Exit(2)
	}
	defer f.Close()
	if mode == "stuck" {
		// Ignore SIGTERM to simulate a wedged old daemon.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM)
		_ = writeFileAtomic(pidPath(home), []byte(strconv.Itoa(os.Getpid())), 0o600)
		// Block forever until SIGKILL.
		for {
			time.Sleep(time.Hour)
		}
	}
	// Normal daemon: sleep until SIGTERM.
	time.Sleep(time.Hour)
}

func TestSlidingTokenExpiryPersisted(t *testing.T) {
	en := newEnv(t)
	m := en.machine("macbook")
	// Simulate an old config.json whose local ExpiresAt fell into the past
	// while the server's sliding token is still active.
	m.Cfg.ExpiresAt = 1
	if err := SaveConfig(m.Home, m.Cfg); err != nil {
		t.Fatal(err)
	}
	// Reload engine to verify NewEngine wires OnTokenExpires.
	e, err := NewEngine(m.Home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.API.Devices(); err != nil {
		t.Fatalf("Devices: %v", err)
	}
	reloaded, err := LoadConfig(m.Home)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ExpiresAt <= time.Now().Unix() {
		t.Fatalf("expected sliding ExpiresAt to be persisted > now, got %d", reloaded.ExpiresAt)
	}
	prev := reloaded.ExpiresAt
	en.clock.add(2 * time.Hour)
	if _, err := e.API.Devices(); err != nil {
		t.Fatalf("second Devices: %v", err)
	}
	reloaded2, err := LoadConfig(m.Home)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded2.ExpiresAt <= prev {
		t.Fatalf("expected ExpiresAt to advance after 2h (%d -> %d)", prev, reloaded2.ExpiresAt)
	}
}
