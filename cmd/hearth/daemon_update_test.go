package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/server"
)

// Exercise exec and rollback with real daemon processes. The bad build starts
// but exits before acknowledging startup. The next release must still install.
func TestDaemonReleaseHandoff(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two daemon binaries")
	}
	dir := t.TempDir()
	build := func(v string) string {
		p := filepath.Join(dir, "hearth-"+v)
		if out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+v, "-o", p, ".").CombinedOutput(); err != nil {
			t.Fatalf("build: %v %s", err, out)
		}
		return p
	}
	exe, next := build("1.0.0"), build("1.0.2")
	good, err := os.ReadFile(next)
	if err != nil {
		t.Fatal(err)
	}
	bad := []byte("#!/bin/sh\nexit 19\n")
	badSHA := fmt.Sprintf("%x", sha256.Sum256(bad))
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	srv, err := server.New(server.Config{DataDir: t.TempDir(), AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	var publishGood atomic.Bool
	var downloads atomic.Int32
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, v := bad, "1.0.1"
		if publishGood.Load() {
			data, v = good, "1.0.2"
		}
		switch r.URL.Path {
		case "/v1/dist":
			json.NewEncoder(w).Encode(map[string]any{"version": v, "binaries": map[string]string{client.PlatformBinary(): fmt.Sprintf("%x", sha256.Sum256(data))}})
		case "/download/" + client.PlatformBinary():
			downloads.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.Write(data)
		default:
			srv.ServeHTTP(w, r)
		}
	}))
	defer ts.Close()
	home := t.TempDir()
	invite, err := srv.CreateInvite(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	email, pw := "update@example.org", []byte("local fixture passphrase")
	if _, err := client.Register(home, ts.URL, email, pw, invite); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(home, ts.URL, email, pw, "update-test"); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSSHHere(home, false); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.Create(filepath.Join(dir, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	child := exec.Command(exe, "daemon", "--interval", "150ms", "--update-interval", "800ms")
	isolated := t.TempDir()
	child.Env = []string{"PATH=/bin:/usr/bin", "HOME=" + isolated, "HEARTH_HOME=" + home, "HEARTH_CREDENTIAL_STORE=file", "HEARTH_NO_LOGIN_PATH=1"}
	child.Stdout, child.Stderr = logFile, logFile
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		client.StopDaemon(home, 3*time.Second)
		child.Process.Kill()
		child.Wait()
	}()
	until := func(label string, f func() bool) {
		t.Helper()
		end := time.Now().Add(40 * time.Second)
		for !f() {
			if time.Now().After(end) {
				b, _ := os.ReadFile(logFile.Name())
				t.Fatalf("%s: %s", label, b)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	until("downloading", func() bool { return downloads.Load() > 0 })
	scan := client.LoadDaemonStatus(home).LastScan
	until("heartbeat during blocked download", func() bool { return client.LoadDaemonStatus(home).LastScan > scan })
	close(release)
	until("previous daemon restored", func() bool {
		b, _ := os.ReadFile(failedBuildPath(home))
		status := client.LoadDaemonStatus(home)
		return string(b) == badSHA && status.PID != child.Process.Pid && status.PID > 0 && status.Version == "1.0.0"
	})
	time.Sleep(1200 * time.Millisecond)
	if downloads.Load() != 1 {
		t.Fatal("failed build downloaded again")
	}
	publishGood.Store(true)
	until("new release took over", func() bool { return client.LoadDaemonStatus(home).Version == "1.0.2" })
}
