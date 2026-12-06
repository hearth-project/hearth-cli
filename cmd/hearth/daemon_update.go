package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
)

func failedBuildPath(home string) string { return filepath.Join(home, "failed-daemon-update") }

func downloadDaemonUpdate(ctx context.Context, home, server, exe string, pending client.UpdateResult) <-chan client.UpdateResult {
	done := make(chan client.UpdateResult, 1)
	go func() {
		failed, _ := os.ReadFile(failedBuildPath(home))
		r, err := client.SelfUpdateWith(home, server, exe, client.UpdateOptions{
			Context: ctx, Auto: true, Current: version, StageOnly: true, Prepared: &pending, SkipSHA: string(failed),
		})
		if err != nil {
			log.Printf("self-update: %v", err)
		}
		if r.Skipped != "" && r.Skipped != lastUpdateSkip {
			log.Printf("self-update: %s", r.Skipped)
		}
		lastUpdateSkip = r.Skipped
		done <- r
	}()
	return done
}

// Captured at process entry, before starting any subprocess. Only the daemon
// that exec'd into this image may acknowledge this particular handover.
var updateAck *os.File

const ackEnv = "HEARTH_DAEMON_UPDATE_ACK"

func takeUpdateAck() {
	value := os.Getenv(ackEnv)
	if value == "" {
		return
	}
	os.Unsetenv(ackEnv)
	pid, fdText, _ := strings.Cut(value, ":")
	fd, err := strconv.Atoi(fdText)
	if pid == strconv.Itoa(os.Getpid()) && err == nil && fd >= 3 {
		syscall.CloseOnExec(fd)
		updateAck = os.NewFile(uintptr(fd), "daemon-update-ready")
	}
}

func confirmDaemonStartup() {
	if updateAck != nil {
		updateAck.Write([]byte{'Y'})
		updateAck.Close()
		updateAck = nil
	}
}

func activateDaemonUpdate(home, exe string, r client.UpdateResult) error {
	installLock, err := client.LockUpdate(exe)
	if err != nil {
		return err
	}
	defer installLock.Close()
	current, err := os.Stat(exe)
	if err != nil {
		return err
	}
	if r.Original == nil || !os.SameFile(current, r.Original) {
		return fmt.Errorf("installed executable changed during download; checking again next time")
	}
	// Another installer put this release in place. The existing daemon still
	// owns daemon.lock if exec fails (the descriptor is close-on-exec).
	if r.OnDisk {
		return syscall.Exec(exe, os.Args, os.Environ())
	}
	dir, err := os.MkdirTemp(filepath.Dir(exe), ".hearth-handoff-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			os.RemoveAll(dir)
		}
	}()
	backup := filepath.Join(dir, "previous")
	if err := os.Link(exe, backup); err != nil {
		return err
	}
	if err := os.Link(r.Staged, filepath.Join(dir, "candidate")); err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	observer := exec.Command(backup, append([]string{"_observe-daemon-update", home, exe, r.SHA256, strconv.Itoa(os.Getpid())}, os.Args[1:]...)...)
	observer.ExtraFiles = []*os.File{installLock}
	observer.Stdin, observer.Stdout, observer.Stderr = reader, os.Stdout, os.Stderr
	observer.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := observer.Start(); err != nil {
		return err
	}
	reader.Close()
	cleanup = false // the observer owns its private recovery directory
	// dup creates an inheritable descriptor. Keep it private until just before exec.
	fd, err := syscall.Dup(int(writer.Fd()))
	if err == nil {
		defer syscall.Close(fd)
		err = os.Rename(r.Staged, exe)
	}
	if err == nil {
		env := append(os.Environ(), fmt.Sprintf("%s=%d:%d", ackEnv, os.Getpid(), fd))
		err = syscall.Exec(exe, os.Args, env)
	}
	// Exec failed: this daemon still holds its lock and serves the account.
	writer.Write([]byte{'N'})
	if e := observer.Wait(); e != nil {
		return fmt.Errorf("%w; recovery: %v", err, e)
	}
	return err
}

// This short-lived copy of the previous binary survives a bad new image.
// EOF before the daemon has loaded its session and reached its loop means
// startup failed. Restore only the exact inode that this update installed.
func observeDaemonUpdate(args []string) error {
	home, exe, digest := args[0], args[1], args[2]
	originalPID, err := strconv.Atoi(args[3])
	if err != nil || originalPID <= 1 {
		return fmt.Errorf("invalid update parent")
	}
	backup, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(backup)
	if filepath.Base(backup) != "previous" || !strings.HasPrefix(filepath.Base(dir), ".hearth-handoff-") || filepath.Dir(dir) != filepath.Dir(exe) {
		return fmt.Errorf("unexpected update observer location")
	}
	var reply [1]byte
	finished := make(chan error, 1)
	go func() { _, err := io.ReadFull(os.Stdin, reply[:]); finished <- err }()
	var readErr error
	select {
	case readErr = <-finished:
	case <-time.After(2 * time.Minute):
		// A new image that never reaches its daemon loop must not strand the
		// device. Target only our still-living parent; an orphan has ppid 1.
		if parent := os.Getppid(); parent == originalPID {
			_ = syscall.Kill(parent, syscall.SIGKILL)
		}
		readErr = <-finished
	}
	if readErr == nil && reply[0] == 'Y' {
		os.RemoveAll(dir)
		syscall.Close(3) // release inherited installation lock before refreshing skills
		if out, err := refreshSkills(exe); err != nil {
			log.Printf("skills: %v %s", err, out)
		}
		return nil
	}
	candidate, err := os.Stat(filepath.Join(dir, "candidate"))
	if err != nil {
		return err
	}
	cur, err := os.Stat(exe)
	if err != nil {
		return err
	}
	if !os.SameFile(cur, candidate) {
		return os.RemoveAll(dir)
	}
	if err := os.Rename(backup, exe); err != nil {
		return err
	}
	os.RemoveAll(dir)
	if err := os.WriteFile(failedBuildPath(home), []byte(digest), 0600); err != nil {
		log.Print(err)
	}
	log.Printf("self-update: restored previous daemon after startup failure")
	if readErr == nil {
		return nil
	}
	if client.DaemonPID(home) != 0 {
		return nil
	}
	syscall.Close(3)
	return syscall.Exec(exe, append([]string{exe}, args[4:]...), os.Environ())
}
