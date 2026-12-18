package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/hearth-project/hearth-cli/internal/server"
)

// Run the same command the macOS login button launches. Only the external
// CLI and identity ingress are fixtures; the vault, API, and DB are real.
func TestAIGateQRLogin(t *testing.T) {
	const email = "qr-test@example.org"
	key := hex.EncodeToString(crypto.RandomBytes(32))
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HEARTH_HOME", t.TempDir())
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	var offset atomic.Int64
	now := time.Now()
	s, err := server.New(server.Config{Now: func() time.Time { return now.Add(time.Duration(offset.Load())) }, DataDir: t.TempDir(), Registration: "closed", AIGateGatewayKey: key, AuthPerMin: 1000,
		Dist: &server.Distribution{PublicURL: "https://example.org", BinaryPath: os.Args[0]}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	backend := httptest.NewServer(s)
	defer backend.Close()
	var changeSubject atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/open-plat/test/login" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		req, err := http.NewRequest("POST", backend.URL+"/v1/auth/aigate/attest", r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Hearth-Identity-Type", "PERSONAL")
		req.Header.Set("X-Hearth-Email", email)
		subject := "test-employee"
		if changeSubject.Load() {
			subject = "different-employee"
		}
		req.Header.Set("X-Hearth-Subject", subject)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer gateway.Close()
	t.Setenv("QR_TEST_GATEWAY", gateway.URL)
	t.Setenv("HEARTH_AIGATE_PATH", "/open-plat/test/login")
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "aigate-cli"), []byte(`#!/bin/sh
case "$1" in
 login) test "$*" = 'login -f --qrcode' ;;
 user) test "$*" = 'user -p email' && echo qr-test@example.org ;;
 request) test "$2" = '-m' && test "$3" = 'POST' && test "$4" = '-p' && test "$8" = '-d' && exec curl --noproxy '*' -fsS -H 'Content-Type: application/json' -d "$9" "$QR_TEST_GATEWAY$5" ;;
 *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	first := client.Home()
	login := func() error {
		cmd := loginCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"--aigate", "--server", backend.URL, "--device", "qr-test"})
		return cmd.Execute()
	}
	if err = login(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.LoadVault(first); err != nil {
		t.Fatalf("first QR login did not create a vault: %v", err)
	}
	fresh := t.TempDir()
	scan, err := client.ScanAIGate(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	noPassword := func() ([]byte, error) { t.Fatal("unexpected vault prompt"); return nil, nil }
	if _, err = scan.Login(fresh, backend.URL, "qr-fresh", "", noPassword); err != nil {
		t.Fatalf("fresh QR login did not unlock the identity vault: %v", err)
	}
	e, err := client.NewEngine(first)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.SetSecret(client.Secret{Name: "qr-test", Value: []byte("vault round trip")}); err != nil {
		t.Fatal(err)
	}
	install, err := e.MakeInstallCommand()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_PASSWORD", "unused wrong password")
	if err = login(); err != nil {
		t.Fatal(err)
	}
	devices, err := e.API.Devices()
	if err != nil || len(devices) != 2 {
		t.Fatalf("renewal devices=%d err=%v", len(devices), err)
	}
	scan, err = client.ScanAIGate(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scan.Login(first, backend.URL, "qr-test", "", noPassword); err != nil {
		t.Fatal(err)
	}
	if _, err = scan.Login(first, backend.URL, "qr-test", "", noPassword); client.StatusOf(err) != 403 {
		t.Fatalf("grant replay: %v", err)
	}
	scan, err = client.ScanAIGate(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	offset.Store(int64(6 * time.Minute))
	if _, err = scan.Login(first, backend.URL, "qr-test", "", noPassword); client.StatusOf(err) != 403 {
		t.Fatalf("expired grant: %v", err)
	}
	changeSubject.Store(true)
	if err = login(); client.StatusOf(err) != 403 {
		t.Fatalf("different subject: %v", err)
	}
	changeSubject.Store(false)
	_, token, ok := strings.Cut(install.Command, " --token ")
	if !ok {
		t.Fatal("one-time credential missing")
	}
	t.Setenv("HEARTH_INSTALL_TOKEN", token)
	t.Setenv("HEARTH_HOME", t.TempDir())
	if err = login(); err != nil {
		t.Fatal(err)
	}
	second, err := client.NewEngine(client.Home())
	if err != nil {
		t.Fatal(err)
	}
	secret, err := second.Secret("qr-test")
	if err != nil || !bytes.Equal(secret.Value, []byte("vault round trip")) {
		t.Fatal("vault round trip", err)
	}
	if ds, err := second.API.Devices(); err != nil || len(ds) != 3 {
		t.Fatal("second device", err)
	}
	t.Setenv("HEARTH_HOME", t.TempDir())
	if err = login(); client.StatusOf(err) != 401 {
		t.Fatalf("install reuse: %v", err)
	}
	resp, err := http.Post(backend.URL+"/v1/auth/aigate/attest", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatal("untrusted ingress", resp.StatusCode)
	}
}
