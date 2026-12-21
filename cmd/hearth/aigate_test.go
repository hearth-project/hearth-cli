package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/hearth-project/hearth-cli/internal/server"
	_ "modernc.org/sqlite"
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

func signTestJWT(alg, secret string, claims map[string]any) string {
	hdrJSON, _ := json.Marshal(map[string]string{"alg": alg, "typ": "JWT"})
	payJSON, _ := json.Marshal(claims)
	h := base64.RawURLEncoding.EncodeToString(hdrJSON)
	p := base64.RawURLEncoding.EncodeToString(payJSON)
	if alg == "none" {
		return h + "." + p + "."
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(h + "." + p))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return h + "." + p + "." + sig
}

func TestAIGateApiGoUUAP(t *testing.T) {
	const (
		appKey       = "hearth-beta-app"
		initialSec   = "eac-secret-v1"
		rotatedSec   = "eac-secret-v2"
		normalUser   = "Alice.Wang"
		normalEmail  = "alice.wang@example.com"
		outsourceUsr = "v_outsource01"
		routePath    = "/hearth/v1/auth/aigate/attest"
	)

	// Verify mutual exclusion between legacy gateway key and ApiGo EAC config.
	if _, err := server.New(server.Config{
		DataDir:          t.TempDir(),
		AIGateGatewayKey: strings.Repeat("k", 32),
		AIGateAppKey:     appKey,
		AIGateSecretKey:  initialSec,
	}); err == nil {
		t.Fatal("expected error when both AIGateGatewayKey and AIGateAppKey/AIGateSecretKey are set")
	}

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HEARTH_INSTALL_TOKEN", "")

	now := time.Unix(1770000000, 0)

	var (
		mu             sync.Mutex
		activeSecret   = initialSec
		uuapRespCode   = 200
		uuapHTTPStatus = http.StatusOK
		uuapUsername   = normalUser
		uuapEmail      = normalEmail
		useBearerHdr   = false
	)

	// Mock UUAP /session/validate strictly checking form encoding and alphabetical SHA-256 sign.
	uuap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "parse form", http.StatusBadRequest)
			return
		}
		mu.Lock()
		sec := activeSecret
		httpCode := uuapHTTPStatus
		code := uuapRespCode
		uname := uuapUsername
		uemail := uuapEmail
		mu.Unlock()

		if httpCode != http.StatusOK {
			http.Error(w, "uuap error", httpCode)
			return
		}
		required := []string{"apiToken", "appKey", "pToken", "sRandom", "sToken", "timestamp"}
		if r.Form.Get("apiToken") != "true" || r.Form.Get("appKey") != appKey ||
			r.Form.Get("pToken") == "" || r.Form.Get("sToken") == "" ||
			len(r.Form.Get("sRandom")) != 32 || strings.Contains(r.Form.Get("sRandom"), "-") ||
			r.Form.Get("timestamp") == "" {
			http.Error(w, "missing form params", http.StatusBadRequest)
			return
		}
		keys := slices.Clone(required)
		slices.Sort(keys)
		var b strings.Builder
		for _, k := range keys {
			b.WriteString(r.Form.Get(k))
		}
		b.WriteString(sec)
		wantSign := sha256.Sum256([]byte(b.String()))
		if r.Form.Get("sign") != hex.EncodeToString(wantSign[:]) {
			http.Error(w, "invalid sign", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": code,
			"result": map[string]string{
				"username": uname,
				"name":     "Test User",
				"email":    uemail,
			},
		})
	}))
	defer uuap.Close()

	dataDir := t.TempDir()
	startServer := func(sec, emailDomain string) (*server.Server, *httptest.Server) {
		s, err := server.New(server.Config{
			Now:               func() time.Time { return now },
			DataDir:           dataDir,
			Registration:      "closed",
			AIGateAppKey:      appKey,
			AIGateSecretKey:   sec,
			AIGateEnv:         "BETA",
			AIGateUUAPURL:     uuap.URL,
			AIGateEmailDomain: emailDomain,
			AuthPerMin:        1000,
			Dist:              &server.Distribution{PublicURL: "https://example.org", BinaryPath: os.Args[0]},
		})
		if err != nil {
			t.Fatal(err)
		}
		return s, httptest.NewServer(s)
	}

	s1, backend := startServer(initialSec, "uuap.local")
	var backendURL atomic.Value
	backendURL.Store(backend.URL)

	// Mock ApiGo gateway forwarding HS256 JWT (bare or Bearer) with extra JSON field.
	apigo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != routePath || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		var bodyMap map[string]any
		_ = json.Unmarshal(rawBody, &bodyMap)
		bodyMap["apigo_trace_id"] = "trace-123"
		forwarded, _ := json.Marshal(bodyMap)

		mu.Lock()
		sec := activeSecret
		bearer := useBearerHdr
		mu.Unlock()

		jwtTok := signTestJWT("HS256", sec, map[string]any{
			"pToken":     "PT-test-ptoken",
			"sToken":     "ST-test-stoken",
			"iss":        "uuap",
			"fromAppKey": "aigate-platform-caller",
			"exp":        now.Add(5 * time.Minute).Unix(),
			"iat":        now.Unix(),
			"ttl":        "300",
			"jti":        "jti-1",
		})
		req, err := http.NewRequest(http.MethodPost, backendURL.Load().(string)+"/v1/auth/aigate/attest", bytes.NewReader(forwarded))
		if err != nil {
			t.Error(err)
			return
		}
		if bearer {
			req.Header.Set("Authorization", "Bearer "+jwtTok)
		} else {
			req.Header.Set("Authorization", jwtTok)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer apigo.Close()

	// Mock aigate-cli verifying -e BETA and non-/open-plat/ path; prints stdout response.
	binDir := t.TempDir()
	mockScript := `#!/bin/sh
case "$1" in
 login)
   test "$*" = 'login -f --qrcode -e BETA'
   ;;
 user)
   test "$*" = 'user -p email -e BETA'
   if [ -n "$MOCK_USER_EMAIL_EMPTY" ]; then
     exit 1
   fi
   echo "$MOCK_USER_EMAIL"
   ;;
 request)
   test "$2" = '-m' && test "$3" = 'POST' && test "$4" = '-p' && test "$8" = '-d' && test "$10" = '-e' && test "$11" = 'BETA'
   exec curl --noproxy '*' -fsS -H 'Content-Type: application/json' -d "$9" "$APIGO_TEST_URL$5"
   ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "aigate-cli"), []byte(mockScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("APIGO_TEST_URL", apigo.URL)
	t.Setenv("HEARTH_AIGATE_PATH", routePath)
	t.Setenv("HEARTH_AIGATE_ENV", "BETA")
	t.Setenv("MOCK_USER_EMAIL", normalEmail)

	// 1. First QR login with bare HS256 JWT under registration=closed creates account & vault.
	dev1 := t.TempDir()
	t.Setenv("HEARTH_HOME", dev1)
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--aigate", "--server", backend.URL, "--device", "mac-1"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("first ApiGo QR login (bare JWT) failed: %v", err)
	}
	e1, err := client.NewEngine(dev1)
	if err != nil {
		t.Fatal(err)
	}
	if err := e1.SetSecret(client.Secret{Name: "apigo-secret", Value: []byte("e2ee-roundtrip")}); err != nil {
		t.Fatal(err)
	}

	// 2. Second device with Bearer HS256 JWT unlocks the same E2EE vault without master password.
	mu.Lock()
	useBearerHdr = true
	mu.Unlock()
	dev2 := t.TempDir()
	scan, err := client.ScanAIGate(t.Context(), normalEmail)
	if err != nil {
		t.Fatalf("second device ScanAIGate (Bearer JWT) failed: %v", err)
	}
	noPassword := func() ([]byte, error) { t.Fatal("unexpected password prompt"); return nil, nil }
	if _, err := scan.Login(dev2, backend.URL, "mac-2", "", noPassword); err != nil {
		t.Fatalf("second device login failed: %v", err)
	}
	e2, err := client.NewEngine(dev2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e2.Secret("apigo-secret")
	if err != nil || !bytes.Equal(got.Value, []byte("e2ee-roundtrip")) {
		t.Fatalf("second device vault read: got=%q err=%v", got.Value, err)
	}

	// 3. Rotate EAC secretKey (restart server on same DataDir): existing user's vault still unlocks.
	backend.Close()
	s1.Close()
	mu.Lock()
	activeSecret = rotatedSec
	mu.Unlock()
	s2, backend2 := startServer(rotatedSec, "uuap.local")
	defer backend2.Close()
	defer s2.Close()
	backendURL.Store(backend2.URL)

	dev3 := t.TempDir()
	scan, err = client.ScanAIGate(t.Context(), normalEmail)
	if err != nil {
		t.Fatalf("post-rotation ScanAIGate failed: %v", err)
	}
	if _, err := scan.Login(dev3, backend2.URL, "mac-3", "", noPassword); err != nil {
		t.Fatalf("post-rotation login failed (vault key must be decoupled from EAC secretKey): %v", err)
	}
	e3, err := client.NewEngine(dev3)
	if err != nil {
		t.Fatal(err)
	}
	got3, err := e3.Secret("apigo-secret")
	if err != nil || !bytes.Equal(got3.Value, []byte("e2ee-roundtrip")) {
		t.Fatalf("post-rotation vault read: got=%q err=%v", got3.Value, err)
	}

	// 4. Outsourced account with empty UUAP email + empty `aigate-cli user -p email` succeeds via fallback domain.
	mu.Lock()
	uuapUsername = outsourceUsr
	uuapEmail = ""
	mu.Unlock()
	t.Setenv("MOCK_USER_EMAIL_EMPTY", "1")
	devOut := t.TempDir()
	scan, err = client.ScanAIGate(t.Context(), "")
	if err != nil {
		t.Fatalf("outsource account ScanAIGate failed: %v", err)
	}
	if scan.Email != outsourceUsr+"@uuap.local" {
		t.Fatalf("expected fallback email %s@uuap.local, got %q", outsourceUsr, scan.Email)
	}
	if _, err := scan.Login(devOut, backend2.URL, "mac-out", "", noPassword); err != nil {
		t.Fatalf("outsource account login failed: %v", err)
	}

	// 5. Negative security checks on /v1/auth/aigate/attest.
	validBody := `{"challenge":"` + strings.Repeat("a", 64) + `"}`
	postAttest := func(baseURL, auth string) int {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/aigate/attest", strings.NewReader(validBody))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	baseClaims := func() map[string]any {
		return map[string]any{
			"pToken": "PT-ok",
			"sToken": "ST-ok",
			"iss":    "uuap",
			"exp":    now.Add(time.Minute).Unix(),
			"iat":    now.Unix(),
		}
	}

	// Forged signature.
	if st := postAttest(backend2.URL, signTestJWT("HS256", "wrong-secret", baseClaims())); st != 403 {
		t.Fatalf("forged JWT signature: got %d want 403", st)
	}
	// alg: none.
	if st := postAttest(backend2.URL, signTestJWT("none", rotatedSec, baseClaims())); st != 403 {
		t.Fatalf("alg none JWT: got %d want 403", st)
	}
	// Expired beyond 30s skew.
	expClaims := baseClaims()
	expClaims["exp"] = now.Add(-31 * time.Second).Unix()
	if st := postAttest(backend2.URL, signTestJWT("HS256", rotatedSec, expClaims)); st != 403 {
		t.Fatalf("expired JWT: got %d want 403", st)
	}
	// Wrong issuer.
	issClaims := baseClaims()
	issClaims["iss"] = "evil"
	if st := postAttest(backend2.URL, signTestJWT("HS256", rotatedSec, issClaims)); st != 403 {
		t.Fatalf("wrong issuer JWT: got %d want 403", st)
	}
	// UUAP non-200 code.
	mu.Lock()
	uuapRespCode = 401
	mu.Unlock()
	if st := postAttest(backend2.URL, signTestJWT("HS256", rotatedSec, baseClaims())); st != 403 {
		t.Fatalf("UUAP code 401: got %d want 403", st)
	}
	// UUAP HTTP 500.
	mu.Lock()
	uuapRespCode = 200
	uuapHTTPStatus = http.StatusInternalServerError
	mu.Unlock()
	if st := postAttest(backend2.URL, signTestJWT("HS256", rotatedSec, baseClaims())); st != 403 {
		t.Fatalf("UUAP HTTP 500: got %d want 403", st)
	}

	// 6. Without AIGateEmailDomain, UUAP account without email is rejected with 403.
	mu.Lock()
	uuapHTTPStatus = http.StatusOK
	uuapRespCode = 200
	uuapUsername = outsourceUsr
	uuapEmail = ""
	mu.Unlock()
	sNoDomain, err := server.New(server.Config{
		Now:             func() time.Time { return now },
		DataDir:         t.TempDir(),
		Registration:    "closed",
		AIGateAppKey:    appKey,
		AIGateSecretKey: rotatedSec,
		AIGateUUAPURL:   uuap.URL,
		AuthPerMin:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sNoDomain.Close()
	bNoDomain := httptest.NewServer(sNoDomain)
	defer bNoDomain.Close()
	if st := postAttest(bNoDomain.URL, signTestJWT("HS256", rotatedSec, baseClaims())); st != 403 {
		t.Fatalf("missing email without fallback domain: got %d want 403", st)
	}
}

func TestAIGateEACDirectOAuth2(t *testing.T) {
	const (
		appKey      = "hearth-eac-app"
		secretKey   = "hearth-eac-secret"
		normalUser  = "Bob.Chen"
		normalEmail = "bob.chen@example.org"
		outUser     = "v_outsource_eac"
	)

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HOME", t.TempDir())
	// Ensure no aigate-cli is available on PATH: direct EAC mode needs zero CLI dependency.
	t.Setenv("PATH", t.TempDir())

	type issuedCode struct {
		redirectURI string
		username    string
		sub         string
		email       string
	}
	var (
		mu         sync.Mutex
		codes      = map[string]issuedCode{}
		tokens     = map[string]issuedCode{}
		nextUser   = normalUser
		nextSub    = "bob.chen"
		nextEmail  = normalEmail
		denyOAuth  = false
		tamperStat = false
		lastState  = ""
		lastCBURL  = ""
	)

	// Mock EAC OAuth2.0 / OIDC provider.
	eac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2.0/authorize":
			q := r.URL.Query()
			if q.Get("response_type") != "code" || q.Get("client_id") != appKey || q.Get("redirect_uri") == "" || q.Get("state") == "" {
				http.Error(w, "invalid authorize params", http.StatusBadRequest)
				return
			}
			redir, err := url.Parse(q.Get("redirect_uri"))
			if err != nil {
				http.Error(w, "bad redirect_uri", http.StatusBadRequest)
				return
			}
			mu.Lock()
			deny := denyOAuth
			tamper := tamperStat
			u := issuedCode{redirectURI: q.Get("redirect_uri"), username: nextUser, sub: nextSub, email: nextEmail}
			st := q.Get("state")
			lastState = st
			mu.Unlock()

			rq := redir.Query()
			if tamper {
				rq.Set("state", "tampered-state")
			} else {
				rq.Set("state", st)
			}
			if deny {
				rq.Set("error", "access_denied")
				rq.Set("error_description", "user cancelled")
			} else {
				code := "CT-" + hex.EncodeToString(crypto.RandomBytes(8))
				mu.Lock()
				codes[code] = u
				mu.Unlock()
				rq.Set("code", code)
			}
			redir.RawQuery = rq.Encode()
			mu.Lock()
			lastCBURL = redir.String()
			mu.Unlock()
			http.Redirect(w, r, redir.String(), http.StatusFound)

		case "/oauth2.0/token":
			if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
				http.Error(w, "bad token request", http.StatusBadRequest)
				return
			}
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "authorization_code" ||
				r.Form.Get("client_id") != appKey ||
				r.Form.Get("client_secret") != secretKey {
				http.Error(w, "invalid client credentials", http.StatusUnauthorized)
				return
			}
			code := r.Form.Get("code")
			mu.Lock()
			entry, ok := codes[code]
			if ok {
				delete(codes, code)
			}
			mu.Unlock()
			if !ok || entry.redirectURI != r.Form.Get("redirect_uri") {
				http.Error(w, "invalid code or redirect_uri", http.StatusBadRequest)
				return
			}
			accessTok := "ATT-" + hex.EncodeToString(crypto.RandomBytes(8))
			mu.Lock()
			tokens[accessTok] = entry
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username":     entry.username,
				"access_token": accessTok,
				"token_type":   "Bearer",
				"expires_in":   3600,
			})

		case "/oauth2.0/userinfo":
			tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				http.Error(w, "missing bearer", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			entry, exists := tokens[tok]
			mu.Unlock()
			if !exists {
				http.Error(w, "unknown token", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sub":   entry.sub,
				"name":  "Test User",
				"email": entry.email,
			})

		default:
			http.NotFound(w, r)
		}
	}))
	defer eac.Close()

	dataDir := t.TempDir()
	now := time.Unix(1771000000, 0)

	// 1. Direct server callback mode (AIGateRedirectURL == "").
	sDirect, err := server.New(server.Config{
		Now:               func() time.Time { return now },
		DataDir:           dataDir,
		Registration:      "closed",
		AIGateAppKey:      appKey,
		AIGateSecretKey:   secretKey,
		AIGateUUAPURL:     eac.URL,
		AIGateEmailDomain: "uuap.local",
		AuthPerMin:        1000,
		EnrollPerMin:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sDirect.Close()
	bDirect := httptest.NewServer(sDirect)
	defer bDirect.Close()

	var (
		browserStatus atomic.Int32
		browserBody   atomic.Value
	)
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			browserStatus.Store(int32(resp.StatusCode))
			browserBody.Store(string(b))
		}()
	}

	// First login creates account & E2EE vault under registration=closed.
	dev1 := t.TempDir()
	t.Setenv("HEARTH_HOME", dev1)
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--aigate", "--server", bDirect.URL, "--device", "eac-dev-1"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("direct EAC first login failed: %v", err)
	}
	if st := browserStatus.Load(); st != http.StatusOK {
		t.Fatalf("expected 200 callback HTML, got %d (%v)", st, browserBody.Load())
	}
	if body, _ := browserBody.Load().(string); !strings.Contains(body, normalEmail) {
		t.Fatalf("callback HTML missing email %q: %s", normalEmail, body)
	}
	e1, err := client.NewEngine(dev1)
	if err != nil {
		t.Fatal(err)
	}
	if err := e1.SetSecret(client.Secret{Name: "eac-secret", Value: []byte("direct-e2ee-ok")}); err != nil {
		t.Fatal(err)
	}

	// Replay of already-used callback URL/state must fail with 403.
	mu.Lock()
	replayURL := lastCBURL
	usedState := lastState
	mu.Unlock()
	if resp, err := http.Get(replayURL); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("callback replay: got %d want 403", resp.StatusCode)
		}
	}
	// Polling with already-consumed or mismatched challenge must fail with 403.
	if resp, err := http.Post(bDirect.URL+"/v1/auth/aigate/poll", "application/json",
		strings.NewReader(`{"state":"`+usedState+`","challenge":"`+strings.Repeat("b", 64)+`"}`)); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("consumed/mismatched poll: got %d want 403", resp.StatusCode)
		}
	}

	// Second device unlocks the same E2EE vault without master password.
	dev2 := t.TempDir()
	scan, err := client.ScanAIGateForServer(t.Context(), dev2, bDirect.URL, normalEmail)
	if err != nil {
		t.Fatalf("second device direct EAC scan failed: %v", err)
	}
	noPassword := func() ([]byte, error) { t.Fatal("unexpected password prompt"); return nil, nil }
	if _, err := scan.Login(dev2, bDirect.URL, "eac-dev-2", "", noPassword); err != nil {
		t.Fatalf("second device login failed: %v", err)
	}
	e2, err := client.NewEngine(dev2)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := e2.Secret("eac-secret")
	if err != nil || !bytes.Equal(got2.Value, []byte("direct-e2ee-ok")) {
		t.Fatalf("second device vault read: got=%q err=%v", got2.Value, err)
	}

	// OAuth2 error=access_denied fails fast during poll.
	mu.Lock()
	denyOAuth = true
	mu.Unlock()
	if _, err := client.ScanAIGateForServer(t.Context(), dev2, bDirect.URL, ""); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("expected access_denied error, got: %v", err)
	}
	mu.Lock()
	denyOAuth = false
	mu.Unlock()

	// 2. Loopback relay mode (AIGateRedirectURL == "loopback"), sharing same DataDir.
	sLoop, err := server.New(server.Config{
		Now:               func() time.Time { return now },
		DataDir:           dataDir,
		Registration:      "closed",
		AIGateAppKey:      appKey,
		AIGateSecretKey:   secretKey,
		AIGateUUAPURL:     eac.URL,
		AIGateRedirectURL: "loopback",
		AIGateEmailDomain: "uuap.local",
		AuthPerMin:        1000,
		EnrollPerMin:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sLoop.Close()
	bLoop := httptest.NewServer(sLoop)
	defer bLoop.Close()

	// Open-redirect protection: reject non-loopback redirect URI.
	if resp, err := http.Post(bLoop.URL+"/v1/auth/aigate/start", "application/json",
		strings.NewReader(`{"challenge":"`+strings.Repeat("c", 64)+`","loopback_redirect_uri":"https://evil.example/callback"}`)); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("open redirect loopback URI: got %d want 400", resp.StatusCode)
		}
	}

	// Third device logs in via loopback relay and unlocks the same E2EE vault.
	dev3 := t.TempDir()
	t.Setenv("HEARTH_HOME", dev3)
	cmd3 := loginCmd()
	cmd3.SilenceUsage = true
	cmd3.SilenceErrors = true
	cmd3.SetArgs([]string{"--aigate", "--server", bLoop.URL, "--device", "eac-loop-3"})
	if err := cmd3.Execute(); err != nil {
		t.Fatalf("loopback EAC login failed: %v", err)
	}
	e3, err := client.NewEngine(dev3)
	if err != nil {
		t.Fatal(err)
	}
	got3, err := e3.Secret("eac-secret")
	if err != nil || !bytes.Equal(got3.Value, []byte("direct-e2ee-ok")) {
		t.Fatalf("loopback device vault read: got=%q err=%v", got3.Value, err)
	}

	// Loopback state mismatch rejected on client side.
	mu.Lock()
	tamperStat = true
	mu.Unlock()
	if _, err := client.ScanAIGateForServer(t.Context(), dev3, bLoop.URL, ""); err == nil || !strings.Contains(err.Error(), "state mismatch") {
		t.Fatalf("expected loopback state mismatch error, got: %v", err)
	}
	mu.Lock()
	tamperStat = false
	mu.Unlock()

	// 3. Missing email fallback (using userinfo.sub when tokenResp.username is empty).
	mu.Lock()
	nextUser = ""
	nextSub = outUser
	nextEmail = ""
	mu.Unlock()
	devOut := t.TempDir()
	scanOut, err := client.ScanAIGateForServer(t.Context(), devOut, bLoop.URL, "")
	if err != nil {
		t.Fatalf("outsource EAC fallback failed: %v", err)
	}
	if scanOut.Email != outUser+"@uuap.local" {
		t.Fatalf("expected %s@uuap.local, got %q", outUser, scanOut.Email)
	}
	if _, err := scanOut.Login(devOut, bLoop.URL, "eac-out", "", noPassword); err != nil {
		t.Fatalf("outsource EAC login failed: %v", err)
	}

	// 4. Without AIGateEmailDomain, missing email is rejected with 403.
	sNoDomain, err := server.New(server.Config{
		Now:               func() time.Time { return now },
		DataDir:           t.TempDir(),
		Registration:      "closed",
		AIGateAppKey:      appKey,
		AIGateSecretKey:   secretKey,
		AIGateUUAPURL:     eac.URL,
		AIGateRedirectURL: "loopback",
		AuthPerMin:        1000,
		EnrollPerMin:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sNoDomain.Close()
	bNoDomain := httptest.NewServer(sNoDomain)
	defer bNoDomain.Close()
	if _, err := client.ScanAIGateForServer(t.Context(), t.TempDir(), bNoDomain.URL, ""); client.StatusOf(err) != 403 {
		t.Fatalf("missing email without fallback domain: got err=%v (status=%d) want 403", err, client.StatusOf(err))
	}
}

func TestAIGateEnvFileLoading(t *testing.T) {
	keys := []string{
		"HEARTH_AIGATE_GATEWAY_KEY",
		"HEARTH_AIGATE_APP_KEY",
		"HEARTH_AIGATE_SECRET_KEY",
		"HEARTH_AIGATE_ENV",
		"HEARTH_AIGATE_UUAP_URL",
		"HEARTH_AIGATE_REDIRECT_URL",
		"HEARTH_AIGATE_VAULT_KEY",
		"HEARTH_AIGATE_EMAIL_DOMAIN",
	}
	unsetAll := func(t *testing.T) {
		t.Helper()
		for _, k := range keys {
			t.Setenv(k, "")
			if err := os.Unsetenv(k); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("missing file is ignored", func(t *testing.T) {
		unsetAll(t)
		var cfg server.Config
		if err := applyAIGateConfig(&cfg, t.TempDir()); err != nil {
			t.Fatalf("unexpected error for missing aigate.env: %v", err)
		}
		if cfg.AIGateAppKey != "" || cfg.AIGateSecretKey != "" {
			t.Fatalf("expected empty config, got %+v", cfg)
		}
	})

	t.Run("parses comments export quotes and respects env precedence", func(t *testing.T) {
		unsetAll(t)
		dir := t.TempDir()
		content := strings.Join([]string{
			"# AIGate production config",
			"",
			"export HEARTH_AIGATE_APP_KEY='app-from-file'",
			`HEARTH_AIGATE_SECRET_KEY="sec\"ret\\#1" # inline comment`,
			"  export   HEARTH_AIGATE_ENV = BETA # beta env",
			"HEARTH_AIGATE_UUAP_URL=https://itebeta.baidu.com",
			"HEARTH_AIGATE_REDIRECT_URL='http://host.example:8788/v1/auth/aigate/callback'",
			"HEARTH_AIGATE_VAULT_KEY=0123456789abcdef0123456789abcdef#keep",
			`HEARTH_AIGATE_EMAIL_DOMAIN="uuap.local"`,
			"UNRELATED_KEY=ignored",
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(dir, "aigate.env"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		var cfg server.Config
		if err := applyAIGateConfig(&cfg, dir); err != nil {
			t.Fatalf("applyAIGateConfig failed: %v", err)
		}
		if cfg.AIGateAppKey != "app-from-file" {
			t.Fatalf("AIGateAppKey = %q", cfg.AIGateAppKey)
		}
		if cfg.AIGateSecretKey != `sec"ret\#1` {
			t.Fatalf("AIGateSecretKey = %q", cfg.AIGateSecretKey)
		}
		if cfg.AIGateEnv != "BETA" {
			t.Fatalf("AIGateEnv = %q", cfg.AIGateEnv)
		}
		if cfg.AIGateUUAPURL != "https://itebeta.baidu.com" {
			t.Fatalf("AIGateUUAPURL = %q", cfg.AIGateUUAPURL)
		}
		if cfg.AIGateRedirectURL != "http://host.example:8788/v1/auth/aigate/callback" {
			t.Fatalf("AIGateRedirectURL = %q", cfg.AIGateRedirectURL)
		}
		if cfg.AIGateVaultKey != "0123456789abcdef0123456789abcdef#keep" {
			t.Fatalf("AIGateVaultKey = %q", cfg.AIGateVaultKey)
		}
		if cfg.AIGateEmailDomain != "uuap.local" {
			t.Fatalf("AIGateEmailDomain = %q", cfg.AIGateEmailDomain)
		}

		// Process environment variables take precedence over aigate.env (including explicit empty value).
		t.Setenv("HEARTH_AIGATE_ENV", "PROD")
		t.Setenv("HEARTH_AIGATE_REDIRECT_URL", "")
		var cfg2 server.Config
		if err := applyAIGateConfig(&cfg2, dir); err != nil {
			t.Fatalf("applyAIGateConfig with env override failed: %v", err)
		}
		if cfg2.AIGateEnv != "PROD" {
			t.Fatalf("env override AIGateEnv = %q want PROD", cfg2.AIGateEnv)
		}
		if cfg2.AIGateRedirectURL != "" {
			t.Fatalf("empty env override AIGateRedirectURL = %q want empty", cfg2.AIGateRedirectURL)
		}
		if cfg2.AIGateAppKey != "app-from-file" {
			t.Fatalf("unset env should still use file value, got %q", cfg2.AIGateAppKey)
		}
	})

	t.Run("malformed line returns error", func(t *testing.T) {
		unsetAll(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "aigate.env"), []byte("HEARTH_AIGATE_APP_KEY='unterminated\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var cfg server.Config
		if err := applyAIGateConfig(&cfg, dir); err == nil {
			t.Fatal("expected error for unterminated quote in aigate.env")
		}
	})
}

func TestAIGateBootstrapCallbackEndToEnd(t *testing.T) {
	const (
		appKey    = "hearth-bootstrap-app"
		secretKey = "hearth-bootstrap-secret"
		userEmail = "bootstrap-user@example.org"
	)

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	var (
		mu             sync.Mutex
		expectedRedir  string
		issuedAuthCode string
	)
	eac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2.0/authorize":
			q := r.URL.Query()
			mu.Lock()
			wantRedir := expectedRedir
			code := "CT-bootstrap-code"
			issuedAuthCode = code
			mu.Unlock()
			if q.Get("redirect_uri") != wantRedir {
				http.Error(w, "unexpected redirect_uri: "+q.Get("redirect_uri"), http.StatusBadRequest)
				return
			}
			redir, _ := url.Parse(wantRedir)
			rq := redir.Query()
			rq.Set("code", code)
			rq.Set("state", q.Get("state"))
			redir.RawQuery = rq.Encode()
			http.Redirect(w, r, redir.String(), http.StatusFound)
		case "/oauth2.0/token":
			_ = r.ParseForm()
			mu.Lock()
			wantRedir := expectedRedir
			wantCode := issuedAuthCode
			mu.Unlock()
			if r.Form.Get("code") != wantCode || r.Form.Get("redirect_uri") != wantRedir ||
				r.Form.Get("client_id") != appKey || r.Form.Get("client_secret") != secretKey {
				http.Error(w, "invalid token exchange", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username":     "bootstrapuser",
				"access_token": "AT-bootstrap",
			})
		case "/oauth2.0/userinfo":
			if r.Header.Get("Authorization") != "Bearer AT-bootstrap" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sub":   "bootstrapuser",
				"email": userEmail,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer eac.Close()

	// Spin up a separate HTTP listener representing --bootstrap-addr (e.g. :8788).
	var bootstrapHandler http.Handler
	bootstrapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bootstrapHandler.ServeHTTP(w, r)
	}))
	defer bootstrapSrv.Close()

	callbackURL := bootstrapSrv.URL + "/v1/auth/aigate/callback"
	mu.Lock()
	expectedRedir = callbackURL
	mu.Unlock()

	srv, err := server.New(server.Config{
		DataDir:           t.TempDir(),
		Registration:      "closed",
		AIGateAppKey:      appKey,
		AIGateSecretKey:   secretKey,
		AIGateUUAPURL:     eac.URL,
		AIGateRedirectURL: callbackURL,
		AuthPerMin:        1000,
		EnrollPerMin:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	bootstrapHandler = srv.BootstrapHandler()

	// Main API server (represents 8787 HTTPS).
	mainSrv := httptest.NewServer(srv)
	defer mainSrv.Close()

	var browserStatus atomic.Int32
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			browserStatus.Store(int32(resp.StatusCode))
		}()
	}

	dev := t.TempDir()
	t.Setenv("HEARTH_HOME", dev)
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--aigate", "--server", mainSrv.URL, "--device", "bootstrap-cb-dev"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("login via bootstrap HTTP callback failed: %v", err)
	}
	if st := browserStatus.Load(); st != http.StatusOK {
		t.Fatalf("bootstrap callback status = %d want 200", st)
	}
	cfg, err := client.LoadConfig(dev)
	if err != nil || cfg.Email != userEmail {
		t.Fatalf("expected logged in as %s, got cfg=%+v err=%v", userEmail, cfg, err)
	}
}

func TestAIGateLegacyPasswordVaultEnroll(t *testing.T) {
	const (
		appKey    = "legacy-eac-app"
		secretKey = "legacy-eac-secret"
	)

	origKDF := client.KDF
	client.KDF = crypto.KDFParams{Time: 1, MemoryKiB: 19 * 1024, Threads: 1}
	defer func() { client.KDF = origKDF }()

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_PASSWORD", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	type eacIdentity struct {
		username string
		email    string
	}
	var (
		mu       sync.Mutex
		curIdent eacIdentity
		codeSeq  int
		codes    = map[string]eacIdentity{}
		tokens   = map[string]eacIdentity{}
	)
	setIdentity := func(username, email string) {
		mu.Lock()
		curIdent = eacIdentity{username: username, email: email}
		mu.Unlock()
	}

	eac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2.0/authorize":
			q := r.URL.Query()
			mu.Lock()
			codeSeq++
			code := "CT-legacy-" + string(rune('0'+codeSeq))
			if codeSeq >= 10 {
				code = "CT-legacy-" + hex.EncodeToString(crypto.RandomBytes(4))
			}
			codes[code] = curIdent
			mu.Unlock()
			redir, err := url.Parse(q.Get("redirect_uri"))
			if err != nil {
				http.Error(w, "bad redirect_uri", http.StatusBadRequest)
				return
			}
			rq := redir.Query()
			rq.Set("code", code)
			rq.Set("state", q.Get("state"))
			redir.RawQuery = rq.Encode()
			http.Redirect(w, r, redir.String(), http.StatusFound)
		case "/oauth2.0/token":
			_ = r.ParseForm()
			code := r.Form.Get("code")
			mu.Lock()
			ident, ok := codes[code]
			delete(codes, code)
			tok := "AT-" + hex.EncodeToString(crypto.RandomBytes(8))
			if ok {
				tokens[tok] = ident
			}
			mu.Unlock()
			if !ok {
				http.Error(w, "invalid code", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username":     ident.username,
				"access_token": tok,
			})
		case "/oauth2.0/userinfo":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Lock()
			ident, ok := tokens[tok]
			mu.Unlock()
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sub":   ident.username,
				"email": ident.email,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer eac.Close()

	dataDir := t.TempDir()
	srv, err := server.New(server.Config{
		DataDir:         dataDir,
		Registration:    "open",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	backend := httptest.NewServer(srv)
	defer backend.Close()

	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	db, err := sql.Open("sqlite", filepath.Join(dataDir, "hearth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	readIdentityCols := func(email string) (wrapped, salt, hash []byte) {
		t.Helper()
		if err := db.QueryRow(`SELECT enc_vault_key_identity, identity_salt, identity_hash FROM users WHERE email=?`, email).Scan(&wrapped, &salt, &hash); err != nil {
			t.Fatalf("query identity cols for %s: %v", email, err)
		}
		return wrapped, salt, hash
	}

	noPassword := func() ([]byte, error) {
		t.Fatal("unexpected master password prompt")
		return nil, nil
	}

	// 1. Legacy password account: 3 wrong attempts fail with 401 "incorrect master password";
	//    next scan retries empty -> wrong -> right within a single grant, auto-enrolls
	//    enc_vault_key_identity, then logout re-login and new-device login need no password.
	const legacy1Email = "legacy1@example.com"
	const legacy1Pass = "MasterPass123!"
	seed1 := t.TempDir()
	if _, err := client.Register(seed1, backend.URL, legacy1Email, []byte(legacy1Pass), ""); err != nil {
		t.Fatalf("register legacy1: %v", err)
	}
	_, err = client.Login(seed1, backend.URL, legacy1Email, []byte(legacy1Pass), "seed-1")
	if err != nil {
		t.Fatalf("password login legacy1: %v", err)
	}
	eSeed1, err := client.NewEngine(seed1)
	if err != nil {
		t.Fatal(err)
	}
	if err := eSeed1.SetSecret(client.Secret{Name: "legacy-secret", Value: []byte("still-readable")}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Logout(seed1); err != nil {
		t.Fatalf("logout seed1: %v", err)
	}
	if w, _, _ := readIdentityCols(legacy1Email); len(w) != 0 {
		t.Fatalf("expected empty enc_vault_key_identity before QR login, got %d bytes", len(w))
	}

	setIdentity("legacy1", legacy1Email)

	// Verify 3 wrong passwords fail with 401 "incorrect master password".
	scanWrong, err := client.ScanAIGateForServer(t.Context(), seed1, backend.URL, legacy1Email)
	if err != nil {
		t.Fatalf("scanWrong: %v", err)
	}
	wrongCalls := 0
	_, err = scanWrong.Login(seed1, backend.URL, "mac-wrong", "", func() ([]byte, error) {
		wrongCalls++
		return []byte("WrongPass!"), nil
	})
	if client.StatusOf(err) != http.StatusUnauthorized || !strings.Contains(err.Error(), "incorrect master password") {
		t.Fatalf("3 wrong passwords: got err=%v, want 401 incorrect master password", err)
	}
	if wrongCalls != 3 {
		t.Fatalf("wrong password attempts = %d want 3", wrongCalls)
	}
	if w, _, _ := readIdentityCols(legacy1Email); len(w) != 0 {
		t.Fatalf("failed login should not populate enc_vault_key_identity")
	}

	// Single scan: attempt 1 empty (intercepted locally), attempt 2 wrong (401, grant retained),
	// attempt 3 correct -> succeeds and auto-enrolls enc_vault_key_identity.
	dev1 := t.TempDir()
	scan1, err := client.ScanAIGateForServer(t.Context(), dev1, backend.URL, legacy1Email)
	if err != nil {
		t.Fatalf("scan1: %v", err)
	}
	inputs := [][]byte{{}, []byte("StillWrong!"), []byte(legacy1Pass)}
	idx := 0
	cfgDev1, err := scan1.Login(dev1, backend.URL, "mac-legacy-1", "", func() ([]byte, error) {
		if idx >= len(inputs) {
			t.Fatalf("too many password prompts: %d", idx+1)
		}
		p := inputs[idx]
		idx++
		return p, nil
	})
	if err != nil {
		t.Fatalf("legacy1 first QR unlock with retries failed: %v", err)
	}
	if idx != 3 {
		t.Fatalf("expected 3 password prompt calls (empty, wrong, right), got %d", idx)
	}
	wrapped1, salt1, hash1 := readIdentityCols(legacy1Email)
	if len(wrapped1) == 0 || len(salt1) == 0 || len(hash1) == 0 {
		t.Fatalf("expected identity vault columns populated, got len(wrapped)=%d len(salt)=%d len(hash)=%d", len(wrapped1), len(salt1), len(hash1))
	}

	// Direct /v1/auth/aigate/vault rejects bad key size with 400 and is idempotent (does not overwrite).
	{
		badBody, _ := json.Marshal(map[string]any{"vault_key": crypto.RandomBytes(16)})
		req, _ := http.NewRequest(http.MethodPost, backend.URL+"/v1/auth/aigate/vault", bytes.NewReader(badBody))
		req.Header.Set("Authorization", "Bearer "+cfgDev1.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad vault_key size status = %d want 400", resp.StatusCode)
		}

		dupBody, _ := json.Marshal(map[string]any{"vault_key": crypto.RandomBytes(crypto.KeySize)})
		req2, _ := http.NewRequest(http.MethodPost, backend.URL+"/v1/auth/aigate/vault", bytes.NewReader(dupBody))
		req2.Header.Set("Authorization", "Bearer "+cfgDev1.Token)
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := http.DefaultClient.Do(req2)
		if err != nil {
			t.Fatal(err)
		}
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusNoContent {
			t.Fatalf("idempotent /v1/auth/aigate/vault status = %d want 204", resp2.StatusCode)
		}
		wrappedAfter, _, _ := readIdentityCols(legacy1Email)
		if !bytes.Equal(wrappedAfter, wrapped1) {
			t.Fatal("idempotent /v1/auth/aigate/vault overwrote existing enc_vault_key_identity")
		}
	}

	// Verify dev1 can read legacy vault secret, then logout and re-login with zero password.
	eDev1, err := client.NewEngine(dev1)
	if err != nil {
		t.Fatal(err)
	}
	if sec, err := eDev1.Secret("legacy-secret"); err != nil || string(sec.Value) != "still-readable" {
		t.Fatalf("dev1 secret read: got %q err=%v", sec.Value, err)
	}
	if _, err := client.Logout(dev1); err != nil {
		t.Fatalf("logout dev1: %v", err)
	}
	scanRelogin, err := client.ScanAIGateForServer(t.Context(), dev1, backend.URL, legacy1Email)
	if err != nil {
		t.Fatalf("scanRelogin: %v", err)
	}
	if _, err := scanRelogin.Login(dev1, backend.URL, "mac-legacy-1-relogin", "", noPassword); err != nil {
		t.Fatalf("re-login after logout should not require master password: %v", err)
	}
	eDev1Again, err := client.NewEngine(dev1)
	if err != nil {
		t.Fatal(err)
	}
	if sec, err := eDev1Again.Secret("legacy-secret"); err != nil || string(sec.Value) != "still-readable" {
		t.Fatalf("dev1 re-login secret read: got %q err=%v", sec.Value, err)
	}

	// Brand new device signs in with zero password and decrypts the same legacy vault.
	dev2 := t.TempDir()
	scanFresh, err := client.ScanAIGateForServer(t.Context(), dev2, backend.URL, legacy1Email)
	if err != nil {
		t.Fatalf("scanFresh: %v", err)
	}
	if _, err := scanFresh.Login(dev2, backend.URL, "mac-legacy-2", "", noPassword); err != nil {
		t.Fatalf("new device QR login should not require master password: %v", err)
	}
	eDev2, err := client.NewEngine(dev2)
	if err != nil {
		t.Fatal(err)
	}
	if sec, err := eDev2.Secret("legacy-secret"); err != nil || string(sec.Value) != "still-readable" {
		t.Fatalf("new device secret read: got %q err=%v", sec.Value, err)
	}

	// 2. Already-logged-in legacy password account runs `hearth login --aigate` once:
	//    auto-enrolls enc_vault_key_identity via Bearer renewal path, so a new device unlocks passwordlessly.
	const legacy2Email = "legacy2@example.com"
	const legacy2Pass = "LegacyPass2!"
	loggedInDev := t.TempDir()
	if _, err := client.Register(loggedInDev, backend.URL, legacy2Email, []byte(legacy2Pass), ""); err != nil {
		t.Fatalf("register legacy2: %v", err)
	}
	cfgBefore, err := client.Login(loggedInDev, backend.URL, legacy2Email, []byte(legacy2Pass), "mac-existing")
	if err != nil {
		t.Fatalf("password login legacy2: %v", err)
	}
	eLoggedIn, err := client.NewEngine(loggedInDev)
	if err != nil {
		t.Fatal(err)
	}
	if err := eLoggedIn.SetSecret(client.Secret{Name: "renew-secret", Value: []byte("renew-enroll-ok")}); err != nil {
		t.Fatal(err)
	}
	if w, _, _ := readIdentityCols(legacy2Email); len(w) != 0 {
		t.Fatalf("expected empty enc_vault_key_identity for legacy2 before login --aigate")
	}

	setIdentity("legacy2", legacy2Email)
	t.Setenv("HEARTH_HOME", loggedInDev)
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--aigate", "--server", backend.URL, "--device", "mac-existing"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("already-logged-in hearth login --aigate failed: %v", err)
	}
	cfgAfter, err := client.LoadConfig(loggedInDev)
	if err != nil || cfgAfter.DeviceID != cfgBefore.DeviceID {
		t.Fatalf("expected renewal to keep device %s, got cfg=%+v err=%v", cfgBefore.DeviceID, cfgAfter, err)
	}
	if w, s, h := readIdentityCols(legacy2Email); len(w) == 0 || len(s) == 0 || len(h) == 0 {
		t.Fatalf("already-logged-in login --aigate did not enroll identity vault")
	}
	freshDev2 := t.TempDir()
	scanLegacy2Fresh, err := client.ScanAIGateForServer(t.Context(), freshDev2, backend.URL, legacy2Email)
	if err != nil {
		t.Fatalf("scanLegacy2Fresh: %v", err)
	}
	if _, err := scanLegacy2Fresh.Login(freshDev2, backend.URL, "mac-legacy2-fresh", "", noPassword); err != nil {
		t.Fatalf("legacy2 fresh device login should not require master password: %v", err)
	}
	eFresh2, err := client.NewEngine(freshDev2)
	if err != nil {
		t.Fatal(err)
	}
	if sec, err := eFresh2.Secret("renew-secret"); err != nil || string(sec.Value) != "renew-enroll-ok" {
		t.Fatalf("legacy2 fresh device secret read: got %q err=%v", sec.Value, err)
	}

	// 3. identity_disabled=1 must NOT auto-enroll (neither via login flow nor via direct /v1/auth/aigate/vault).
	const optOutEmail = "optout@example.com"
	const optOutPass = "OptOutPass1!"
	optOutDev := t.TempDir()
	if _, err := client.Register(optOutDev, backend.URL, optOutEmail, []byte(optOutPass), ""); err != nil {
		t.Fatalf("register optout: %v", err)
	}
	if _, err := db.Exec(`UPDATE users SET identity_disabled=1 WHERE email=?`, optOutEmail); err != nil {
		t.Fatalf("set identity_disabled=1: %v", err)
	}

	setIdentity("optout", optOutEmail)
	scanOptOut1, err := client.ScanAIGateForServer(t.Context(), optOutDev, backend.URL, optOutEmail)
	if err != nil {
		t.Fatalf("scanOptOut1: %v", err)
	}
	cfgOptOut, err := scanOptOut1.Login(optOutDev, backend.URL, "mac-optout-1", "", func() ([]byte, error) {
		return []byte(optOutPass), nil
	})
	if err != nil {
		t.Fatalf("optout QR unlock with master password failed: %v", err)
	}
	if w, _, _ := readIdentityCols(optOutEmail); len(w) != 0 {
		t.Fatalf("identity_disabled=1 should not auto-enroll enc_vault_key_identity, got %d bytes", len(w))
	}

	// Direct POST /v1/auth/aigate/vault must also refuse to populate when identity_disabled=1.
	{
		body, _ := json.Marshal(map[string]any{"vault_key": crypto.RandomBytes(crypto.KeySize)})
		req, _ := http.NewRequest(http.MethodPost, backend.URL+"/v1/auth/aigate/vault", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+cfgOptOut.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("identity_disabled=1 /v1/auth/aigate/vault status = %d want 204", resp.StatusCode)
		}
		if w, _, _ := readIdentityCols(optOutEmail); len(w) != 0 {
			t.Fatalf("direct /v1/auth/aigate/vault populated enc_vault_key_identity despite identity_disabled=1")
		}
	}

	// Fresh device for identity_disabled=1 account must still prompt for master password.
	optOutFresh := t.TempDir()
	scanOptOutFresh, err := client.ScanAIGateForServer(t.Context(), optOutFresh, backend.URL, optOutEmail)
	if err != nil {
		t.Fatalf("scanOptOutFresh: %v", err)
	}
	prompted := false
	if _, err := scanOptOutFresh.Login(optOutFresh, backend.URL, "mac-optout-2", "", func() ([]byte, error) {
		prompted = true
		return []byte(optOutPass), nil
	}); err != nil {
		t.Fatalf("optout fresh device login failed: %v", err)
	}
	if !prompted {
		t.Fatal("expected identity_disabled=1 fresh device login to prompt for master password")
	}
}

func parseUIStdioLines(t *testing.T, raw string) []uiStdioEvent {
	t.Helper()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	events := make([]uiStdioEvent, 0, len(lines))
	for i, line := range lines {
		var ev uiStdioEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("stdout line %d is not valid JSON (%v): %q", i+1, err, line)
		}
		events = append(events, ev)
	}
	return events
}

func hookTestDaemonStarter(t *testing.T) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	prev := startDaemonForHome
	startDaemonForHome = func(home string) error {
		calls.Add(1)
		return nil
	}
	t.Cleanup(func() { startDaemonForHome = prev })
	return &calls
}

func newMockEACForUIStdio(t *testing.T, initialUser, initialEmail string) (*httptest.Server, func(username, email string)) {
	t.Helper()
	type ident struct {
		username string
		email    string
	}
	var (
		mu     sync.Mutex
		cur    = ident{username: initialUser, email: initialEmail}
		codes  = map[string]ident{}
		tokens = map[string]ident{}
	)
	setIdent := func(username, email string) {
		mu.Lock()
		cur = ident{username: username, email: email}
		mu.Unlock()
	}
	eac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2.0/authorize":
			q := r.URL.Query()
			code := "CT-" + hex.EncodeToString(crypto.RandomBytes(8))
			mu.Lock()
			codes[code] = cur
			mu.Unlock()
			redir, err := url.Parse(q.Get("redirect_uri"))
			if err != nil {
				http.Error(w, "bad redirect_uri", http.StatusBadRequest)
				return
			}
			rq := redir.Query()
			rq.Set("code", code)
			rq.Set("state", q.Get("state"))
			redir.RawQuery = rq.Encode()
			http.Redirect(w, r, redir.String(), http.StatusFound)
		case "/oauth2.0/token":
			_ = r.ParseForm()
			code := r.Form.Get("code")
			mu.Lock()
			id, ok := codes[code]
			delete(codes, code)
			tok := "AT-" + hex.EncodeToString(crypto.RandomBytes(8))
			if ok {
				tokens[tok] = id
			}
			mu.Unlock()
			if !ok {
				http.Error(w, "invalid code", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username":     id.username,
				"access_token": tok,
			})
		case "/oauth2.0/userinfo":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Lock()
			id, ok := tokens[tok]
			mu.Unlock()
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sub":   id.username,
				"email": id.email,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(eac.Close)
	return eac, setIdent
}

func TestUIStdioAIGatePasswordlessAndRecovery(t *testing.T) {
	const (
		appKey    = "uistdio-app"
		secretKey = "uistdio-secret"
		userEmail = "uistdio-user@example.com"
	)

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no browser opener or aigate-cli needed

	daemonCalls := hookTestDaemonStarter(t)
	eac, _ := newMockEACForUIStdio(t, "uistdio", userEmail)

	srv, err := server.New(server.Config{
		DataDir:         t.TempDir(),
		Registration:    "closed",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	backend := httptest.NewServer(srv)
	defer backend.Close()

	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	home := t.TempDir()
	t.Setenv("HEARTH_HOME", home)

	var stdout, stderr bytes.Buffer
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend.URL, "--device", "mac-ui-1"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("ui-stdio passwordless login failed: %v (stdout=%s stderr=%s)", err, stdout.String(), stderr.String())
	}

	// Stdout must contain strictly unescaped single-line JSON events.
	if strings.Contains(stdout.String(), `\u0026`) {
		t.Fatalf("stdout JSON should not HTML-escape & in authorize_url: %s", stdout.String())
	}
	events := parseUIStdioLines(t, stdout.String())
	if len(events) != 2 {
		t.Fatalf("expected 2 events (qr, success), got %d: %+v", len(events), events)
	}
	if events[0].Type != "qr" || !strings.Contains(events[0].AuthorizeURL, "/oauth2.0/authorize") || events[0].ExpiresIn != 300 {
		t.Fatalf("unexpected qr event: %+v", events[0])
	}
	if events[1].Type != "success" || events[1].Email != userEmail || events[1].Server != backend.URL || events[1].DeviceID == "" {
		t.Fatalf("unexpected success event: %+v", events[1])
	}

	// Post-login recovery must have published SSH device key and started daemon.
	if daemonCalls.Load() != 1 {
		t.Fatalf("expected post-login daemon start to be called once, got %d", daemonCalls.Load())
	}
	if _, err := os.Stat(client.SSHKeyPath(home)); err != nil {
		t.Fatalf("expected post-login recovery to generate SSH key at %s: %v", client.SSHKeyPath(home), err)
	}
	if b, err := os.ReadFile(filepath.Join(home, "server-url")); err != nil || strings.TrimSpace(string(b)) != backend.URL {
		t.Fatalf("expected server-url to persist %q, got %q err=%v", backend.URL, string(b), err)
	}
}

func TestUIStdioAIGateLegacyPasswordUnlockAndEnroll(t *testing.T) {
	const (
		appKey      = "uistdio-legacy-app"
		secretKey   = "uistdio-legacy-secret"
		legacyEmail = "legacy-stdio@example.com"
		legacyPass  = "LegacyStdioPass123!"
	)

	origKDF := client.KDF
	client.KDF = crypto.KDFParams{Time: 1, MemoryKiB: 19 * 1024, Threads: 1}
	defer func() { client.KDF = origKDF }()

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_PASSWORD", "env-must-be-ignored-in-ui-stdio")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	daemonCalls := hookTestDaemonStarter(t)
	eac, _ := newMockEACForUIStdio(t, "legacystdio", legacyEmail)

	dataDir := t.TempDir()
	srv, err := server.New(server.Config{
		DataDir:         dataDir,
		Registration:    "open",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	backend := httptest.NewServer(srv)
	defer backend.Close()

	// Seed legacy password account with a vault secret, then logout.
	seedHome := t.TempDir()
	if _, err := client.Register(seedHome, backend.URL, legacyEmail, []byte(legacyPass), ""); err != nil {
		t.Fatalf("register legacy: %v", err)
	}
	if _, err := client.Login(seedHome, backend.URL, legacyEmail, []byte(legacyPass), "seed-dev"); err != nil {
		t.Fatalf("seed login: %v", err)
	}
	seedEng, err := client.NewEngine(seedHome)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedEng.SetSecret(client.Secret{Name: "legacy-ui-secret", Value: []byte("vault-decrypted-ok")}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Logout(seedHome); err != nil {
		t.Fatalf("seed logout: %v", err)
	}

	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	// Stream stdin/stdout via pipes to verify immediate flushing per JSON line:
	// qr -> need_password -> wrong password -> password_error(retries_left=2) -> right password -> success.
	home := t.TempDir()
	t.Setenv("HEARTH_HOME", home)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var stderr bytes.Buffer

	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetIn(inR)
	cmd.SetOut(outW)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend.URL, "--device", "mac-legacy-stdio"})

	doneCh := make(chan error, 1)
	go func() {
		err := cmd.Execute()
		_ = outW.Close()
		doneCh <- err
	}()

	reader := bufio.NewReader(outR)
	readEvent := func() uiStdioEvent {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read stdout JSON event failed: %v (stderr=%s)", err, stderr.String())
		}
		var ev uiStdioEvent
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &ev); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		return ev
	}

	ev1 := readEvent()
	if ev1.Type != "qr" || ev1.AuthorizeURL == "" || ev1.ExpiresIn != 300 {
		t.Fatalf("event 1: got %+v want qr", ev1)
	}

	ev2 := readEvent()
	if ev2.Type != "need_password" || ev2.Email != legacyEmail {
		t.Fatalf("event 2: got %+v want need_password for %s", ev2, legacyEmail)
	}

	// First attempt: wrong password -> password_error with retries_left=2.
	_, _ = io.WriteString(inW, "WrongMasterPass!\n")
	ev3 := readEvent()
	if ev3.Type != "password_error" || ev3.RetriesLeft == nil || *ev3.RetriesLeft != 2 || ev3.Message == "" {
		t.Fatalf("event 3: got %+v want password_error with retries_left=2", ev3)
	}

	// Second attempt: correct password -> unlocks vault, enrolls enc_vault_key_identity, recovers, emits success.
	_, _ = io.WriteString(inW, legacyPass+"\n")
	ev4 := readEvent()
	if ev4.Type != "success" || ev4.Email != legacyEmail || ev4.Server != backend.URL || ev4.DeviceID == "" {
		t.Fatalf("event 4: got %+v want success", ev4)
	}
	_ = inW.Close()

	if err := <-doneCh; err != nil {
		t.Fatalf("legacy ui-stdio login returned error: %v", err)
	}
	if daemonCalls.Load() != 1 {
		t.Fatalf("expected daemon start once, got %d", daemonCalls.Load())
	}

	// Verify enc_vault_key_identity was enrolled in SQLite DB.
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "hearth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var wrapped, salt, hash []byte
	if err := db.QueryRow(`SELECT enc_vault_key_identity, identity_salt, identity_hash FROM users WHERE email=?`, legacyEmail).Scan(&wrapped, &salt, &hash); err != nil {
		t.Fatal(err)
	}
	if len(wrapped) == 0 || len(salt) == 0 || len(hash) == 0 {
		t.Fatalf("expected enc_vault_key_identity enrolled, got wrapped=%d salt=%d hash=%d", len(wrapped), len(salt), len(hash))
	}

	// Verify vault secret is readable.
	eng, err := client.NewEngine(home)
	if err != nil {
		t.Fatal(err)
	}
	sec, err := eng.Secret("legacy-ui-secret")
	if err != nil || string(sec.Value) != "vault-decrypted-ok" {
		t.Fatalf("secret read after ui-stdio unlock: got %q err=%v", sec.Value, err)
	}

	// Also verify 3 consecutive wrong passwords on an un-enrolled legacy account emit error(code=auth) and exit 1.
	const failEmail = "legacy-fail3@example.com"
	const failPass = "RealPass999!"
	if _, err := client.Register(t.TempDir(), backend.URL, failEmail, []byte(failPass), ""); err != nil {
		t.Fatal(err)
	}
	eac2, _ := newMockEACForUIStdio(t, "legacyfail3", failEmail)
	srv2, err := server.New(server.Config{
		DataDir:         dataDir,
		Registration:    "open",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac2.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv2.Close()
	backend2 := httptest.NewServer(srv2)
	defer backend2.Close()

	t.Setenv("HEARTH_HOME", t.TempDir())
	var failOut bytes.Buffer
	failCmd := loginCmd()
	failCmd.SilenceUsage = true
	failCmd.SilenceErrors = true
	failCmd.SetIn(strings.NewReader("wrong1\nwrong2\nwrong3\n"))
	failCmd.SetOut(&failOut)
	failCmd.SetErr(io.Discard)
	failCmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend2.URL, "--device", "mac-fail3"})
	failErr := failCmd.Execute()
	var ec *exitCodeError
	if !errors.As(failErr, &ec) || ec.code != 1 {
		t.Fatalf("3 wrong passwords: got err=%v want exitCodeError(1)", failErr)
	}
	failEvents := parseUIStdioLines(t, failOut.String())
	if len(failEvents) != 5 {
		t.Fatalf("expected 5 events (qr, need_password, 2x password_error, error), got %d: %+v", len(failEvents), failEvents)
	}
	if failEvents[2].Type != "password_error" || failEvents[2].RetriesLeft == nil || *failEvents[2].RetriesLeft != 2 {
		t.Fatalf("unexpected event 3: %+v", failEvents[2])
	}
	if failEvents[3].Type != "password_error" || failEvents[3].RetriesLeft == nil || *failEvents[3].RetriesLeft != 1 {
		t.Fatalf("unexpected event 4: %+v", failEvents[3])
	}
	if failEvents[4].Type != "error" || failEvents[4].Code != "auth" || failEvents[4].Message != "主密码连续错误，请重新扫码" {
		t.Fatalf("unexpected final error event: %+v", failEvents[4])
	}
}

func TestUIStdioAIGateExpiredQR(t *testing.T) {
	const (
		appKey    = "uistdio-exp-app"
		secretKey = "uistdio-exp-secret"
	)

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	hookTestDaemonStarter(t)

	eac, _ := newMockEACForUIStdio(t, "expuser", "exp@example.com")

	var offset atomic.Int64
	baseNow := time.Now()
	srv, err := server.New(server.Config{
		Now:             func() time.Time { return baseNow.Add(time.Duration(offset.Load())) },
		DataDir:         t.TempDir(),
		Registration:    "closed",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	backend := httptest.NewServer(srv)
	defer backend.Close()

	// Do NOT invoke OAuth callback; advance server clock past TTL right after QR is emitted.
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(_ string) {
		offset.Store(int64(6 * time.Minute))
	}

	t.Setenv("HEARTH_HOME", t.TempDir())
	var stdout bytes.Buffer
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetOut(&stdout)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend.URL, "--device", "mac-exp"})
	err = cmd.Execute()
	var ec *exitCodeError
	if !errors.As(err, &ec) || ec.code != 1 {
		t.Fatalf("expired QR: got err=%v want exitCodeError(1)", err)
	}
	events := parseUIStdioLines(t, stdout.String())
	if len(events) != 2 {
		t.Fatalf("expected 2 events (qr, error), got %d: %+v", len(events), events)
	}
	if events[0].Type != "qr" {
		t.Fatalf("expected qr event first, got %+v", events[0])
	}
	if events[1].Type != "error" || events[1].Code != "expired" || events[1].Message != "二维码已过期，请点击刷新" {
		t.Fatalf("expected expired error event, got %+v", events[1])
	}
}

func TestUIStdioLogoutZeroArgDiscoveryTLS(t *testing.T) {
	const (
		appKey    = "uistdio-tls-app"
		secretKey = "uistdio-tls-secret"
		userEmail = "tls-relogin@example.com"
	)

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_CA_CERT", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	daemonCalls := hookTestDaemonStarter(t)
	eac, _ := newMockEACForUIStdio(t, "tlsuser", userEmail)

	// Start a self-signed HTTPS Hearth server (simulating https://10.0.0.11:8787).
	tlsDir := t.TempDir()
	crt, key := filepath.Join(tlsDir, "tls.crt"), filepath.Join(tlsDir, "tls.key")
	if err := server.GenerateSelfSigned([]string{"127.0.0.1"}, crt, key, time.Hour); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(crt, key)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Config{
		DataDir:         t.TempDir(),
		Registration:    "closed",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewUnstartedServer(srv)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	ts.StartTLS()
	defer ts.Close()

	// Configure client home with ca.pem and server-url (with surrounding whitespace),
	// log in once, then run `hearth logout` which removes config.json but retains server-url + ca.pem.
	home := t.TempDir()
	t.Setenv("HEARTH_HOME", home)
	pemData, err := os.ReadFile(crt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "ca.pem"), pemData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "server-url"), []byte("  "+ts.URL+"  \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Browser callback uses a client that trusts the self-signed TLS server.
	tlsClient, err := client.HTTPClient(home)
	if err != nil {
		t.Fatal(err)
	}
	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := tlsClient.Get(authURL)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	// Initial login with zero server/ca flags.
	firstCmd := loginCmd()
	firstCmd.SilenceUsage = true
	firstCmd.SilenceErrors = true
	firstCmd.SetOut(io.Discard)
	firstCmd.SetErr(io.Discard)
	firstCmd.SetArgs([]string{"--aigate", "--ui-stdio"})
	if err := firstCmd.Execute(); err != nil {
		t.Fatalf("initial zero-arg TLS login failed: %v", err)
	}

	// Logout clears config.json while keeping server-url and ca.pem.
	loCmd := logoutCmd()
	loCmd.SetOut(io.Discard)
	if err := loCmd.Execute(); err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("expected config.json deleted after logout, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "ca.pem")); err != nil {
		t.Fatalf("expected ca.pem retained after logout: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "server-url")); err != nil {
		t.Fatalf("expected server-url retained after logout: %v", err)
	}

	// Re-write server-url with extra whitespace to assert trimming on fallback.
	if err := os.WriteFile(filepath.Join(home, "server-url"), []byte("\n\t "+ts.URL+" \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Zero-argument `hearth login --aigate --ui-stdio` must auto-discover server-url + ca.pem and succeed!
	var stdout, stderr bytes.Buffer
	reloginCmd := loginCmd()
	reloginCmd.SilenceUsage = true
	reloginCmd.SilenceErrors = true
	reloginCmd.SetOut(&stdout)
	reloginCmd.SetErr(&stderr)
	reloginCmd.SetArgs([]string{"--aigate", "--ui-stdio"})
	if err := reloginCmd.Execute(); err != nil {
		t.Fatalf("zero-arg TLS relogin after logout failed: %v (stdout=%s stderr=%s)", err, stdout.String(), stderr.String())
	}

	events := parseUIStdioLines(t, stdout.String())
	if len(events) != 2 || events[0].Type != "qr" || events[1].Type != "success" {
		t.Fatalf("unexpected events after logout relogin: %+v", events)
	}
	if events[1].Email != userEmail || events[1].Server != ts.URL || events[1].DeviceID == "" {
		t.Fatalf("unexpected success payload: %+v", events[1])
	}
	if daemonCalls.Load() != 2 {
		t.Fatalf("expected daemon start called twice across both logins, got %d", daemonCalls.Load())
	}
}

func TestUIStdioPasswordModeB(t *testing.T) {
	const (
		email = "modeb-user@example.org"
		pass  = "ModeBPass123!"
	)

	origKDF := client.KDF
	client.KDF = crypto.KDFParams{Time: 1, MemoryKiB: 19 * 1024, Threads: 1}
	defer func() { client.KDF = origKDF }()

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_PASSWORD", "ignored")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	daemonCalls := hookTestDaemonStarter(t)

	srv, err := server.New(server.Config{
		DataDir:      t.TempDir(),
		Registration: "open",
		AuthPerMin:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	backend := httptest.NewServer(srv)
	defer backend.Close()

	if _, err := client.Register(t.TempDir(), backend.URL, email, []byte(pass), ""); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	t.Setenv("HEARTH_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "server-url"), []byte(backend.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	cmd := loginCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetIn(strings.NewReader("\nwrong-pass\n" + pass + "\n"))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--aigate=false", "--ui-stdio", "--email", email, "--device", "mac-modeb"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("mode B login failed: %v (stdout=%s stderr=%s)", err, stdout.String(), stderr.String())
	}

	events := parseUIStdioLines(t, stdout.String())
	if len(events) != 4 {
		t.Fatalf("expected 4 events (need_password, 2x password_error, success), got %d: %+v", len(events), events)
	}
	if events[0].Type != "need_password" || events[0].Email != email {
		t.Fatalf("event 1: got %+v", events[0])
	}
	if events[1].Type != "password_error" || events[1].RetriesLeft == nil || *events[1].RetriesLeft != 2 {
		t.Fatalf("event 2: got %+v", events[1])
	}
	if events[2].Type != "password_error" || events[2].RetriesLeft == nil || *events[2].RetriesLeft != 1 {
		t.Fatalf("event 3: got %+v", events[2])
	}
	if events[3].Type != "success" || events[3].Email != email || events[3].Server != backend.URL || events[3].DeviceID == "" {
		t.Fatalf("event 4: got %+v", events[3])
	}
	if daemonCalls.Load() != 1 {
		t.Fatalf("expected daemon start once, got %d", daemonCalls.Load())
	}
	if _, err := os.Stat(client.SSHKeyPath(home)); err != nil {
		t.Fatalf("expected SSH key generated in mode B recovery: %v", err)
	}
}

func TestAIGateDaemonSilentVaultAutoEnroll(t *testing.T) {
	const (
		appKey    = "daemon-enroll-app"
		secretKey = "daemon-enroll-secret"
		userEmail = "daemon-migrate@example.com"
		userPass  = "DaemonMigratePass123!"
	)

	origKDF := client.KDF
	client.KDF = crypto.KDFParams{Time: 1, MemoryKiB: 19 * 1024, Threads: 1}
	defer func() { client.KDF = origKDF }()

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	eac, setIdent := newMockEACForUIStdio(t, "daemonmigrate", userEmail)

	dataDir := t.TempDir()
	srv, err := server.New(server.Config{
		DataDir:         dataDir,
		Registration:    "open",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	var vaultEnrollPosts atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/auth/aigate/vault" {
			vaultEnrollPosts.Add(1)
		}
		srv.ServeHTTP(w, r)
	}))
	defer backend.Close()

	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	// 1. Legacy password user registers and logs in on Device A (never scanned QR).
	devA := t.TempDir()
	if _, err := client.Register(devA, backend.URL, userEmail, []byte(userPass), ""); err != nil {
		t.Fatalf("register legacy user: %v", err)
	}
	if _, err := client.Login(devA, backend.URL, userEmail, []byte(userPass), "device-a"); err != nil {
		t.Fatalf("password login device A: %v", err)
	}
	eA, err := client.NewEngine(devA)
	if err != nil {
		t.Fatal(err)
	}
	if err := eA.SetSecret(client.Secret{Name: "daemon-migrated-secret", Value: []byte("secret-preserved-via-daemon")}); err != nil {
		t.Fatalf("set secret on device A: %v", err)
	}
	skillDir := filepath.Join(client.LibraryDir(devA), "skills", "migrated-skill")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: migrated-skill\ndescription: synced before daemon enroll\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := eA.LibPush(false); err != nil {
		t.Fatalf("push library on device A: %v", err)
	}

	db, err := sql.Open("sqlite", filepath.Join(dataDir, "hearth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var wrappedBefore []byte
	if err := db.QueryRow(`SELECT enc_vault_key_identity FROM users WHERE email=?`, userEmail).Scan(&wrappedBefore); err != nil {
		t.Fatal(err)
	}
	if len(wrappedBefore) != 0 {
		t.Fatalf("expected empty enc_vault_key_identity before daemon tick, got %d bytes", len(wrappedBefore))
	}

	// 2. Run one daemon auto-enroll hook on Device A without password or QR scan.
	if !eA.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected first EnsureIdentityVaultEnrolled() to succeed")
	}
	if got := vaultEnrollPosts.Load(); got != 1 {
		t.Fatalf("POST /v1/auth/aigate/vault calls after tick 1 = %d, want 1", got)
	}

	var wrappedAfter, saltAfter, hashAfter []byte
	if err := db.QueryRow(`SELECT enc_vault_key_identity, identity_salt, identity_hash FROM users WHERE email=?`, userEmail).Scan(&wrappedAfter, &saltAfter, &hashAfter); err != nil {
		t.Fatal(err)
	}
	if len(wrappedAfter) == 0 || len(saltAfter) == 0 || len(hashAfter) == 0 {
		t.Fatalf("expected enc_vault_key_identity populated, got wrapped=%d salt=%d hash=%d", len(wrappedAfter), len(saltAfter), len(hashAfter))
	}

	// Verify marker file is written and contains no vault key material.
	markerBytes, err := os.ReadFile(filepath.Join(devA, "identity-vault-enrolled"))
	if err != nil {
		t.Fatalf("expected identity-vault-enrolled marker: %v", err)
	}
	if bytes.Contains(markerBytes, eA.Vault.Key()) || strings.Contains(string(markerBytes), base64.StdEncoding.EncodeToString(eA.Vault.Key())) {
		t.Fatal("identity-vault-enrolled marker leaked vault key material")
	}

	// 3. Second tick (in-memory cache) and fresh Engine (on-disk marker cache) must NOT re-POST.
	if !eA.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected second tick EnsureIdentityVaultEnrolled() to report enrolled")
	}
	eARestarted, err := client.NewEngine(devA)
	if err != nil {
		t.Fatal(err)
	}
	if !eARestarted.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected restarted daemon EnsureIdentityVaultEnrolled() to hit disk marker")
	}
	if got := vaultEnrollPosts.Load(); got != 1 {
		t.Fatalf("redundant POST /v1/auth/aigate/vault detected: got %d, want 1", got)
	}

	// 4. Brand-new Device B runs `hearth login --aigate` with zero 428 / password prompt
	//    and immediately decrypts the existing secret and pulls the existing library.
	devB := t.TempDir()
	noPassword := func() ([]byte, error) {
		t.Fatal("unexpected master password prompt on brand-new Device B")
		return nil, nil
	}
	scanB, err := client.ScanAIGateForServer(t.Context(), devB, backend.URL, userEmail)
	if err != nil {
		t.Fatalf("scanB: %v", err)
	}
	if _, err := scanB.Login(devB, backend.URL, "device-b", "", noPassword); err != nil {
		t.Fatalf("Device B passwordless login failed: %v", err)
	}
	eB, err := client.NewEngine(devB)
	if err != nil {
		t.Fatal(err)
	}
	sec, err := eB.Secret("daemon-migrated-secret")
	if err != nil || string(sec.Value) != "secret-preserved-via-daemon" {
		t.Fatalf("Device B secret read: got %q err=%v", sec.Value, err)
	}
	if _, err := eB.LibPull(false); err != nil {
		t.Fatalf("Device B LibPull: %v", err)
	}
	pulledSkill, err := os.ReadFile(filepath.Join(client.LibraryDir(devB), "skills", "migrated-skill", "SKILL.md"))
	if err != nil || !strings.Contains(string(pulledSkill), "synced before daemon enroll") {
		t.Fatalf("Device B pulled skill: got %q err=%v", string(pulledSkill), err)
	}

	// Verify first QR login upgraded enc_vault_key_identity to the bound subject key
	// and a third device still logs in passwordlessly.
	var boundSub string
	if err := db.QueryRow(`SELECT subject FROM aigate_accounts WHERE user_id=(SELECT id FROM users WHERE email=?)`, userEmail).Scan(&boundSub); err != nil || boundSub != "daemonmigrate" {
		t.Fatalf("expected aigate_accounts bound to daemonmigrate, got %q err=%v", boundSub, err)
	}
	devC := t.TempDir()
	scanC, err := client.ScanAIGateForServer(t.Context(), devC, backend.URL, userEmail)
	if err != nil {
		t.Fatalf("scanC: %v", err)
	}
	if _, err := scanC.Login(devC, backend.URL, "device-c", "", noPassword); err != nil {
		t.Fatalf("Device C passwordless login failed: %v", err)
	}

	// 5. identity_disabled=1 user: daemon gets 204, writes marker, never populates identity vault, never re-POSTs.
	const optOutEmail = "daemon-optout@example.com"
	const optOutPass = "OptOutDaemon123!"
	optHome := t.TempDir()
	if _, err := client.Register(optHome, backend.URL, optOutEmail, []byte(optOutPass), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE users SET identity_disabled=1 WHERE email=?`, optOutEmail); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(optHome, backend.URL, optOutEmail, []byte(optOutPass), "optout-dev"); err != nil {
		t.Fatal(err)
	}
	eOpt, err := client.NewEngine(optHome)
	if err != nil {
		t.Fatal(err)
	}
	postsBeforeOpt := vaultEnrollPosts.Load()
	if !eOpt.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected identity_disabled=1 enrollment check to settle cleanly")
	}
	if !eOpt.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected second tick for identity_disabled=1 to stay cached")
	}
	if got := vaultEnrollPosts.Load() - postsBeforeOpt; got != 1 {
		t.Fatalf("identity_disabled=1 POST count = %d, want 1", got)
	}
	var optWrapped []byte
	if err := db.QueryRow(`SELECT enc_vault_key_identity FROM users WHERE email=?`, optOutEmail).Scan(&optWrapped); err != nil {
		t.Fatal(err)
	}
	if len(optWrapped) != 0 {
		t.Fatalf("identity_disabled=1 must not enroll identity vault, got %d bytes", len(optWrapped))
	}

	// 6. Server without AIGate enabled (404): suppresses noise, backs off without writing marker.
	noAIGateSrv, err := server.New(server.Config{
		DataDir:      t.TempDir(),
		Registration: "open",
		AuthPerMin:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer noAIGateSrv.Close()
	var posts404 atomic.Int32
	noAIGateBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/auth/aigate/vault" {
			posts404.Add(1)
		}
		noAIGateSrv.ServeHTTP(w, r)
	}))
	defer noAIGateBackend.Close()
	setIdent("unused", userEmail)
	home404 := t.TempDir()
	if _, err := client.Register(home404, noAIGateBackend.URL, "no-aigate@example.org", []byte(userPass), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(home404, noAIGateBackend.URL, "no-aigate@example.org", []byte(userPass), "dev-404"); err != nil {
		t.Fatal(err)
	}
	e404, err := client.NewEngine(home404)
	if err != nil {
		t.Fatal(err)
	}
	if e404.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected 404 server to report not enrolled")
	}
	if e404.EnsureIdentityVaultEnrolled() {
		t.Fatal("expected backed-off 404 tick to report not enrolled")
	}
	if got := posts404.Load(); got != 1 {
		t.Fatalf("404 backoff POST count = %d, want 1", got)
	}
	if _, err := os.Stat(filepath.Join(home404, "identity-vault-enrolled")); !os.IsNotExist(err) {
		t.Fatalf("404 server must not write identity-vault-enrolled marker, err=%v", err)
	}
}

func TestAIGateForgotPasswordResetVault(t *testing.T) {
	const (
		appKey    = "reset-vault-app"
		secretKey = "reset-vault-secret"
	)

	origKDF := client.KDF
	client.KDF = crypto.KDFParams{Time: 1, MemoryKiB: 19 * 1024, Threads: 1}
	defer func() { client.KDF = origKDF }()

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_PASSWORD", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	daemonCalls := hookTestDaemonStarter(t)
	eac, setIdent := newMockEACForUIStdio(t, "forgotstdio", "forgot-stdio@example.com")

	var clockOffset atomic.Int64
	baseNow := time.Now()
	dataDir := t.TempDir()
	srv, err := server.New(server.Config{
		Now:             func() time.Time { return baseNow.Add(time.Duration(clockOffset.Load())) },
		DataDir:         dataDir,
		Registration:    "open",
		AIGateAppKey:    appKey,
		AIGateSecretKey: secretKey,
		AIGateUUAPURL:   eac.URL,
		AuthPerMin:      1000,
		EnrollPerMin:    1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	backend := httptest.NewServer(srv)
	defer backend.Close()

	prevHandler := client.AIGateAuthURLHandler
	defer func() { client.AIGateAuthURLHandler = prevHandler }()
	client.AIGateAuthURLHandler = func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	db, err := sql.Open("sqlite", filepath.Join(dataDir, "hearth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	noPassword := func() ([]byte, error) {
		t.Fatal("unexpected master password prompt")
		return nil, nil
	}

	// Subtest 1: --ui-stdio JSON {"action":"reset_vault"} end-to-end.
	t.Run("UIStdioResetVault", func(t *testing.T) {
		const (
			email = "forgot-stdio@example.com"
			pass  = "ForgottenPass123!"
		)
		setIdent("forgotstdio", email)

		// Seed legacy password user with old library, old secret, team membership, and active old device token.
		oldDev := t.TempDir()
		if _, err := client.Register(oldDev, backend.URL, email, []byte(pass), ""); err != nil {
			t.Fatalf("register: %v", err)
		}
		oldCfg, err := client.Login(oldDev, backend.URL, email, []byte(pass), "old-lost-mac")
		if err != nil {
			t.Fatalf("login old device: %v", err)
		}
		oldEng, err := client.NewEngine(oldDev)
		if err != nil {
			t.Fatal(err)
		}
		if err := oldEng.SetSecret(client.Secret{Name: "old-lost-secret", Value: []byte("unreadable-old-value")}); err != nil {
			t.Fatalf("set old secret: %v", err)
		}
		oldSkillDir := filepath.Join(client.LibraryDir(oldDev), "skills", "old-skill")
		if err := os.MkdirAll(oldSkillDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(oldSkillDir, "SKILL.md"), []byte("---\nname: old-skill\ndescription: old\n---\nold\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := oldEng.LibPush(false); err != nil {
			t.Fatalf("push old library: %v", err)
		}
		if err := oldEng.API.CreateTeam("reset-preserve-team"); err != nil {
			t.Fatalf("create team: %v", err)
		}

		var origUID int64
		var oldLibObj string
		if err := db.QueryRow(`SELECT id FROM users WHERE email=?`, email).Scan(&origUID); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT object FROM libraries WHERE user_id=?`, origUID).Scan(&oldLibObj); err != nil {
			t.Fatal(err)
		}

		// Launch `hearth login --aigate --ui-stdio` on a fresh device.
		newDev := t.TempDir()
		t.Setenv("HEARTH_HOME", newDev)
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var stderr bytes.Buffer

		cmd := loginCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetIn(inR)
		cmd.SetOut(outW)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend.URL, "--device", "new-mac-reset"})

		doneCh := make(chan error, 1)
		go func() {
			err := cmd.Execute()
			_ = outW.Close()
			doneCh <- err
		}()

		reader := bufio.NewReader(outR)
		readEvent := func() uiStdioEvent {
			t.Helper()
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read stdout JSON event failed: %v (stderr=%s)", err, stderr.String())
			}
			var ev uiStdioEvent
			if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &ev); err != nil {
				t.Fatalf("invalid JSON line %q: %v", line, err)
			}
			return ev
		}

		ev1 := readEvent()
		if ev1.Type != "qr" || ev1.AuthorizeURL == "" {
			t.Fatalf("event 1: got %+v want qr", ev1)
		}
		ev2 := readEvent()
		if ev2.Type != "need_password" || ev2.Email != email {
			t.Fatalf("event 2: got %+v want need_password for %s", ev2, email)
		}

		// Try one wrong password first, then invoke reset_vault on the same active grant.
		_, _ = io.WriteString(inW, "wrong-attempt-1\n")
		ev3 := readEvent()
		if ev3.Type != "password_error" || ev3.RetriesLeft == nil || *ev3.RetriesLeft != 2 {
			t.Fatalf("event 3: got %+v want password_error retries_left=2", ev3)
		}

		_, _ = io.WriteString(inW, `{"action":"reset_vault"}`+"\n")
		ev4 := readEvent()
		if ev4.Type != "success" || ev4.Email != email || ev4.Server != backend.URL || ev4.DeviceID == "" {
			t.Fatalf("event 4: got %+v want success", ev4)
		}
		_ = inW.Close()

		if err := <-doneCh; err != nil {
			t.Fatalf("ui-stdio reset_vault returned error: %v (stderr=%s)", err, stderr.String())
		}
		if daemonCalls.Load() < 1 {
			t.Fatalf("expected post-login daemon recovery to run, calls=%d", daemonCalls.Load())
		}
		if _, err := os.Stat(client.SSHKeyPath(newDev)); err != nil {
			t.Fatalf("expected SSH key generated in post-login recovery: %v", err)
		}

		// Verify old device token is invalidated with 401.
		req, _ := http.NewRequest(http.MethodGet, backend.URL+"/v1/devices", nil)
		req.Header.Set("Authorization", "Bearer "+oldCfg.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("old device token status after reset = %d, want 401", resp.StatusCode)
		}

		// Verify user ID/email/team preserved, old password columns cleared, identity vault populated,
		// old secrets & library rows (and blob) removed.
		var afterUID int64
		var encPW, encRec, encID []byte
		if err := db.QueryRow(`SELECT id, enc_vault_key, enc_vault_key_recovery, enc_vault_key_identity FROM users WHERE email=?`, email).Scan(&afterUID, &encPW, &encRec, &encID); err != nil {
			t.Fatal(err)
		}
		if afterUID != origUID {
			t.Fatalf("user ID changed: got %d want %d", afterUID, origUID)
		}
		if len(encPW) != 0 || len(encRec) != 0 || len(encID) == 0 {
			t.Fatalf("unexpected user vault cols after reset: encPW=%d encRec=%d encID=%d", len(encPW), len(encRec), len(encID))
		}
		var libCount, secCount int
		_ = db.QueryRow(`SELECT COUNT(*) FROM libraries WHERE user_id=?`, origUID).Scan(&libCount)
		_ = db.QueryRow(`SELECT COUNT(*) FROM secrets WHERE user_id=?`, origUID).Scan(&secCount)
		if libCount != 0 {
			t.Fatalf("expected old library row deleted, got %d", libCount)
		}
		if secCount > 1 { // post-login recovery publishes this device's SSH public key secret
			t.Fatalf("expected old secrets cleared (at most new SSH key secret), got %d", secCount)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "objects", oldLibObj)); !os.IsNotExist(err) {
			t.Fatalf("expected old library blob %s flushed from disk, err=%v", oldLibObj, err)
		}

		// Verify team membership preserved and old secret is gone on the new vault.
		newEng, err := client.NewEngine(newDev)
		if err != nil {
			t.Fatal(err)
		}
		teams, err := newEng.API.Teams()
		if err != nil || len(teams) != 1 || teams[0].Name != "reset-preserve-team" || teams[0].Role != "owner" {
			t.Fatalf("expected team membership preserved, got teams=%+v err=%v", teams, err)
		}
		if _, err := newEng.Secret("old-lost-secret"); err == nil {
			t.Fatal("expected old-lost-secret to be deleted after vault reset")
		}

		// Push new secret and new library skill with the fresh vault key.
		if err := newEng.SetSecret(client.Secret{Name: "post-reset-secret", Value: []byte("fresh-vault-works")}); err != nil {
			t.Fatalf("set new secret after reset: %v", err)
		}
		newSkillDir := filepath.Join(client.LibraryDir(newDev), "skills", "fresh-skill")
		if err := os.MkdirAll(newSkillDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(newSkillDir, "SKILL.md"), []byte("---\nname: fresh-skill\ndescription: fresh\n---\nfresh\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newEng.LibPush(false); err != nil {
			t.Fatalf("push new library after reset: %v", err)
		}

		// Subsequent QR login on another device is 100% passwordless and decrypts the new vault.
		thirdDev := t.TempDir()
		scan3, err := client.ScanAIGateForServer(t.Context(), thirdDev, backend.URL, email)
		if err != nil {
			t.Fatalf("scan3: %v", err)
		}
		if _, err := scan3.Login(thirdDev, backend.URL, "third-mac", "", noPassword); err != nil {
			t.Fatalf("third device passwordless login after reset failed: %v", err)
		}
		thirdEng, err := client.NewEngine(thirdDev)
		if err != nil {
			t.Fatal(err)
		}
		sec, err := thirdEng.Secret("post-reset-secret")
		if err != nil || string(sec.Value) != "fresh-vault-works" {
			t.Fatalf("third device secret read: got %q err=%v", sec.Value, err)
		}
		if _, err := thirdEng.LibPull(false); err != nil {
			t.Fatalf("third device LibPull: %v", err)
		}
		b, err := os.ReadFile(filepath.Join(client.LibraryDir(thirdDev), "skills", "fresh-skill", "SKILL.md"))
		if err != nil || !strings.Contains(string(b), "fresh-skill") {
			t.Fatalf("third device pulled fresh-skill: got %q err=%v", string(b), err)
		}

		// Safety guard: passing ResetVault=true when enc_vault_key_identity is ALREADY present
		// must NOT erase the vault; it unlocks normally.
		fourthDev := t.TempDir()
		scan4, err := client.ScanAIGateForServer(t.Context(), fourthDev, backend.URL, email)
		if err != nil {
			t.Fatalf("scan4: %v", err)
		}
		if _, err := scan4.Login(fourthDev, backend.URL, "fourth-mac", "", noPassword); err != nil {
			t.Fatalf("fourth device login: %v", err)
		}
		fourthEng, err := client.NewEngine(fourthDev)
		if err != nil {
			t.Fatal(err)
		}
		if sec, err := fourthEng.Secret("post-reset-secret"); err != nil || string(sec.Value) != "fresh-vault-works" {
			t.Fatalf("existing identity vault secret must remain intact: got %q err=%v", sec.Value, err)
		}
	})

	// Subtest 2: Interactive CLI `hearth login --aigate` with RESET -> cancel, then RESET -> RESET-VAULT.
	t.Run("InteractiveCLIResetVault", func(t *testing.T) {
		const (
			email = "forgot-cli@example.com"
			pass  = "ForgotCLIPass123!"
		)
		setIdent("forgotcli", email)

		seedDev := t.TempDir()
		if _, err := client.Register(seedDev, backend.URL, email, []byte(pass), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Login(seedDev, backend.URL, email, []byte(pass), "cli-old"); err != nil {
			t.Fatal(err)
		}
		seedEng, err := client.NewEngine(seedDev)
		if err != nil {
			t.Fatal(err)
		}
		if err := seedEng.SetSecret(client.Secret{Name: "cli-old-secret", Value: []byte("do-not-delete-on-cancel")}); err != nil {
			t.Fatal(err)
		}

		// Cancel confirmation: RESET followed by wrong confirmation string must NOT wipe vault.
		cancelDev := t.TempDir()
		t.Setenv("HEARTH_HOME", cancelDev)
		var cancelErrBuf bytes.Buffer
		cancelCmd := loginCmd()
		cancelCmd.SilenceUsage = true
		cancelCmd.SilenceErrors = true
		cancelCmd.SetIn(strings.NewReader("RESET\nnope\n"))
		cancelCmd.SetOut(io.Discard)
		cancelCmd.SetErr(&cancelErrBuf)
		cancelCmd.SetArgs([]string{"--aigate", "--server", backend.URL, "--device", "cli-cancel"})
		if err := cancelCmd.Execute(); err == nil || !strings.Contains(err.Error(), "vault reset cancelled") {
			t.Fatalf("expected vault reset cancelled error, got err=%v stderr=%s", err, cancelErrBuf.String())
		}
		if !strings.Contains(cancelErrBuf.String(), "Type RESET-VAULT") {
			t.Fatalf("expected confirmation prompt on stderr, got %q", cancelErrBuf.String())
		}
		// Old secret must still be intact.
		if sec, err := seedEng.Secret("cli-old-secret"); err != nil || string(sec.Value) != "do-not-delete-on-cancel" {
			t.Fatalf("cancelled reset must preserve old secret: got %q err=%v", sec.Value, err)
		}

		// Confirmed RESET -> RESET-VAULT succeeds and enables passwordless login.
		resetDev := t.TempDir()
		t.Setenv("HEARTH_HOME", resetDev)
		var outBuf, errBuf bytes.Buffer
		resetCmd := loginCmd()
		resetCmd.SilenceUsage = true
		resetCmd.SilenceErrors = true
		resetCmd.SetIn(strings.NewReader("RESET\nRESET-VAULT\n"))
		resetCmd.SetOut(&outBuf)
		resetCmd.SetErr(&errBuf)
		resetCmd.SetArgs([]string{"--aigate", "--server", backend.URL, "--device", "cli-reset-ok"})
		if err := resetCmd.Execute(); err != nil {
			t.Fatalf("interactive CLI RESET-VAULT failed: %v (stderr=%s)", err, errBuf.String())
		}

		resetEng, err := client.NewEngine(resetDev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := resetEng.Secret("cli-old-secret"); err == nil {
			t.Fatal("expected cli-old-secret erased after RESET-VAULT")
		}
		if err := resetEng.SetSecret(client.Secret{Name: "cli-new-secret", Value: []byte("cli-fresh-ok")}); err != nil {
			t.Fatalf("set secret after CLI reset: %v", err)
		}

		nextDev := t.TempDir()
		scanNext, err := client.ScanAIGateForServer(t.Context(), nextDev, backend.URL, email)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := scanNext.Login(nextDev, backend.URL, "cli-next", "", noPassword); err != nil {
			t.Fatalf("subsequent QR login after CLI reset should be passwordless: %v", err)
		}
		nextEng, err := client.NewEngine(nextDev)
		if err != nil {
			t.Fatal(err)
		}
		if sec, err := nextEng.Secret("cli-new-secret"); err != nil || string(sec.Value) != "cli-fresh-ok" {
			t.Fatalf("next device secret read: got %q err=%v", sec.Value, err)
		}
	})

	// Subtest 3: Safety guard for identity_disabled=1 and JSON {"password":"..."} fallback.
	t.Run("IdentityDisabledRejectsResetWithoutCrashingLoop", func(t *testing.T) {
		const (
			email = "disabled-reset@example.com"
			pass  = "DisabledResetPass1!"
		)
		setIdent("disabledreset", email)

		seedDev := t.TempDir()
		if _, err := client.Register(seedDev, backend.URL, email, []byte(pass), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE users SET identity_disabled=1 WHERE email=?`, email); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Login(seedDev, backend.URL, email, []byte(pass), "dis-seed"); err != nil {
			t.Fatal(err)
		}
		seedEng, err := client.NewEngine(seedDev)
		if err != nil {
			t.Fatal(err)
		}
		if err := seedEng.SetSecret(client.Secret{Name: "keep-disabled-secret", Value: []byte("must-survive")}); err != nil {
			t.Fatal(err)
		}

		newDev := t.TempDir()
		t.Setenv("HEARTH_HOME", newDev)
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()

		cmd := loginCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetIn(inR)
		cmd.SetOut(outW)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend.URL, "--device", "dis-ui"})

		doneCh := make(chan error, 1)
		go func() {
			err := cmd.Execute()
			_ = outW.Close()
			doneCh <- err
		}()

		reader := bufio.NewReader(outR)
		readEvent := func() uiStdioEvent {
			t.Helper()
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read stdout JSON event failed: %v", err)
			}
			var ev uiStdioEvent
			if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &ev); err != nil {
				t.Fatalf("invalid JSON line %q: %v", line, err)
			}
			return ev
		}

		if ev := readEvent(); ev.Type != "qr" {
			t.Fatalf("expected qr, got %+v", ev)
		}
		if ev := readEvent(); ev.Type != "need_password" {
			t.Fatalf("expected need_password, got %+v", ev)
		}

		// Sending reset_vault on identity_disabled=1 returns 403 -> password_error without crashing loop.
		_, _ = io.WriteString(inW, `{"action":"reset_vault"}`+"\n")
		evErr := readEvent()
		if evErr.Type != "password_error" || evErr.Message == "" {
			t.Fatalf("expected password_error on disabled reset_vault, got %+v", evErr)
		}

		// User can still submit their real password as JSON {"password":"..."} on the same grant.
		pwJSON, _ := json.Marshal(map[string]string{"password": pass})
		_, _ = io.WriteString(inW, string(pwJSON)+"\n")
		evOK := readEvent()
		if evOK.Type != "success" || evOK.Email != email {
			t.Fatalf("expected success via JSON password after rejected reset, got %+v", evOK)
		}
		_ = inW.Close()
		if err := <-doneCh; err != nil {
			t.Fatalf("cmd failed: %v", err)
		}

		newEng, err := client.NewEngine(newDev)
		if err != nil {
			t.Fatal(err)
		}
		if sec, err := newEng.Secret("keep-disabled-secret"); err != nil || string(sec.Value) != "must-survive" {
			t.Fatalf("disabled user's secret must remain intact: got %q err=%v", sec.Value, err)
		}
	})

	// Subtest 4: Expired grant during --ui-stdio reset_vault emits error(code=expired) and exits 1,
	// and direct ResetVault=true against already-enrolled account does not wipe its vault.
	t.Run("ExpiredGrantAndAlreadyEnrolledGuard", func(t *testing.T) {
		const (
			email = "expired-reset@example.com"
			pass  = "ExpiredResetPass1!"
		)
		setIdent("expiredreset", email)

		seedDev := t.TempDir()
		if _, err := client.Register(seedDev, backend.URL, email, []byte(pass), ""); err != nil {
			t.Fatal(err)
		}

		// Capture grant expiry while waiting on need_password, then send reset_vault.
		newDev := t.TempDir()
		t.Setenv("HEARTH_HOME", newDev)
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()

		cmd := loginCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetIn(inR)
		cmd.SetOut(outW)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", backend.URL, "--device", "exp-reset-ui"})

		doneCh := make(chan error, 1)
		go func() {
			err := cmd.Execute()
			_ = outW.Close()
			doneCh <- err
		}()

		reader := bufio.NewReader(outR)
		readEvent := func() uiStdioEvent {
			t.Helper()
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read stdout JSON event failed: %v", err)
			}
			var ev uiStdioEvent
			if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &ev); err != nil {
				t.Fatalf("invalid JSON line %q: %v", line, err)
			}
			return ev
		}

		if ev := readEvent(); ev.Type != "qr" {
			t.Fatalf("expected qr, got %+v", ev)
		}
		if ev := readEvent(); ev.Type != "need_password" {
			t.Fatalf("expected need_password, got %+v", ev)
		}

		// Expire the active grant past 5-minute TTL before reset_vault is sent.
		clockOffset.Add(int64(10 * time.Minute))
		_, _ = io.WriteString(inW, `{"action":"reset_vault"}`+"\n")
		evErr := readEvent()
		if evErr.Type != "error" || evErr.Code != "expired" {
			t.Fatalf("expected error(code=expired) on expired reset_vault grant, got %+v", evErr)
		}
		_ = inW.Close()
		err := <-doneCh
		var ec *exitCodeError
		if !errors.As(err, &ec) || ec.code != 1 {
			t.Fatalf("expired reset_vault: got err=%v want exitCodeError(1)", err)
		}
	})

	// Subtest 5: Direct API safety guards for reset_vault=true:
	// - already-enrolled account does NOT wipe vault or overwrite enc_vault_key_identity
	// - different AIGate subject on bound account returns 403 and preserves vault
	// - missing bootstrap_key with reset_vault=true returns 400
	t.Run("DirectAPISafetyGuards", func(t *testing.T) {
		gwKey := hex.EncodeToString(crypto.RandomBytes(32))
		gwDataDir := t.TempDir()
		gwSrv, err := server.New(server.Config{
			DataDir:          gwDataDir,
			Registration:     "open",
			AIGateGatewayKey: gwKey,
			AuthPerMin:       1000,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer gwSrv.Close()
		gwBackend := httptest.NewServer(gwSrv)
		defer gwBackend.Close()

		attestGrant := func(email, subject string) string {
			t.Helper()
			verifier := hex.EncodeToString(crypto.RandomBytes(32))
			sum := sha256.Sum256([]byte(verifier))
			body, _ := json.Marshal(map[string]string{"challenge": hex.EncodeToString(sum[:])})
			req, _ := http.NewRequest(http.MethodPost, gwBackend.URL+"/v1/auth/aigate/attest", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+gwKey)
			req.Header.Set("X-Hearth-Identity-Type", "PERSONAL")
			req.Header.Set("X-Hearth-Email", email)
			req.Header.Set("X-Hearth-Subject", subject)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("attest status = %d want 200", resp.StatusCode)
			}
			return verifier
		}

		postSession := func(payload map[string]any) *http.Response {
			t.Helper()
			body, _ := json.Marshal(payload)
			req, _ := http.NewRequest(http.MethodPost, gwBackend.URL+"/v1/auth/aigate/session", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			return resp
		}

		// Register legacy password account and bind+enroll via first reset.
		const email = "guard-direct@example.com"
		const pass = "GuardDirectPass1!"
		seedHome := t.TempDir()
		if _, err := client.Register(seedHome, gwBackend.URL, email, []byte(pass), ""); err != nil {
			t.Fatal(err)
		}

		// 1) Missing bootstrap_key with reset_vault=true -> 400.
		vBad := attestGrant(email, "guardsub")
		respBad := postSession(map[string]any{
			"verifier":    vBad,
			"device_name": "bad-reset",
			"email":       email,
			"reset_vault": true,
		})
		respBad.Body.Close()
		if respBad.StatusCode != http.StatusBadRequest {
			t.Fatalf("reset_vault without bootstrap_key status = %d want 400", respBad.StatusCode)
		}

		// 2) Legitimate reset populates enc_vault_key_identity and binds guardsub.
		boot1 := crypto.RandomBytes(crypto.KeySize)
		respOK := postSession(map[string]any{
			"verifier":      vBad, // grant was not consumed by 400
			"device_name":   "guard-dev-1",
			"email":         email,
			"bootstrap_key": boot1,
			"reset_vault":   true,
		})
		if respOK.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(respOK.Body)
			respOK.Body.Close()
			t.Fatalf("initial reset status = %d body=%s", respOK.StatusCode, string(b))
		}
		var lr struct {
			Token       string `json:"token"`
			DeviceID    string `json:"device_id"`
			EncVaultKey []byte `json:"enc_vault_key"`
		}
		if err := json.NewDecoder(respOK.Body).Decode(&lr); err != nil {
			respOK.Body.Close()
			t.Fatal(err)
		}
		respOK.Body.Close()
		vk1, err := crypto.UnwrapWithKEK(lr.EncVaultKey, boot1)
		if err != nil {
			t.Fatalf("unwrap vault key 1: %v", err)
		}

		gwDB, err := sql.Open("sqlite", filepath.Join(gwDataDir, "hearth.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer gwDB.Close()
		var idWrappedBefore []byte
		if err := gwDB.QueryRow(`SELECT enc_vault_key_identity FROM users WHERE email=?`, email).Scan(&idWrappedBefore); err != nil {
			t.Fatal(err)
		}

		// 3) Passing reset_vault=true when enc_vault_key_identity is ALREADY present must NOT rotate/wipe vault.
		vDup := attestGrant(email, "guardsub")
		boot2 := crypto.RandomBytes(crypto.KeySize)
		respDup := postSession(map[string]any{
			"verifier":      vDup,
			"device_name":   "guard-dev-2",
			"email":         email,
			"bootstrap_key": boot2,
			"reset_vault":   true,
		})
		if respDup.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(respDup.Body)
			respDup.Body.Close()
			t.Fatalf("reset_vault on already-enrolled status = %d body=%s", respDup.StatusCode, string(b))
		}
		var lr2 struct {
			EncVaultKey []byte `json:"enc_vault_key"`
		}
		if err := json.NewDecoder(respDup.Body).Decode(&lr2); err != nil {
			respDup.Body.Close()
			t.Fatal(err)
		}
		respDup.Body.Close()
		vk2, err := crypto.UnwrapWithKEK(lr2.EncVaultKey, boot2)
		if err != nil {
			t.Fatalf("unwrap vault key 2: %v", err)
		}
		if !bytes.Equal(vk1, vk2) {
			t.Fatal("reset_vault=true on already-enrolled account rotated vault key instead of keeping existing vault")
		}
		var idWrappedAfter []byte
		if err := gwDB.QueryRow(`SELECT enc_vault_key_identity FROM users WHERE email=?`, email).Scan(&idWrappedAfter); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(idWrappedBefore, idWrappedAfter) {
			t.Fatal("reset_vault=true on already-enrolled account modified enc_vault_key_identity")
		}

		// 4) Different subject on an already-bound account (even with empty enc_vault_key_identity) must fail with 403.
		if _, err := gwDB.Exec(`UPDATE users SET enc_vault_key_identity=x'' WHERE email=?`, email); err != nil {
			t.Fatal(err)
		}
		vWrongSub := attestGrant(email, "attacker-subject")
		respWrong := postSession(map[string]any{
			"verifier":      vWrongSub,
			"device_name":   "attacker-dev",
			"email":         email,
			"bootstrap_key": crypto.RandomBytes(crypto.KeySize),
			"reset_vault":   true,
		})
		respWrong.Body.Close()
		if respWrong.StatusCode != http.StatusForbidden {
			t.Fatalf("reset_vault with different subject status = %d want 403", respWrong.StatusCode)
		}
		// Original device token must still be valid (not revoked by rejected attacker reset).
		chkReq, _ := http.NewRequest(http.MethodGet, gwBackend.URL+"/v1/devices", nil)
		chkReq.Header.Set("Authorization", "Bearer "+lr.Token)
		chkResp, err := http.DefaultClient.Do(chkReq)
		if err != nil {
			t.Fatal(err)
		}
		chkResp.Body.Close()
		if chkResp.StatusCode != http.StatusOK {
			t.Fatalf("rejected attacker reset should not revoke victim token: status=%d want 200", chkResp.StatusCode)
		}
	})
}

func TestAIGateShortQRGoAndScannedState(t *testing.T) {
	const (
		appKey    = "qr-short-app"
		secretKey = "qr-short-secret"
		userEmail = "qr-short-user@example.com"
	)

	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_NO_BROWSER", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	_ = hookTestDaemonStarter(t)
	eac, _ := newMockEACForUIStdio(t, "qrshort", userEmail)

	var bootstrapHandler http.Handler
	bootstrapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bootstrapHandler.ServeHTTP(w, r)
	}))
	defer bootstrapSrv.Close()

	callbackURL := bootstrapSrv.URL + "/v1/auth/aigate/callback"
	srv, err := server.New(server.Config{
		DataDir:           t.TempDir(),
		Registration:      "closed",
		AIGateAppKey:      appKey,
		AIGateSecretKey:   secretKey,
		AIGateUUAPURL:     eac.URL,
		AIGateRedirectURL: callbackURL,
		AuthPerMin:        1000,
		EnrollPerMin:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	bootstrapHandler = srv.BootstrapHandler()

	mainSrv := httptest.NewServer(srv)
	defer mainSrv.Close()

	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	t.Run("APIAndBootstrapRelayAndCallbackHTML", func(t *testing.T) {
		challenge := hex.EncodeToString(crypto.RandomBytes(32))
		startBody, _ := json.Marshal(map[string]string{"challenge": challenge})
		resp, err := http.Post(mainSrv.URL+"/v1/auth/aigate/start", "application/json", bytes.NewReader(startBody))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("start status=%d body=%s", resp.StatusCode, string(b))
		}
		var startResp struct {
			State        string `json:"state"`
			AuthorizeURL string `json:"authorize_url"`
			QRURL        string `json:"qr_url"`
			ExpiresIn    int    `json:"expires_in"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&startResp); err != nil {
			t.Fatal(err)
		}
		wantPrefix := bootstrapSrv.URL + "/v1/auth/aigate/go/"
		if !strings.HasPrefix(startResp.QRURL, wantPrefix) {
			t.Fatalf("qr_url = %q, want prefix %q", startResp.QRURL, wantPrefix)
		}
		if len(startResp.QRURL) >= len(startResp.AuthorizeURL) {
			t.Fatalf("expected short qr_url (%d) < authorize_url (%d): qr=%q auth=%q",
				len(startResp.QRURL), len(startResp.AuthorizeURL), startResp.QRURL, startResp.AuthorizeURL)
		}
		if !strings.HasPrefix(startResp.AuthorizeURL, eac.URL+"/oauth2.0/authorize?") {
			t.Fatalf("unexpected authorize_url: %q", startResp.AuthorizeURL)
		}

		pollStatus := func() (string, string) {
			t.Helper()
			pb, _ := json.Marshal(map[string]string{"state": startResp.State, "challenge": challenge})
			pr, err := http.Post(mainSrv.URL+"/v1/auth/aigate/poll", "application/json", bytes.NewReader(pb))
			if err != nil {
				t.Fatal(err)
			}
			defer pr.Body.Close()
			if pr.StatusCode != http.StatusOK {
				b, _ := io.ReadAll(pr.Body)
				t.Fatalf("poll status=%d body=%s", pr.StatusCode, string(b))
			}
			var out struct {
				Status string `json:"status"`
				Email  string `json:"email"`
			}
			if err := json.NewDecoder(pr.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
			return out.Status, out.Email
		}

		// Before scanning -> pending.
		if st, _ := pollStatus(); st != "pending" {
			t.Fatalf("poll before scan = %q, want pending", st)
		}

		// Phone scans short QR URL on bootstrap listener -> 302 to exact authorize_url + marks scanned.
		goResp, err := noRedirectClient.Get(startResp.QRURL)
		if err != nil {
			t.Fatal(err)
		}
		goResp.Body.Close()
		if goResp.StatusCode != http.StatusFound {
			t.Fatalf("GET qr_url status = %d, want 302", goResp.StatusCode)
		}
		if cc := goResp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("GET qr_url Cache-Control = %q, want no-store", cc)
		}
		if loc := goResp.Header.Get("Location"); loc != startResp.AuthorizeURL {
			t.Fatalf("GET qr_url Location = %q, want exact %q", loc, startResp.AuthorizeURL)
		}

		// Poll after scan -> scanned (stable across multiple polls).
		for i := 0; i < 2; i++ {
			if st, _ := pollStatus(); st != "scanned" {
				t.Fatalf("poll %d after scan = %q, want scanned", i+1, st)
			}
		}

		// Complete OAuth2 callback by following authorize_url through mock EAC -> bootstrapSrv callback.
		cbResp, err := http.Get(startResp.AuthorizeURL)
		if err != nil {
			t.Fatal(err)
		}
		cbHTMLBytes, _ := io.ReadAll(cbResp.Body)
		cbResp.Body.Close()
		cbHTML := string(cbHTMLBytes)
		if cbResp.StatusCode != http.StatusOK {
			t.Fatalf("callback status = %d, want 200 (body=%s)", cbResp.StatusCode, cbHTML)
		}
		for _, want := range []string{
			`<meta name="viewport"`,
			`prefers-color-scheme:dark`,
			`<svg`,
			`登录成功`,
			`Mac 上的 Hearth 已自动进入控制台，可直接关闭此页面`,
			`window.close()`,
			userEmail,
		} {
			if !strings.Contains(cbHTML, want) {
				t.Fatalf("callback success HTML missing %q:\n%s", want, cbHTML)
			}
		}

		// Re-hitting the short QR URL after completion must return 410 styled expired HTML card.
		expResp, err := noRedirectClient.Get(startResp.QRURL)
		if err != nil {
			t.Fatal(err)
		}
		expBodyBytes, _ := io.ReadAll(expResp.Body)
		expResp.Body.Close()
		expBody := string(expBodyBytes)
		if expResp.StatusCode != http.StatusGone {
			t.Fatalf("reused qr_url status = %d, want 410", expResp.StatusCode)
		}
		if !strings.Contains(expBody, "二维码已过期，请在 Mac 上的 Hearth 点击刷新重新扫码") {
			t.Fatalf("expired qr_url HTML missing expected message:\n%s", expBody)
		}

		// Poll after callback -> ready with email.
		if st, em := pollStatus(); st != "ready" || em != userEmail {
			t.Fatalf("poll after callback = (%q, %q), want (ready, %q)", st, em, userEmail)
		}

		// Verify callback error HTML escapes raw user/OAuth input safely.
		challenge2 := hex.EncodeToString(crypto.RandomBytes(32))
		sb2, _ := json.Marshal(map[string]string{"challenge": challenge2})
		r2, err := http.Post(mainSrv.URL+"/v1/auth/aigate/start", "application/json", bytes.NewReader(sb2))
		if err != nil {
			t.Fatal(err)
		}
		var start2 struct {
			State string `json:"state"`
		}
		if err := json.NewDecoder(r2.Body).Decode(&start2); err != nil {
			r2.Body.Close()
			t.Fatal(err)
		}
		r2.Body.Close()

		xssURL := callbackURL + "?state=" + url.QueryEscape(start2.State) + "&error=" + url.QueryEscape("<script>alert(1)</script>")
		errResp, err := http.Get(xssURL)
		if err != nil {
			t.Fatal(err)
		}
		errHTMLBytes, _ := io.ReadAll(errResp.Body)
		errResp.Body.Close()
		errHTML := string(errHTMLBytes)
		if errResp.StatusCode != http.StatusForbidden {
			t.Fatalf("error callback status = %d, want 403", errResp.StatusCode)
		}
		if strings.Contains(errHTML, "<script>alert(1)</script>") {
			t.Fatalf("callback error HTML reflected unescaped script tag:\n%s", errHTML)
		}
		if !strings.Contains(errHTML, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Fatalf("callback error HTML missing escaped error payload:\n%s", errHTML)
		}

		// Loopback redirect mode must omit qr_url.
		loopSrv, err := server.New(server.Config{
			DataDir:           t.TempDir(),
			Registration:      "closed",
			AIGateAppKey:      appKey,
			AIGateSecretKey:   secretKey,
			AIGateUUAPURL:     eac.URL,
			AIGateRedirectURL: "loopback",
			AuthPerMin:        1000,
			EnrollPerMin:      1000,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer loopSrv.Close()
		loopHTTP := httptest.NewServer(loopSrv)
		defer loopHTTP.Close()
		lbBody, _ := json.Marshal(map[string]string{
			"challenge":             hex.EncodeToString(crypto.RandomBytes(32)),
			"loopback_redirect_uri": "http://localhost:19876/callback",
		})
		lbResp, err := http.Post(loopHTTP.URL+"/v1/auth/aigate/start", "application/json", bytes.NewReader(lbBody))
		if err != nil {
			t.Fatal(err)
		}
		lbRaw, _ := io.ReadAll(lbResp.Body)
		lbResp.Body.Close()
		if lbResp.StatusCode != http.StatusOK {
			t.Fatalf("loopback start status=%d body=%s", lbResp.StatusCode, string(lbRaw))
		}
		if strings.Contains(string(lbRaw), `"qr_url"`) {
			t.Fatalf("loopback start must omit qr_url, got: %s", string(lbRaw))
		}
	})

	t.Run("UIStdioEmitsQRWithQRURLAndSingleScannedEvent", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HEARTH_HOME", home)

		pr, pw := io.Pipe()
		var stderr bytes.Buffer
		cmd := loginCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetOut(pw)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"--aigate", "--ui-stdio", "--server", mainSrv.URL, "--device", "mac-qr-stdio"})

		cmdDone := make(chan error, 1)
		go func() {
			err := cmd.Execute()
			_ = pw.Close()
			cmdDone <- err
		}()

		type rawEvent struct {
			raw string
			ev  uiStdioEvent
		}
		evCh := make(chan rawEvent, 16)
		go func() {
			sc := bufio.NewScanner(pr)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" {
					continue
				}
				var ev uiStdioEvent
				if err := json.Unmarshal([]byte(line), &ev); err == nil {
					evCh <- rawEvent{raw: line, ev: ev}
				}
			}
			close(evCh)
		}()

		// 1. Expect qr event with both qr_url and authorize_url.
		var qrEv rawEvent
		select {
		case qrEv = <-evCh:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for qr event")
		}
		if qrEv.ev.Type != "qr" || qrEv.ev.QRURL == "" || !strings.HasPrefix(qrEv.ev.QRURL, bootstrapSrv.URL+"/v1/auth/aigate/go/") {
			t.Fatalf("unexpected qr event: %s", qrEv.raw)
		}
		if !strings.HasPrefix(qrEv.ev.AuthorizeURL, eac.URL+"/oauth2.0/authorize?") {
			t.Fatalf("unexpected authorize_url in qr event: %s", qrEv.raw)
		}

		// 2. Simulate phone scanning the short QR URL (302 without completing callback yet).
		scanResp, err := noRedirectClient.Get(qrEv.ev.QRURL)
		if err != nil {
			t.Fatal(err)
		}
		scanResp.Body.Close()
		if scanResp.StatusCode != http.StatusFound {
			t.Fatalf("phone scan GET qr_url status = %d, want 302", scanResp.StatusCode)
		}
		redirectLoc := scanResp.Header.Get("Location")
		if redirectLoc != qrEv.ev.AuthorizeURL {
			t.Fatalf("phone scan redirect Location = %q, want %q", redirectLoc, qrEv.ev.AuthorizeURL)
		}

		// 3. Expect exact byte-for-byte scanned JSON event.
		var scannedEv rawEvent
		select {
		case scannedEv = <-evCh:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for scanned event")
		}
		const wantScannedLine = `{"type":"scanned","event":"scanned","message":"请在手机完成确认"}`
		if scannedEv.raw != wantScannedLine {
			t.Fatalf("scanned event JSON = %s, want exact %s", scannedEv.raw, wantScannedLine)
		}

		// 4. Re-hit qr_url and wait across another poll cycle: must NOT emit duplicate scanned event.
		if r2, err := noRedirectClient.Get(qrEv.ev.QRURL); err == nil {
			r2.Body.Close()
		}
		select {
		case extra := <-evCh:
			t.Fatalf("unexpected extra event before callback completion: %s", extra.raw)
		case <-time.After(650 * time.Millisecond):
		}

		// 5. Complete OAuth2 confirmation on phone -> expect success event.
		cbResp, err := http.Get(redirectLoc)
		if err != nil {
			t.Fatal(err)
		}
		cbResp.Body.Close()
		if cbResp.StatusCode != http.StatusOK {
			t.Fatalf("phone confirmation callback status = %d, want 200", cbResp.StatusCode)
		}

		var successEv rawEvent
		select {
		case successEv = <-evCh:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for success event")
		}
		if successEv.ev.Type != "success" || successEv.ev.Email != userEmail || successEv.ev.Server != mainSrv.URL || successEv.ev.DeviceID == "" {
			t.Fatalf("unexpected success event: %s", successEv.raw)
		}

		if err := <-cmdDone; err != nil {
			t.Fatalf("ui-stdio login failed: %v (stderr=%s)", err, stderr.String())
		}
		for extra := range evCh {
			t.Fatalf("unexpected trailing event: %s", extra.raw)
		}
	})
}
