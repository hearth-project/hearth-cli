package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
	"golang.org/x/term"
	"rsc.io/qr"
)

// AIGateAuthURLHandler is an optional hook invoked when EAC direct login
// produces an authorize URL (used by tests to drive the browser callback).
var AIGateAuthURLHandler func(authorizeURL string)

var (
	// ErrAIGateExpired indicates the EAC QR/OAuth login expired before completion.
	ErrAIGateExpired = errors.New("EAC login timed out")
	// ErrAIGatePasswordExhausted indicates master password unlock exceeded its retry budget.
	ErrAIGatePasswordExhausted = errors.New("master password attempts exhausted")
	// ErrAIGateResetVault is returned by AIGateLoginOptions.Password when the caller
	// elects to reset an undecryptable legacy vault and sign in passwordlessly.
	ErrAIGateResetVault = errors.New("reset vault requested")
)

// AIGateScanOptions customizes EAC / AIGate scanning (e.g. for --ui-stdio).
type AIGateScanOptions struct {
	NoBrowser   bool
	Quiet       bool // suppress human-readable stderr prompts
	ForceEAC    bool // always use direct EAC OAuth2 flow even if HEARTH_AIGATE_PATH is set
	OnAuthorize func(authorizeURL, qrURL string, expiresIn int)
	OnScanned   func()
}

// AIGateLoginOptions customizes vault unlock and login behavior (e.g. for --ui-stdio).
type AIGateLoginOptions struct {
	Quiet           bool
	IgnoreEnvPass   bool
	MaxAttempts     int // default 3
	OnNeedPassword  func(email string)
	OnPasswordError func(err error, empty bool, retriesLeft int)
	OnResetError    func(err error)
	Password        func() ([]byte, error)
}

// AIGateScan is local to one login attempt. Only the digest of verifier
// travels through the gateway. The server checks the attested email again.
type AIGateScan struct {
	Email    string
	verifier string
}

func validAIGatePath(path string) bool {
	return strings.HasPrefix(path, "/") && len(path) > 1 && !strings.ContainsAny(path, " \t\r\n?#")
}

func parseAIGateEmail(raw string) string {
	email := strings.TrimSpace(raw)
	if email == "" {
		return ""
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return ""
	}
	return email
}

func parseAIGateAttestEmail(out []byte) string {
	tryJSON := func(b []byte) string {
		var resp struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal(b, &resp); err == nil {
			if email := strings.TrimSpace(resp.Email); email != "" {
				return email
			}
		}
		return ""
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return ""
	}
	if email := tryJSON(trimmed); email != "" {
		return email
	}
	lines := strings.Split(string(trimmed), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if email := tryJSON([]byte(line)); email != "" {
			return email
		}
		if idx := strings.IndexByte(line, '{'); idx > 0 {
			if email := tryJSON([]byte(line[idx:])); email != "" {
				return email
			}
		}
	}
	return ""
}

// CanOpenBrowser reports whether this machine appears to have a local
// graphical browser environment suitable for localhost OAuth callbacks.
func CanOpenBrowser() bool {
	if os.Getenv("HEARTH_NO_BROWSER") == "1" {
		return false
	}
	switch runtime.GOOS {
	case "darwin", "windows":
		return os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == ""
	case "linux":
		return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	default:
		return false
	}
}

func openBrowserURL(rawURL string) {
	if !CanOpenBrowser() {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "linux":
		cmd = exec.Command("xdg-open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		return
	}
	_ = cmd.Start()
}

var stderrIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stderr.Fd()))
}

func useTerminalColor() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	termEnv := strings.TrimSpace(os.Getenv("TERM"))
	return termEnv != "" && termEnv != "dumb"
}

// RenderTerminalQR encodes content as a compact UTF-8 half-block QR code
// suitable for terminal/WebShell output. When color is true, each line uses
// black-on-white ANSI styling so phone cameras scan reliably on both dark and
// light terminal themes.
func RenderTerminalQR(content string, color bool) (string, error) {
	code, err := qr.Encode(content, qr.L)
	if err != nil {
		return "", err
	}
	const quiet = 2
	size := code.Size
	blackAt := func(x, y int) bool {
		if x < 0 || y < 0 || x >= size || y >= size {
			return false
		}
		return code.Black(x, y)
	}
	var b strings.Builder
	for y := -quiet; y < size+quiet; y += 2 {
		if color {
			b.WriteString("\x1b[30;47m")
		}
		for x := -quiet; x < size+quiet; x++ {
			top := blackAt(x, y)
			bot := blackAt(x, y+1)
			switch {
			case top && bot:
				b.WriteRune('█')
			case top && !bot:
				b.WriteRune('▀')
			case !top && bot:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		if color {
			b.WriteString("\x1b[0m")
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

func notifyAIGateAuthorizeURL(authorizeURL, qrURL string, expiresIn int, opts AIGateScanOptions) {
	if !opts.Quiet {
		shortURL := strings.TrimSpace(qrURL)
		displayURL := shortURL
		if displayURL == "" {
			displayURL = authorizeURL
		}
		if shortURL != "" && stderrIsTerminal() {
			if rendered, err := RenderTerminalQR(shortURL, useTerminalColor()); err == nil && rendered != "" {
				fmt.Fprintf(os.Stderr, "\nScan this QR code with Ruliu / your phone to sign in:\n%s\nOr open this URL in your browser:\n  %s\n", rendered, displayURL)
			} else {
				fmt.Fprintf(os.Stderr, "Open this URL in your browser to sign in with Ruliu / EAC:\n  %s\n", displayURL)
			}
		} else {
			fmt.Fprintf(os.Stderr, "Open this URL in your browser to sign in with Ruliu / EAC:\n  %s\n", displayURL)
		}
		fmt.Fprintln(os.Stderr, "Tip: Already signed in on another machine? Copy a passwordless one-time command via Hearth app (+ 复制接入命令) or 'hearth machine install-command'.")
		fmt.Fprintln(os.Stderr, "Waiting for authentication...")
	}
	if opts.OnAuthorize != nil {
		opts.OnAuthorize(authorizeURL, qrURL, expiresIn)
	}
	if AIGateAuthURLHandler != nil {
		AIGateAuthURLHandler(authorizeURL)
	}
	if !opts.NoBrowser {
		openBrowserURL(authorizeURL)
	}
}

func ScanAIGate(ctx context.Context, expected string) (*AIGateScan, error) {
	return ScanAIGateForServer(ctx, Home(), "", expected)
}

func ScanAIGateForServer(ctx context.Context, home, server, expected string) (*AIGateScan, error) {
	return ScanAIGateWithOptions(ctx, home, server, expected, AIGateScanOptions{})
}

func ScanAIGateWithOptions(ctx context.Context, home, server, expected string, opts AIGateScanOptions) (*AIGateScan, error) {
	if !opts.ForceEAC && strings.TrimSpace(os.Getenv("HEARTH_AIGATE_PATH")) != "" {
		return scanAIGateCLI(ctx, expected)
	}
	return scanAIGateEAC(ctx, home, server, expected, opts)
}

type loopbackCallbackResult struct {
	state   string
	code    string
	errCode string
	errDesc string
}

func writeLoopbackHTML(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><title>%s</title></head><body style=\"font-family:-apple-system,BlinkMacSystemFont,sans-serif;max-width:480px;margin:80px auto;padding:0 20px;line-height:1.6\"><h2>%s</h2><p>%s</p></body></html>",
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(body))
}

func scanAIGateEAC(ctx context.Context, home, server, expected string, opts AIGateScanOptions) (*AIGateScan, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		server = strings.TrimSpace(DefaultServer(home))
	}
	if server == "" {
		return nil, errors.New("which server? pass --server <url>")
	}
	if err := adoptCA(home); err != nil {
		return nil, err
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return nil, err
	}
	a := NewAPI(server, "", hc)

	verifier := hex.EncodeToString(crypto.RandomBytes(32))
	hash := sha256.Sum256([]byte(verifier))
	challenge := hex.EncodeToString(hash[:])

	var startResp api.AIGateStartResponse
	if _, err := a.do("POST", "/v1/auth/aigate/start", api.AIGateStartRequest{Challenge: challenge}, nil, nil, &startResp); err != nil {
		if StatusOf(err) == 404 {
			return nil, errors.New("server does not have EAC direct login enabled (or configure HEARTH_AIGATE_PATH for aigate-cli)")
		}
		return nil, err
	}

	if startResp.NeedLoopback {
		return scanAIGateEACLoopback(ctx, a, verifier, challenge, expected, opts)
	}
	if startResp.State == "" || startResp.AuthorizeURL == "" {
		return nil, errors.New("invalid EAC start response from server")
	}

	expiresIn := startResp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	ttl := time.Duration(expiresIn) * time.Second
	notifyAIGateAuthorizeURL(startResp.AuthorizeURL, startResp.QRURL, expiresIn, opts)

	deadline := time.NewTimer(ttl)
	defer deadline.Stop()
	interval := 200 * time.Millisecond
	scannedNotified := false
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, ErrAIGateExpired
		case <-time.After(interval):
		}
		if interval < time.Second {
			interval = min(interval*2, time.Second)
		}
		var pollResp api.AIGatePollResponse
		_, err := a.do("POST", "/v1/auth/aigate/poll", api.AIGatePollRequest{State: startResp.State, Challenge: challenge}, nil, nil, &pollResp)
		if err != nil {
			if StatusOf(err) == 403 && strings.Contains(strings.ToLower(err.Error()), "expired") {
				return nil, fmt.Errorf("%w: %w", ErrAIGateExpired, err)
			}
			return nil, err
		}
		if pollResp.Status == "scanned" && !scannedNotified {
			scannedNotified = true
			if !opts.Quiet {
				fmt.Fprintln(os.Stderr, "Scanned — please confirm on your phone...")
			}
			if opts.OnScanned != nil {
				opts.OnScanned()
			}
		}
		if pollResp.Status == "ready" {
			email := parseAIGateEmail(pollResp.Email)
			if email == "" {
				return nil, errors.New("EAC login did not return a valid email")
			}
			if expected != "" && !strings.EqualFold(email, expected) {
				return nil, errors.New("scanned account differs from requested Hearth account")
			}
			return &AIGateScan{Email: email, verifier: verifier}, nil
		}
	}
}

func scanAIGateEACLoopback(ctx context.Context, a *API, verifier, challenge, expected string, opts AIGateScanOptions) (*AIGateScan, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback callback: %w", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	loopbackURI := fmt.Sprintf("http://localhost:%d/callback", port)

	cbCh := make(chan loopbackCallbackResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res := loopbackCallbackResult{
			state:   q.Get("state"),
			code:    q.Get("code"),
			errCode: q.Get("error"),
			errDesc: q.Get("error_description"),
		}
		select {
		case cbCh <- res:
		default:
		}
		if res.errCode != "" {
			msg := res.errCode
			if res.errDesc != "" {
				msg += ": " + res.errDesc
			}
			writeLoopbackHTML(w, http.StatusBadRequest, "Hearth 登录认证失败", msg)
			return
		}
		writeLoopbackHTML(w, http.StatusOK, "Hearth 登录认证成功", "已收到登录回调，正在完成认证，可关闭此窗口返回终端。")
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
	}()

	var startResp api.AIGateStartResponse
	if _, err := a.do("POST", "/v1/auth/aigate/start", api.AIGateStartRequest{
		Challenge:           challenge,
		LoopbackRedirectURI: loopbackURI,
	}, nil, nil, &startResp); err != nil {
		return nil, err
	}
	if startResp.State == "" || startResp.AuthorizeURL == "" {
		return nil, errors.New("invalid EAC loopback start response from server")
	}

	expiresIn := startResp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	ttl := time.Duration(expiresIn) * time.Second
	notifyAIGateAuthorizeURL(startResp.AuthorizeURL, startResp.QRURL, expiresIn, opts)

	timer := time.NewTimer(ttl)
	defer timer.Stop()
	var cb loopbackCallbackResult
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrAIGateExpired
	case cb = <-cbCh:
	}

	if cb.state != startResp.State {
		return nil, errors.New("EAC callback state mismatch")
	}
	var cbResp struct {
		Email string `json:"email"`
	}
	if _, err := a.do("POST", "/v1/auth/aigate/callback", api.AIGateCallbackRequest{
		State:            cb.state,
		Code:             cb.code,
		Error:            cb.errCode,
		ErrorDescription: cb.errDesc,
	}, nil, nil, &cbResp); err != nil {
		return nil, err
	}
	email := parseAIGateEmail(cbResp.Email)
	if email == "" {
		return nil, errors.New("EAC login did not return a valid email")
	}
	if expected != "" && !strings.EqualFold(email, expected) {
		return nil, errors.New("scanned account differs from requested Hearth account")
	}
	return &AIGateScan{Email: email, verifier: verifier}, nil
}

func scanAIGateCLI(ctx context.Context, expected string) (*AIGateScan, error) {
	path := strings.TrimSpace(os.Getenv("HEARTH_AIGATE_PATH"))
	if !validAIGatePath(path) {
		return nil, errors.New("set HEARTH_AIGATE_PATH to the published ApiGo Hearth login route (e.g. /<route> or /open-plat/api/v2/apigo/<route>)")
	}
	env := strings.ToUpper(strings.TrimSpace(os.Getenv("HEARTH_AIGATE_ENV")))
	switch env {
	case "", "PROD", "BETA":
	default:
		return nil, fmt.Errorf("invalid HEARTH_AIGATE_ENV %q (want PROD or BETA)", env)
	}
	dualTicket := strings.TrimSpace(os.Getenv("HEARTH_AIGATE_DUAL_TICKET"))
	useDualTicket := dualTicket == "1" || strings.EqualFold(dualTicket, "true")

	EnsureUserPath()
	bin, err := exec.LookPath("aigate-cli")
	if err != nil {
		return nil, fmt.Errorf("AIGate login requires aigate-cli: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	loginArgs := []string{"login", "-f", "--qrcode"}
	if useDualTicket {
		loginArgs = append(loginArgs, "-a")
	}
	if env != "" {
		loginArgs = append(loginArgs, "-e", env)
	}
	login := exec.CommandContext(ctx, bin, loginArgs...)
	login.Stdin, login.Stdout, login.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = login.Run(); err != nil {
		return nil, fmt.Errorf("AIGate QR login: %w", err)
	}

	userArgs := []string{"user", "-p", "email"}
	if env != "" {
		userArgs = append(userArgs, "-e", env)
	}
	var localEmail string
	if profile, userErr := exec.CommandContext(ctx, bin, userArgs...).Output(); userErr == nil {
		localEmail = parseAIGateEmail(string(profile))
		if expected != "" && localEmail != "" && !strings.EqualFold(localEmail, expected) {
			return nil, errors.New("scanned account differs from requested Hearth account")
		}
	}

	verifier := hex.EncodeToString(crypto.RandomBytes(32))
	hash := sha256.Sum256([]byte(verifier))
	body, _ := json.Marshal(map[string]string{"challenge": hex.EncodeToString(hash[:])})
	reqArgs := []string{"request", "-m", "POST", "-p", path, "-H", "Content-Type=application/json", "-d", string(body)}
	if env != "" {
		reqArgs = append(reqArgs, "-e", env)
	}
	request := exec.CommandContext(ctx, bin, reqArgs...)
	request.Stderr = os.Stderr
	out, err := request.Output()
	if err != nil {
		return nil, fmt.Errorf("AIGate gateway request failed for %s: %w", path, err)
	}

	email := parseAIGateEmail(parseAIGateAttestEmail(out))
	if email == "" {
		email = localEmail
	}
	if email == "" {
		return nil, errors.New("AIGate did not return an email")
	}
	if expected != "" && !strings.EqualFold(email, expected) {
		return nil, errors.New("scanned account differs from requested Hearth account")
	}
	return &AIGateScan{Email: email, verifier: verifier}, nil
}

func (s *AIGateScan) Login(home, server, device, install string, password func() ([]byte, error)) (*Config, error) {
	return s.LoginWithOptions(home, server, device, install, AIGateLoginOptions{Password: password})
}

func (s *AIGateScan) LoginWithOptions(home, server, device, install string, opts AIGateLoginOptions) (*Config, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		server = strings.TrimSpace(DefaultServer(home))
	}
	if server == "" {
		return nil, errors.New("which server? pass --server <url>")
	}
	if err := adoptCA(home); err != nil {
		return nil, err
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return nil, err
	}
	a := NewAPI(server, "", hc)
	req := api.AIGateSessionRequest{Verifier: s.verifier, DeviceName: device, Email: s.Email}
	const path = "/v1/auth/aigate/session"
	var resp api.LoginResponse
	var unwrap func([]byte) ([]byte, error)
	bootstrap := crypto.RandomBytes(crypto.KeySize)
	req.BootstrapKey = bootstrap
	unwrapBootstrap := func(b []byte) ([]byte, error) { return crypto.UnwrapWithKEK(b, bootstrap) }
	if install != "" {
		id, secret, err := ParseInstallToken(install)
		if err != nil {
			return nil, err
		}
		req.InstallID, req.InstallAuth = id, crypto.InstallAuth(secret)
		unwrap = func(b []byte) ([]byte, error) { return crypto.UnwrapWithInstall(b, crypto.InstallKey(secret)) }
	}
	cfg, vault, loadErr := loadSession(home)
	if loadErr != nil && !errors.Is(loadErr, ErrNotLoggedIn) {
		return nil, loadErr
	}
	if loadErr == nil && vault != nil && strings.EqualFold(cfg.Email, s.Email) && strings.TrimRight(cfg.Server, "/") == a.Base {
		_, err = a.do("POST", path, req, nil, map[string]string{"Authorization": "Bearer " + cfg.Token}, &resp)
		if err == nil {
			if resp.Token == "" || resp.DeviceID != cfg.DeviceID {
				return nil, errors.New("AIGate renewal returned a different device")
			}
			unlock, err := lockLogin(home)
			if err != nil {
				return nil, err
			}
			current, err := LoadConfig(home)
			if err != nil {
				unlock()
				return nil, err
			}
			if current.Server != cfg.Server || current.DeviceID != cfg.DeviceID || current.Token != cfg.Token {
				unlock()
				return nil, errors.New("local login changed during scan")
			}
			current.ExpiresAt = max(current.ExpiresAt, resp.ExpiresAt)
			if current.Token == resp.Token {
				err = SaveConfig(home, current)
			} else {
				current.Token = resp.Token
				err = saveLoginLocked(home, current, vault.Key())
			}
			unlock()
			if err != nil {
				return current, err
			}
			if resp.NeedsIdentityVault {
				if enrolled, enrollErr := enrollAIGateVault(a, current.Token, vault.Key()); enrollErr != nil {
					fmt.Fprintf(os.Stderr, "warning: could not enable passwordless Ruliu vault unlock: %v\n", enrollErr)
				} else if enrolled {
					saveIdentityVaultMarker(home, current)
				}
			} else {
				saveIdentityVaultMarker(home, current)
			}
			return current, nil
		}
		if StatusOf(err) != 412 {
			return nil, err
		}
	}
	if install != "" {
		_, err = a.do("POST", path, req, nil, nil, &resp)
		if err != nil {
			return nil, err
		}
	} else if unwrap == nil {
		_, err = a.do("POST", path, req, nil, nil, &resp)
		if err == nil {
			unwrap = unwrapBootstrap
		} else if StatusOf(err) != 428 {
			return nil, err
		}
	}
	if unwrap == nil {
		req.BootstrapKey = nil
		pre, err := a.Prelogin(s.Email)
		if err != nil {
			return nil, err
		}
		attempts := opts.MaxAttempts
		if attempts <= 0 {
			attempts = 3
		}
		if !opts.IgnoreEnvPass && os.Getenv("HEARTH_PASSWORD") != "" {
			attempts = 1
		}
		if opts.OnNeedPassword != nil {
			opts.OnNeedPassword(s.Email)
		}
		var lastErr error
		resetErrors := 0
		for attempt := 1; attempt <= attempts; attempt++ {
			if opts.Password == nil {
				return nil, errors.New("master password prompt unavailable")
			}
			pw, err := opts.Password()
			if errors.Is(err, ErrAIGateResetVault) {
				resetReq := api.AIGateSessionRequest{
					Verifier:     s.verifier,
					DeviceName:   device,
					Email:        s.Email,
					BootstrapKey: bootstrap,
					ResetVault:   true,
				}
				_, resetErr := a.do("POST", path, resetReq, nil, nil, &resp)
				if resetErr == nil {
					unwrap = unwrapBootstrap
					lastErr = nil
					break
				}
				if StatusOf(resetErr) == http.StatusForbidden && strings.Contains(strings.ToLower(resetErr.Error()), "expired") {
					return nil, resetErr
				}
				if opts.OnResetError != nil {
					resetErrors++
					if resetErrors < 5 {
						opts.OnResetError(resetErr)
						attempt--
						continue
					}
				}
				return nil, resetErr
			}
			if err != nil {
				if lastErr != nil {
					return nil, lastErr
				}
				return nil, err
			}
			if len(pw) == 0 {
				lastErr = errors.New("master password cannot be empty")
				if attempt < attempts {
					if opts.OnPasswordError != nil {
						opts.OnPasswordError(lastErr, true, attempts-attempt)
					} else if !opts.Quiet {
						fmt.Fprintf(os.Stderr, "Master password cannot be empty. Please try again (%s).\n", remainingAttemptsText(attempts-attempt))
					}
					continue
				}
				if opts.OnPasswordError != nil {
					return nil, fmt.Errorf("%w: %v", ErrAIGatePasswordExhausted, lastErr)
				}
				return nil, lastErr
			}
			keys, err := crypto.DeriveUserKeys(pw, pre.Salt, pre.KDF)
			if err != nil {
				return nil, err
			}
			req.AuthKey = keys.AuthKey
			unwrap = func(b []byte) ([]byte, error) { return crypto.UnwrapWithKEK(b, keys.KEK) }
			_, err = a.do("POST", path, req, nil, nil, &resp)
			if err == nil {
				lastErr = nil
				break
			}
			if StatusOf(err) == 401 {
				lastErr = err
				if attempt < attempts {
					if opts.OnPasswordError != nil {
						opts.OnPasswordError(err, false, attempts-attempt)
					} else if !opts.Quiet {
						fmt.Fprintf(os.Stderr, "Incorrect Hearth master password. Please try again (%s). (Forgot it? Use `hearth recover` with a Recovery Key, or type RESET.)\n", remainingAttemptsText(attempts-attempt))
					}
					continue
				}
				if opts.OnPasswordError != nil {
					return nil, fmt.Errorf("%w: %w", ErrAIGatePasswordExhausted, err)
				}
				return nil, err
			}
			return nil, err
		}
		if lastErr != nil {
			return nil, lastErr
		}
	}
	key, err := unwrap(resp.EncVaultKey)
	if err != nil {
		return nil, fmt.Errorf("AIGate vault response for device %s has %d bytes: %w", resp.DeviceID, len(resp.EncVaultKey), err)
	}
	cfg = &Config{Server: a.Base, Email: s.Email, DeviceName: device, DeviceID: resp.DeviceID, Token: resp.Token, ExpiresAt: resp.ExpiresAt}
	if err := saveLogin(home, cfg, key); err != nil {
		return cfg, err
	}
	if resp.NeedsIdentityVault {
		if enrolled, enrollErr := enrollAIGateVault(a, resp.Token, key); enrollErr != nil {
			fmt.Fprintf(os.Stderr, "warning: could not enable passwordless Ruliu vault unlock: %v\n", enrollErr)
		} else if enrolled {
			saveIdentityVaultMarker(home, cfg)
		}
	} else {
		saveIdentityVaultMarker(home, cfg)
	}
	return cfg, nil
}

const (
	identityVaultMarkerFile = "identity-vault-enrolled"
	identityVault404Backoff = 6 * time.Hour
	identityVaultErrBackoff = 5 * time.Minute
)

type identityVaultMarker struct {
	Server   string `json:"server"`
	Email    string `json:"email"`
	DeviceID string `json:"device_id"`
}

func identityVaultMarkerFor(cfg *Config) identityVaultMarker {
	if cfg == nil {
		return identityVaultMarker{}
	}
	return identityVaultMarker{
		Server:   strings.TrimRight(strings.TrimSpace(cfg.Server), "/"),
		Email:    strings.ToLower(strings.TrimSpace(cfg.Email)),
		DeviceID: strings.TrimSpace(cfg.DeviceID),
	}
}

func hasIdentityVaultMarker(home string, cfg *Config) bool {
	want := identityVaultMarkerFor(cfg)
	if home == "" || want.Server == "" || want.Email == "" || want.DeviceID == "" {
		return false
	}
	var got identityVaultMarker
	if err := loadJSON(filepath.Join(home, identityVaultMarkerFile), &got); err != nil {
		return false
	}
	return strings.TrimRight(strings.TrimSpace(got.Server), "/") == want.Server &&
		strings.ToLower(strings.TrimSpace(got.Email)) == want.Email &&
		strings.TrimSpace(got.DeviceID) == want.DeviceID
}

func saveIdentityVaultMarker(home string, cfg *Config) {
	m := identityVaultMarkerFor(cfg)
	if home == "" || m.Server == "" || m.Email == "" || m.DeviceID == "" {
		return
	}
	_ = saveJSON(filepath.Join(home, identityVaultMarkerFile), m)
}

// EnsureIdentityVaultEnrolled silently enrolls the local unlocked vault key
// with the server's AIGate identity vault once per <server, email, device>.
// It caches completion both in memory and via a non-secret marker file so
// subsequent daemon sync ticks make zero redundant requests. Never logs key material.
func (e *Engine) EnsureIdentityVaultEnrolled() bool {
	if e == nil || e.Cfg == nil || e.Cfg.IsWorker() || e.Vault == nil || e.API == nil {
		return false
	}
	key := e.Vault.Key()
	if len(key) != crypto.KeySize {
		return false
	}

	now := time.Now()
	e.identityVaultMu.Lock()
	if e.identityVaultDone {
		e.identityVaultMu.Unlock()
		return true
	}
	if !e.identityVaultRetryAfter.IsZero() && now.Before(e.identityVaultRetryAfter) {
		e.identityVaultMu.Unlock()
		return false
	}
	if hasIdentityVaultMarker(e.Home, e.Cfg) {
		e.identityVaultDone = true
		e.identityVaultMu.Unlock()
		return true
	}
	e.identityVaultMu.Unlock()

	_, err := e.API.do("POST", "/v1/auth/aigate/vault", api.AIGateVaultRequest{VaultKey: key}, nil, nil, nil)

	e.identityVaultMu.Lock()
	defer e.identityVaultMu.Unlock()
	if err == nil || StatusOf(err) == http.StatusForbidden {
		saveIdentityVaultMarker(e.Home, e.Cfg)
		e.identityVaultDone = true
		e.identityVaultRetryAfter = time.Time{}
		return true
	}
	if StatusOf(err) == http.StatusNotFound {
		e.identityVaultRetryAfter = time.Now().Add(identityVault404Backoff)
		return false
	}
	e.identityVaultRetryAfter = time.Now().Add(identityVaultErrBackoff)
	return false
}

func enrollAIGateVault(a *API, token string, vaultKey []byte) (bool, error) {
	if len(vaultKey) != crypto.KeySize || token == "" {
		return false, nil
	}
	_, err := a.do("POST", "/v1/auth/aigate/vault", api.AIGateVaultRequest{VaultKey: vaultKey}, nil, map[string]string{"Authorization": "Bearer " + token}, nil)
	if StatusOf(err) == 404 {
		return false, nil // older server without identity-vault enrollment endpoint
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func remainingAttemptsText(n int) string {
	if n == 1 {
		return "1 attempt left"
	}
	return fmt.Sprintf("%d attempts left", n)
}
