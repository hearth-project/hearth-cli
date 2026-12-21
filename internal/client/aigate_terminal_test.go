package client

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestFetchServerInfo(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/info" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"registration":    "open",
			"aigate":          true,
			"aigate_oauth":    true,
			"aigate_loopback": false,
		})
	}))
	defer ts.Close()

	home := t.TempDir()
	info, err := FetchServerInfo(home, ts.URL)
	if err != nil {
		t.Fatalf("FetchServerInfo: %v", err)
	}
	if info.Registration != "open" || !info.AIGate || !info.AIGateOAuth || info.AIGateLoopback {
		t.Fatalf("unexpected ServerInfo: %+v", info)
	}
	if got := Registration(home, ts.URL); got != "open" {
		t.Fatalf("Registration = %q, want open", got)
	}
}

func TestRenderTerminalQRAndNotifyOutput(t *testing.T) {
	shortURL := "http://10.54.53.11:8788/v1/auth/aigate/go/abcDEF123456"
	authURL := "https://uuap.baidu.com/oauth2.0/authorize?client_id=test&state=xyz&redirect_uri=http%3A%2F%2F10.54.53.11%3A8788%2Fv1%2Fauth%2Faigate%2Fcallback"

	plain, err := RenderTerminalQR(shortURL, false)
	if err != nil {
		t.Fatalf("RenderTerminalQR(plain): %v", err)
	}
	if strings.Contains(plain, "\x1b") {
		t.Fatalf("plain QR should not contain ANSI escapes")
	}
	if !strings.ContainsAny(plain, "█▀▄") {
		t.Fatalf("plain QR missing UTF-8 half-block modules: %q", plain)
	}
	lines := strings.Split(strings.TrimSuffix(plain, "\n"), "\n")
	if len(lines) < 10 || len(lines) > 30 {
		t.Fatalf("unexpected QR height %d lines", len(lines))
	}

	colored, err := RenderTerminalQR(shortURL, true)
	if err != nil {
		t.Fatalf("RenderTerminalQR(color): %v", err)
	}
	if !strings.Contains(colored, "\x1b[30;47m") || !strings.Contains(colored, "\x1b[0m") {
		t.Fatalf("colored QR missing black-on-white ANSI sequences")
	}

	captureStderr := func(fn func()) string {
		t.Helper()
		orig := os.Stderr
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stderr = w
		done := make(chan string, 1)
		go func() {
			var buf bytes.Buffer
			_, _ = io.Copy(&buf, r)
			done <- buf.String()
		}()
		fn()
		_ = w.Close()
		os.Stderr = orig
		out := <-done
		_ = r.Close()
		return out
	}

	prevTTY := stderrIsTerminal
	defer func() { stderrIsTerminal = prevTTY }()
	stderrIsTerminal = func() bool { return true }
	t.Setenv("NO_COLOR", "1")

	// Interactive TTY output: prefers short qrURL, renders UTF-8 QR, includes one-time tip.
	out := captureStderr(func() {
		notifyAIGateAuthorizeURL(authURL, shortURL, 300, AIGateScanOptions{NoBrowser: true})
	})
	if !strings.Contains(out, shortURL) {
		t.Fatalf("expected short qrURL in output:\n%s", out)
	}
	if strings.Contains(out, authURL) {
		t.Fatalf("expected short qrURL instead of long authorizeURL:\n%s", out)
	}
	if !strings.ContainsAny(out, "█▀▄") {
		t.Fatalf("expected rendered QR blocks on TTY:\n%s", out)
	}
	if !strings.Contains(out, "hearth machine install-command") || !strings.Contains(out, "+ 复制接入命令") {
		t.Fatalf("expected one-time passwordless tip in output:\n%s", out)
	}

	// Quiet mode (--ui-stdio): prints zero bytes to stderr and still calls OnAuthorize.
	var gotAuth, gotQR string
	quietOut := captureStderr(func() {
		notifyAIGateAuthorizeURL(authURL, shortURL, 300, AIGateScanOptions{
			NoBrowser: true,
			Quiet:     true,
			OnAuthorize: func(a, q string, _ int) {
				gotAuth, gotQR = a, q
			},
		})
	})
	if quietOut != "" {
		t.Fatalf("expected empty stderr in Quiet mode, got %q", quietOut)
	}
	if gotAuth != authURL || gotQR != shortURL {
		t.Fatalf("OnAuthorize got (%q, %q), want (%q, %q)", gotAuth, gotQR, authURL, shortURL)
	}
}
