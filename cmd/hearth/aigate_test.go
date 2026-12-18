package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
		normalEmail  = "alice.wang@baidu.com"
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
	const legacy1Email = "legacy1@baidu.com"
	const legacy1Pass = "MasterPass123!"
	seed1 := t.TempDir()
	if _, err := client.Register(seed1, backend.URL, legacy1Email, []byte(legacy1Pass), ""); err != nil {
		t.Fatalf("register legacy1: %v", err)
	}
	cfgSeed1, err := client.Login(seed1, backend.URL, legacy1Email, []byte(legacy1Pass), "seed-1")
	if err != nil {
		t.Fatalf("password login legacy1: %v", err)
	}
	// Calling /v1/auth/aigate/vault before AIGate binding must fail with 412.
	{
		body, _ := json.Marshal(map[string]any{"vault_key": crypto.RandomBytes(crypto.KeySize)})
		req, _ := http.NewRequest(http.MethodPost, backend.URL+"/v1/auth/aigate/vault", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+cfgSeed1.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusPreconditionFailed {
			t.Fatalf("unbound /v1/auth/aigate/vault status = %d want 412", resp.StatusCode)
		}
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
	const legacy2Email = "legacy2@baidu.com"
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
	const optOutEmail = "optout@baidu.com"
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
