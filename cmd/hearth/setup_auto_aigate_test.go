package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/server"
)

func newMockEACAndServer(t *testing.T, registration string) (backendURL string, cleanup func()) {
	t.Helper()
	const (
		appKey    = "test-auto-aigate-app"
		secretKey = "test-auto-aigate-secret"
		userEmail = "autoqr@example.com"
	)

	eac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2.0/authorize":
			q := r.URL.Query()
			cb, err := url.Parse(q.Get("redirect_uri"))
			if err != nil {
				http.Error(w, "bad redirect_uri", http.StatusBadRequest)
				return
			}
			cq := cb.Query()
			cq.Set("code", "auto-code-1")
			cq.Set("state", q.Get("state"))
			cb.RawQuery = cq.Encode()
			http.Redirect(w, r, cb.String(), http.StatusFound)
		case "/oauth2.0/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username":     "autoqr",
				"access_token": "tok-auto-1",
			})
		case "/oauth2.0/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username": "autoqr",
				"email":    userEmail,
			})
		default:
			http.NotFound(w, r)
		}
	}))

	dir := t.TempDir()
	own := filepath.Join(dir, "hearth-bin")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	}))
	srv, err := server.New(server.Config{
		Now:             time.Now,
		DataDir:         filepath.Join(dir, "data"),
		Logger:          log.New(io.Discard, "", 0),
		Registration:    registration,
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
		Dist: &server.Distribution{
			PublicURL:  ts.URL,
			BinaryPath: own,
		},
	})
	if err != nil {
		ts.Close()
		eac.Close()
		t.Fatal(err)
	}
	h = srv
	return ts.URL, func() {
		srv.Close()
		ts.Close()
		eac.Close()
	}
}

func TestSetupAutoEnablesAIGateOnEACServer(t *testing.T) {
	_, home := isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")

	backendURL, cleanup := newMockEACAndServer(t, "open")
	defer cleanup()

	var authCalls int
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		authCalls++
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}

	// Bare setup: no --aigate, no --email, no --token, no HEARTH_PASSWORD.
	cmd := setupCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--server", backendURL, "--no-daemon", "--no-app"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("bare setup on EAC server failed: %v", err)
	}
	if authCalls != 1 {
		t.Fatalf("expected AIGate OAuth to auto-trigger once, got %d", authCalls)
	}
	cfg, err := client.LoadConfig(home)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Email != "autoqr@example.com" {
		t.Fatalf("logged-in email = %q, want autoqr@example.com", cfg.Email)
	}
}

func TestSetupAIGateFalseForcesPasswordLogin(t *testing.T) {
	isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")

	backendURL, cleanup := newMockEACAndServer(t, "open")
	defer cleanup()

	var authCalls int
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(_ string) {
		authCalls++
	}

	// Pipe a wrong password on stdin; --aigate=false must bypass AIGate and hit password auth.
	origStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("wrong-password\n")
	_ = w.Close()
	os.Stdin = r
	origReader := stdinLines
	stdinLines = bufio.NewReader(r)
	defer func() {
		os.Stdin = origStdin
		stdinLines = origReader
		_ = r.Close()
	}()

	cmd := setupCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--server", backendURL, "--email", "someone@example.com", "--aigate=false", "--no-register", "--no-daemon", "--no-app"})
	err = cmd.Execute()
	if authCalls != 0 {
		t.Fatalf("--aigate=false must not trigger AIGate, got %d calls", authCalls)
	}
	if err == nil || !errors.Is(err, client.ErrBadLogin) {
		t.Fatalf("expected ErrBadLogin, got: %v", err)
	}
	if !strings.Contains(err.Error(), "hearth setup --aigate") || !strings.Contains(err.Error(), "hearth machine install-command") {
		t.Fatalf("expected actionable AIGate + one-time install hint in error, got: %v", err)
	}
}

func TestSetupInstallTokenSkipsAIGateOnEACServer(t *testing.T) {
	_, firstHome := isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")

	backendURL, cleanup := newMockEACAndServer(t, "closed")
	defer cleanup()

	var authCalls int
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		authCalls++
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}

	// First device signs in via auto-AIGate and stores a secret in the E2EE vault.
	cmd1 := setupCmd()
	cmd1.SilenceUsage, cmd1.SilenceErrors = true, true
	cmd1.SetArgs([]string{"--server", backendURL, "--no-daemon", "--no-app"})
	if err := cmd1.Execute(); err != nil {
		t.Fatalf("first device setup failed: %v", err)
	}
	e1, err := client.NewEngine(firstHome)
	if err != nil {
		t.Fatal(err)
	}
	if err := e1.SetSecret(client.Secret{Name: "k1", Value: []byte("token-vault-ok")}); err != nil {
		t.Fatal(err)
	}
	ic, err := e1.MakeInstallCommand()
	if err != nil {
		t.Fatalf("MakeInstallCommand: %v", err)
	}
	if !ic.OneTime {
		t.Fatalf("expected OneTime=true install command, got %+v", ic)
	}
	_, tok, ok := strings.Cut(ic.Command, " --token ")
	if !ok || tok == "" {
		t.Fatalf("missing --token in %q", ic.Command)
	}

	// Second device redeems --email + --token; AIGate must NOT trigger again.
	authCalls = 0
	_, secondHome := isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")
	cmd2 := setupCmd()
	cmd2.SilenceUsage, cmd2.SilenceErrors = true, true
	cmd2.SetArgs([]string{"--server", backendURL, "--email", "autoqr@example.com", "--token", tok, "--no-daemon", "--no-app"})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("second device token setup failed: %v", err)
	}
	if authCalls != 0 {
		t.Fatalf("one-time install token must not invoke AIGate, got %d calls", authCalls)
	}
	e2, err := client.NewEngine(secondHome)
	if err != nil {
		t.Fatal(err)
	}
	sec, err := e2.Secret("k1")
	if err != nil || !bytes.Equal(sec.Value, []byte("token-vault-ok")) {
		t.Fatalf("second device vault round-trip failed: got=%q err=%v", sec.Value, err)
	}
}

func TestSetupNonAIGateServerKeepsPasswordFlow(t *testing.T) {
	_, home := isolateSetupEnv(t)
	t.Setenv("HEARTH_PASSWORD", "")

	srv, err := server.New(server.Config{
		DataDir:      t.TempDir(),
		Logger:       log.New(io.Discard, "", 0),
		Registration: "open",
		AuthPerMin:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	const email = "pwuser@example.com"
	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts.URL, email, []byte(pass), ""); err != nil {
		t.Fatalf("Register: %v", err)
	}

	origStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString(pass + "\n")
	_ = w.Close()
	os.Stdin = r
	origReader := stdinLines
	stdinLines = bufio.NewReader(r)
	defer func() {
		os.Stdin = origStdin
		stdinLines = origReader
		_ = r.Close()
	}()

	cmd := setupCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--server", ts.URL, "--email", email, "--no-daemon", "--no-app"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("password setup on non-AIGate server failed: %v", err)
	}
	cfg, err := client.LoadConfig(home)
	if err != nil || cfg.Email != email {
		t.Fatalf("LoadConfig = (%+v, %v), want %q", cfg, err, email)
	}
}

func TestLoginAutoEnablesAIGateOnEACServer(t *testing.T) {
	_, home := isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")

	backendURL, cleanup := newMockEACAndServer(t, "closed")
	defer cleanup()

	var authCalls int
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		authCalls++
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}

	cmd := loginCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--server", backendURL, "--device", "auto-login-dev"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("bare login on EAC server failed: %v", err)
	}
	if authCalls != 1 {
		t.Fatalf("expected bare login to auto-enable AIGate once, got %d", authCalls)
	}
	cfg, err := client.LoadConfig(home)
	if err != nil || cfg.Email != "autoqr@example.com" {
		t.Fatalf("LoadConfig = (%+v, %v), want autoqr@example.com", cfg, err)
	}
}

func TestSetupNewAutoEnablesAIGateOnEACServer(t *testing.T) {
	for _, regMode := range []string{"open", "invite", "closed"} {
		t.Run("registration="+regMode, func(t *testing.T) {
			_, home := isolateSetupEnv(t)
			t.Setenv("HEARTH_NO_BROWSER", "1")
			t.Setenv("HEARTH_PASSWORD", "")

			backendURL, cleanup := newMockEACAndServer(t, regMode)
			defer cleanup()

			var authCalls int
			prevHandler := client.AIGateAuthURLHandler
			defer func() { client.AIGateAuthURLHandler = prevHandler }()
			client.AIGateAuthURLHandler = func(authURL string) {
				authCalls++
				go func() {
					resp, err := http.Get(authURL)
					if err == nil {
						_, _ = io.Copy(io.Discard, resp.Body)
						resp.Body.Close()
					}
				}()
			}

			// Provide an immediately-closed stdin so any email or password prompt
			// would fail immediately instead of succeeding.
			origStdin := os.Stdin
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			_ = w.Close()
			os.Stdin = r
			origReader := stdinLines
			stdinLines = bufio.NewReader(r)
			defer func() {
				os.Stdin = origStdin
				stdinLines = origReader
				_ = r.Close()
			}()

			// New user runs `hearth setup --new` on an EAC server without --aigate or --email.
			cmd := setupCmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs([]string{"--new", "--server", backendURL, "--no-daemon", "--no-app"})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("setup --new on EAC server (registration=%s) failed: %v", regMode, err)
			}
			if authCalls != 1 {
				t.Fatalf("expected AIGate OAuth to auto-trigger once for --new, got %d", authCalls)
			}
			cfg, err := client.LoadConfig(home)
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.Email != "autoqr@example.com" {
				t.Fatalf("logged-in email = %q, want autoqr@example.com", cfg.Email)
			}
			e, err := client.NewEngine(home)
			if err != nil {
				t.Fatalf("NewEngine after auto-AIGate --new: %v", err)
			}
			if err := e.SetSecret(client.Secret{Name: "smoke", Value: []byte("ok")}); err != nil {
				t.Fatalf("vault write after auto-AIGate --new: %v", err)
			}
		})
	}
}

func TestSetupNewAIGateFalseForcesPasswordRegister(t *testing.T) {
	_, home := isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")

	backendURL, cleanup := newMockEACAndServer(t, "open")
	defer cleanup()

	var authCalls int
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(_ string) {
		authCalls++
	}

	const email = "newpw@example.com"
	const pass = "explicit-new-password-123"
	origStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// readPassword(..., confirm=true) reads the password once and confirmation once on non-TTY stdin.
	_, _ = w.WriteString(pass + "\n" + pass + "\n")
	_ = w.Close()
	os.Stdin = r
	origReader := stdinLines
	stdinLines = bufio.NewReader(r)
	defer func() {
		os.Stdin = origStdin
		stdinLines = origReader
		_ = r.Close()
	}()

	cmd := setupCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--new", "--aigate=false", "--server", backendURL, "--email", email, "--no-daemon", "--no-app"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("setup --new --aigate=false failed: %v", err)
	}
	if authCalls != 0 {
		t.Fatalf("--new --aigate=false must not trigger AIGate, got %d calls", authCalls)
	}
	cfg, err := client.LoadConfig(home)
	if err != nil || cfg.Email != email {
		t.Fatalf("LoadConfig = (%+v, %v), want %q", cfg, err, email)
	}
}

func TestSetupInviteSkipsAutoAIGateAndRejectsExplicitAIGate(t *testing.T) {
	isolateSetupEnv(t)
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_PASSWORD", "")

	backendURL, cleanup := newMockEACAndServer(t, "invite")
	defer cleanup()

	var authCalls int
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(_ string) {
		authCalls++
	}

	// Explicit --aigate + --invite is rejected with an actionable message.
	cmdExplicit := setupCmd()
	cmdExplicit.SilenceUsage, cmdExplicit.SilenceErrors = true, true
	cmdExplicit.SetArgs([]string{"--aigate", "--invite", "inv-test", "--server", backendURL, "--no-daemon", "--no-app"})
	if err := cmdExplicit.Execute(); err == nil || !strings.Contains(err.Error(), "--invite cannot be combined with --aigate") {
		t.Fatalf("expected --aigate + --invite error, got: %v", err)
	}
	if authCalls != 0 {
		t.Fatalf("expected 0 AIGate calls for --aigate + --invite, got %d", authCalls)
	}

	// Implicit --invite (without --aigate) bypasses auto-AIGate and runs password+invite registration.
	origStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("invite-pw-123\ninvite-pw-123\n")
	_ = w.Close()
	os.Stdin = r
	origReader := stdinLines
	stdinLines = bufio.NewReader(r)
	defer func() {
		os.Stdin = origStdin
		stdinLines = origReader
		_ = r.Close()
	}()

	cmdInvite := setupCmd()
	cmdInvite.SilenceUsage, cmdInvite.SilenceErrors = true, true
	cmdInvite.SetArgs([]string{"--invite", "inv-nonexistent", "--email", "invited@example.com", "--server", backendURL, "--no-daemon", "--no-app"})
	err = cmdInvite.Execute()
	if authCalls != 0 {
		t.Fatalf("--invite without --aigate must not auto-trigger AIGate, got %d calls", authCalls)
	}
	if err == nil {
		t.Fatal("expected invalid invite code to fail password registration")
	}
}
