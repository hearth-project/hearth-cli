package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestInstallerAndDownloadWithSelfSignedCert(t *testing.T) {
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if err := GenerateSelfSigned([]string{"127.0.0.1", "sync.internal"}, crt, key, time.Hour); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(key); st.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v", st.Mode().Perm())
	}
	pemData, _ := os.ReadFile(crt)
	bin := filepath.Join(dir, "fake-binary")
	os.WriteFile(bin, []byte("binary-content"), 0o755)
	srv, err := New(Config{DataDir: filepath.Join(dir, "data"), Logger: log.New(io.Discard, "", 0),
		Dist: &Distribution{PublicURL: "https://127.0.0.1:1/", BinaryPath: bin, CertPEM: pemData}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ts := httptest.NewUnstartedServer(srv)
	cert, _ := tls.LoadX509KeyPair(crt, key)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	ts.StartTLS()
	defer ts.Close()

	// A client trusting only the generated cert can connect (IP SAN works).
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pemData)
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	get := func(p string) (int, string) {
		resp, err := hc.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	code, script := get("/install.sh")
	sum := sha256.Sum256([]byte("binary-content"))
	pin, _ := SPKIPin(pemData)
	for _, want := range []string{"URL='https://127.0.0.1:1'", "SHA256='" + hex.EncodeToString(sum[:]) + "'",
		"BEGIN CERTIFICATE", "--cacert", "setup --server"} {
		if code != 200 || !strings.Contains(script, want) {
			t.Fatalf("install.sh missing %q (status %d)", want, code)
		}
	}
	for _, lang := range []string{"en", "zh"} {
		code, page := get("/?lang=" + lang)
		if code != 200 || !strings.Contains(page, "</html>") {
			t.Fatalf("incomplete %s download page (HTTP %d)", lang, code)
		}
		for _, suffix := range []string{"", " --new", " --install-only"} {
			command := `<pre class="install-command">` + srv.InstallCommand() + suffix + "</pre>"
			if !strings.Contains(html.UnescapeString(page), command) {
				t.Fatalf("missing %s install command with suffix %q", lang, suffix)
			}
		}
	}
	// Default: plain -k (the installer pins the embedded cert afterwards).
	if c := srv.InstallCommand(); !strings.Contains(c, " -k "+srv.dist.PublicURL+"/install.sh)") || strings.Contains(c, "pinnedpubkey") {
		t.Fatalf("default install command: %s", c)
	}
	srv.dist.PinInstall = true
	if !strings.Contains(srv.InstallCommand(), "--pinnedpubkey '"+pin+"'") {
		t.Fatalf("install command lacks pin: %s", srv.InstallCommand())
	}
	if code, body := get("/download/" + srv.dist.names()[0]); code != 200 || body != "binary-content" {
		t.Fatalf("download: %d %q", code, body)
	}
	if code, _ := get("/download/hearth-evil-os"); code != 404 {
		t.Fatalf("unknown binary: %d", code)
	}
	if code, _ := get("/download/..%2f..%2fetc%2fpasswd"); code != 404 {
		t.Fatalf("traversal: %d", code)
	}
}

func TestInstallerDisabledWithoutPublicURL(t *testing.T) {
	srv, err := New(Config{DataDir: t.TempDir(), Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/install.sh", nil))
	if rec.Code != 404 {
		t.Fatalf("status %d", rec.Code)
	}
	if _, err := New(Config{DataDir: t.TempDir(), Dist: &Distribution{PublicURL: "https://x/'; rm -rf ~", BinaryPath: "/bin/sh"}}); err == nil {
		t.Fatal("unsafe public URL accepted")
	}
}

// The installer picks the build for the host (uname), verifies its checksum
// and runs setup; hosts without a build get a clear error.
// The menu bar app compares its own version with the one stamped in the
// served app, which a CI build sets apart from the release's VERSION.
func TestDistServesAppVersion(t *testing.T) {
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	os.MkdirAll(dist, 0o755)
	own := filepath.Join(dist, "hearth-"+runtime.GOOS+"-"+runtime.GOARCH)
	os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(dist, "VERSION"), []byte("0.1.3-20261124.1357\n"), 0o644)
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	f, _ := zw.Create("Hearth.app/Contents/Info.plist")
	f.Write([]byte("<plist><dict>\n\t<key>CFBundleShortVersionString</key>\n\t<string>0.1.0-ci.66</string>\n</dict></plist>\n"))
	zw.Close()
	app := filepath.Join(dist, "hearth-menubar-darwin.zip")
	os.WriteFile(app, zb.Bytes(), 0o644)
	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer ts.Close()
	srv, err := New(Config{DataDir: filepath.Join(dir, "data"), Logger: log.New(io.Discard, "", 0),
		Dist: &Distribution{PublicURL: ts.URL, BinaryPath: own, Dir: dist}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	h = srv
	resp, err := http.Get(ts.URL + "/v1/dist")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Version     string
		Apps        map[string]string
		AppVersions map[string]string `json:"app_versions"`
	}
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m.Version != "0.1.3-20261124.1357" || m.Apps["hearth-menubar-darwin.zip"] == "" || m.AppVersions["hearth-menubar-darwin.zip"] != "0.1.0-ci.66" {
		t.Fatalf("manifest %+v", m)
	}
	// An archive without a readable version is still served, without one.
	os.WriteFile(app, []byte("app"), 0o644)
	ds, err := newDist(&Distribution{PublicURL: ts.URL, BinaryPath: own, Dir: dist})
	if err != nil || ds.apps["hearth-menubar-darwin.zip"].sha256 == "" || len(ds.appVersions) != 0 {
		t.Fatalf("dist %+v %v", ds, err)
	}
}

func TestInstallerPicksPlatformBuild(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	os.MkdirAll(dist, 0o755)
	fake := func(name string) string {
		p := filepath.Join(dist, name)
		os.WriteFile(p, []byte("#!/bin/sh\necho \"ran "+name+" $*\"\n"), 0o755)
		return p
	}
	ownName := "hearth-" + runtime.GOOS + "-" + runtime.GOARCH
	own := fake(ownName)
	added := 1
	for _, plat := range []string{"hearth-darwin-arm64", "hearth-linux-arm64", "hearth-linux-amd64"} {
		if added == 3 {
			break
		}
		if plat != ownName {
			fake(plat)
			added++
		}
	}
	os.WriteFile(filepath.Join(dist, "hearth-windows-amd64.exe"), []byte("x"), 0o755)    // ignored
	os.WriteFile(filepath.Join(dist, "hearth-menubar-darwin.zip"), []byte("app"), 0o644) // an app, not a platform
	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer ts.Close()
	srv, err := New(Config{DataDir: filepath.Join(dir, "data"), Logger: log.New(io.Discard, "", 0),
		Dist: &Distribution{PublicURL: ts.URL, BinaryPath: own, Dir: dist}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	h = srv

	resp, err := http.Get(ts.URL + "/v1/dist")
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Binaries, Apps map[string]string }
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if len(m.Binaries) != 3 || m.Binaries["hearth-darwin-arm64"] == "" || len(m.Apps) != 1 || m.Apps["hearth-menubar-darwin.zip"] == "" {
		t.Fatalf("manifest %+v", m)
	}
	if r, err := http.Get(ts.URL + "/download/hearth-menubar-darwin.zip"); err != nil || r.StatusCode != 200 {
		t.Fatalf("app download: %v %v", r, err)
	} else {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if string(b) != "app" {
			t.Fatalf("app body %q", b)
		}
	}
	if s, _ := http.Get(ts.URL + "/install.sh"); s != nil {
		b, _ := io.ReadAll(s.Body)
		s.Body.Close()
		if strings.Contains(string(b), "menubar") {
			t.Fatal("the installer lists the app as a platform")
		}
	}

	var runArgs func(unameS, unameM, args string) (string, error)
	release := "3.2.0-test"
	macOS := "12.0"
	verbose := "0"
	var lastHome string
	linkDir := t.TempDir() // never the real /usr/local/bin
	run := func(unameS, unameM string) (string, error) { return runArgs(unameS, unameM, "--email me@example.com") }
	runArgs = func(unameS, unameM, args string) (string, error) {
		shim := filepath.Join(t.TempDir(), "bin")
		os.MkdirAll(shim, 0o755)
		os.WriteFile(filepath.Join(shim, "uname"), []byte("#!/bin/sh\ncase \"$1\" in -s) echo "+unameS+";; -m) echo "+unameM+";; -r) echo "+release+";; esac\n"), 0o755)
		os.WriteFile(filepath.Join(shim, "sw_vers"), []byte("#!/bin/sh\necho "+macOS+"\n"), 0o755)
		home := t.TempDir()
		cmd := exec.Command("sh", "-c", srv.InstallCommand()+" "+args)
		cmd.Env = []string{"PATH=" + shim + ":" + os.Getenv("PATH"), "HOME=" + home, "HEARTH_PASSWORD=x",
			"HEARTH_LINK_DIRS=" + linkDir, "HEARTH_VERBOSE=" + verbose}
		out, err := cmd.CombinedOutput()
		lastHome = home
		return string(out), err
	}
	out, err := run("Linux", "aarch64")
	if err != nil || !strings.Contains(out, "ran hearth-linux-arm64 setup --server "+ts.URL+" --email me@example.com") {
		t.Fatalf("linux arm64: %v\n%s", err, out)
	}
	if strings.Contains(out, "Downloading Hearth") || strings.Contains(out, "Installed Hearth") {
		t.Fatalf("setup should own the install summary: %s", out)
	}
	verbose = "1"
	if out, err := run("Linux", "aarch64"); err != nil || !strings.Contains(out, "Downloading Hearth for linux-arm64") ||
		!strings.Contains(out, "Installed Hearth") {
		t.Fatalf("verbose install: %v\n%s", err, out)
	}
	verbose = "0"
	// --install-only: binary installed, setup not run (the agent skill drives it).
	// Skills are installed for the machine's agents either way.
	if out, err := runArgs("Linux", "aarch64", "--install-only"); err != nil || strings.Contains(out, "ran hearth-linux-arm64 setup") ||
		!strings.Contains(out, "ran hearth-linux-arm64 onboard install-skill --quiet") ||
		!strings.Contains(out, "Installed Hearth") || !strings.Contains(out, "hearth setup --server "+ts.URL) {
		t.Fatalf("install-only: %v\n%s", err, out)
	}
	// New terminals find hearth: PATH line in the startup files, added once.
	rc, _ := os.ReadFile(filepath.Join(lastHome, ".bashrc"))
	if !strings.Contains(string(rc), lastHome+"/.local/bin:$PATH") {
		t.Fatalf(".bashrc: %q", rc)
	}
	if out, _ := exec.Command("bash", "-c", "HOME="+lastHome+"; . "+lastHome+"/.bashrc; command -v hearth").Output(); !strings.Contains(string(out), "/.local/bin/hearth") {
		t.Fatalf("new shell does not find hearth: %q", out)
	}
	cmd := exec.Command("sh", "-c", srv.InstallCommand()+" --install-only")
	cmd.Env = []string{"PATH=" + linkDir + ":" + os.Getenv("PATH"), "HOME=" + lastHome, "HEARTH_LINK_DIRS=" + linkDir}
	cmd.CombinedOutput()
	rc, _ = os.ReadFile(filepath.Join(lastHome, ".bashrc"))
	if strings.Count(string(rc), "added by the hearth installer") != 1 {
		t.Fatalf("PATH line added twice: %q", rc)
	}
	// A writable directory already on PATH gets a link: works without a new shell.
	if dst, err := os.Readlink(filepath.Join(linkDir, "hearth")); err != nil || dst != lastHome+"/.local/bin/hearth" {
		t.Fatalf("link: %q %v", dst, err)
	}
	resp, err = http.Get(ts.URL + "/onboard/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	skill, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(skill), "name: hearth\n") || !strings.Contains(string(skill), "This server: "+ts.URL) {
		t.Fatalf("onboard skill:\n%.400s", skill)
	}
	if out, err := run("Darwin", "arm64"); err != nil || !strings.Contains(out, "ran hearth-darwin-arm64") {
		t.Fatalf("darwin arm64: %v\n%s", err, out)
	}
	if out, err := run("Darwin", "x86_64"); err == nil || !strings.Contains(out, "no build for darwin-amd64") {
		t.Fatalf("missing build: %v\n%s", err, out)
	}
	for _, tc := range []struct{ os, release, minimum string }{
		{"Linux", "2.6.32-754.el6", "Linux kernel 3.2"}, {"Linux", "3.1.99", "Linux kernel 3.2"}, {"Darwin", "11.7.10", "macOS 12"},
	} {
		release, macOS = tc.release, tc.release
		out, err := run(tc.os, "arm64")
		if err == nil || !strings.Contains(out, tc.release) || !strings.Contains(out, tc.minimum+" or newer is required") || strings.Contains(out, "Installed Hearth") {
			t.Fatalf("unsupported %s %s: %v %s", tc.os, tc.release, err, out)
		}
		if entries, err := os.ReadDir(lastHome); err != nil || len(entries) != 0 {
			t.Fatalf("preflight modified home: %v %v", entries, err)
		}
	}
	release = "3.10.0-test"
	// A tampered binary fails the checksum.
	os.WriteFile(filepath.Join(dist, "hearth-linux-arm64"), []byte("#!/bin/sh\necho evil\n"), 0o755)
	if out, err := run("Linux", "aarch64"); err == nil || !strings.Contains(out, "checksum mismatch") {
		t.Fatalf("tampered: %v\n%s", err, out)
	}
}

// A clean macOS zsh machine (no Homebrew, no pre-existing rc files) must get
// hearth on PATH in new terminals: the installer creates ~/.zshrc and
// ~/.zprofile (macOS Terminal starts zsh as a login shell), adds the PATH
// line exactly once, and never creates ~/.bash_profile (that would shadow
// ~/.profile in bash login shells). HEARTH_NO_PATH=1 skips all of it.
func TestInstallerZshPath(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	os.MkdirAll(dist, 0o755)
	fake := func(name string) string {
		p := filepath.Join(dist, name)
		os.WriteFile(p, []byte("#!/bin/sh\necho \"ran "+name+" $*\"\n"), 0o755)
		return p
	}
	own := fake("hearth-" + runtime.GOOS + "-" + runtime.GOARCH)
	fake("hearth-darwin-arm64") // the uname shim below asks for this build
	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer ts.Close()
	srv, err := New(Config{DataDir: filepath.Join(dir, "data"), Logger: log.New(io.Discard, "", 0),
		Dist: &Distribution{PublicURL: ts.URL, BinaryPath: own, Dir: dist}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	h = srv

	// Rendering: the startup-file loop covers zsh login (zprofile) and
	// interactive (zshrc) shells, only extends (never creates) .bash_profile,
	// and the PATH line is an idempotent guard so .zprofile then .zshrc do not
	// prepend the bin dir twice.
	script := srv.dist.installer(onlineFetch)
	for _, want := range []string{
		`"$HOME/.zprofile" "$HOME/.zshrc" "$HOME/.profile" "$HOME/.bash_profile" "$HOME/.bashrc"`,
		`*/.bash_profile) [ -f "$rc" ] || continue ;;`,
		`case \":\$PATH:\" in *\":$BIN_DIR:\"*)`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("rendered installer missing %q", want)
		}
	}

	shim := filepath.Join(t.TempDir(), "bin")
	os.MkdirAll(shim, 0o755)
	os.WriteFile(filepath.Join(shim, "uname"), []byte("#!/bin/sh\ncase \"$1\" in -s) echo Darwin;; -m) echo arm64;; esac\n"), 0o755)
	os.WriteFile(filepath.Join(shim, "sw_vers"), []byte("#!/bin/sh\necho 14.0\n"), 0o755)
	linkDir := t.TempDir() // never a real /usr/local/bin or /opt/homebrew/bin
	run := func(home string, extraEnv ...string) (string, error) {
		cmd := exec.Command("sh", "-c", srv.InstallCommand()+" --install-only")
		cmd.Env = append([]string{
			"PATH=" + shim + ":" + os.Getenv("PATH"),
			"HOME=" + home,
			"HEARTH_LINK_DIRS=" + linkDir,
		}, extraEnv...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	home := t.TempDir()
	if out, err := run(home); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	bin := home + "/.local/bin"
	want := `case ":$PATH:" in *":` + bin + `:"*) ;; *) export PATH="` + bin + `:$PATH" ;; esac  # added by the hearth installer`
	for _, rc := range []string{".zprofile", ".zshrc", ".profile", ".bashrc"} {
		b, err := os.ReadFile(filepath.Join(home, rc))
		if err != nil {
			t.Fatalf("%s not created: %v", rc, err)
		}
		if !strings.Contains(string(b), want) {
			t.Fatalf("%s missing PATH line:\n%s", rc, b)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".bash_profile")); !os.IsNotExist(err) {
		t.Fatalf(".bash_profile should not be created: %v", err)
	}
	// Sourcing ~/.zprofile (login) then ~/.zshrc (interactive), as macOS
	// Terminal's zsh does, prepends the bin dir only once.
	out, err := exec.Command("sh", "-c",
		"export PATH=/usr/bin:/bin; . "+home+"/.zprofile; . "+home+"/.zshrc; echo \"$PATH\"").Output()
	if err != nil {
		t.Fatalf("source zsh rc files: %v", err)
	}
	if strings.Count(string(out), bin) != 1 {
		t.Fatalf("bin dir on PATH more than once after .zprofile+.zshrc: %q", out)
	}
	// Idempotent: a second install adds no duplicate line.
	if out, err := run(home); err != nil {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	rc, _ := os.ReadFile(filepath.Join(home, ".zshrc"))
	if strings.Count(string(rc), "added by the hearth installer") != 1 {
		t.Fatalf("PATH line added twice: %q", rc)
	}
	// HEARTH_NO_PATH=1 skips the startup files entirely (the binary is still
	// installed, so only .local/.hearth appear, never an rc file).
	noPath := t.TempDir()
	if out, err := run(noPath, "HEARTH_NO_PATH=1"); err != nil {
		t.Fatalf("install HEARTH_NO_PATH: %v\n%s", err, out)
	}
	for _, rc := range []string{".zprofile", ".zshrc", ".profile", ".bashrc", ".bash_profile"} {
		if _, err := os.Stat(filepath.Join(noPath, rc)); !os.IsNotExist(err) {
			t.Fatalf("HEARTH_NO_PATH created %s: %v", rc, err)
		}
	}
}

func TestInfoAndLandingAIGateCapabilities(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "hearth-bin")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	type infoPayload struct {
		Registration   string `json:"registration"`
		AIGate         bool   `json:"aigate"`
		AIGateOAuth    bool   `json:"aigate_oauth"`
		AIGateLoopback bool   `json:"aigate_loopback"`
	}

	getInfo := func(srv *Server) infoPayload {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/info", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/v1/info status %d: %s", rec.Code, rec.Body.String())
		}
		var out infoPayload
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode /v1/info: %v", err)
		}
		return out
	}

	// 1. Non-AIGate server.
	sPlain, err := New(Config{
		DataDir:      filepath.Join(dir, "plain"),
		Logger:       log.New(io.Discard, "", 0),
		Registration: "open",
		Dist:         &Distribution{PublicURL: "https://hearth.example:8787", BinaryPath: bin},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sPlain.Close()
	if info := getInfo(sPlain); info != (infoPayload{Registration: "open"}) {
		t.Fatalf("plain /v1/info = %+v", info)
	}
	for _, lang := range []string{"zh", "en"} {
		rec := httptest.NewRecorder()
		sPlain.ServeHTTP(rec, httptest.NewRequest("GET", "/?lang="+lang, nil))
		page := html.UnescapeString(rec.Body.String())
		if !strings.Contains(page, "hearth machine install-command") || !strings.Contains(page, "+ 复制接入命令") {
			t.Fatalf("plain landing (%s) missing one-time callout:\n%s", lang, page)
		}
		if strings.Contains(page, "扫码登录") || strings.Contains(page, "Ruliu / EAC QR login") {
			t.Fatalf("plain landing (%s) should not show AIGate QR hint", lang)
		}
		wantNew := `<pre class="install-command">` + sPlain.InstallCommand() + ` --new</pre>`
		if !strings.Contains(page, wantNew) {
			t.Fatalf("plain open landing (%s) should still show --new command %q:\n%s", lang, wantNew, page)
		}
	}

	// 2. Direct EAC OAuth AIGate server.
	sEAC, err := New(Config{
		DataDir:         filepath.Join(dir, "eac"),
		Logger:          log.New(io.Discard, "", 0),
		Registration:    "open",
		AIGateAppKey:    "app",
		AIGateSecretKey: "secret",
		Dist:            &Distribution{PublicURL: "https://hearth.example:8787", BinaryPath: bin},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sEAC.Close()
	if info := getInfo(sEAC); info != (infoPayload{Registration: "open", AIGate: true, AIGateOAuth: true, AIGateLoopback: false}) {
		t.Fatalf("eac /v1/info = %+v", info)
	}
	for _, tc := range []struct {
		lang string
		want string
	}{
		{"zh", "如流 / EAC 扫码登录"},
		{"en", "Ruliu / EAC QR login is enabled"},
	} {
		rec := httptest.NewRecorder()
		sEAC.ServeHTTP(rec, httptest.NewRequest("GET", "/?lang="+tc.lang, nil))
		page := html.UnescapeString(rec.Body.String())
		if !strings.Contains(page, "hearth machine install-command") || !strings.Contains(page, "+ 复制接入命令") {
			t.Fatalf("eac landing (%s) missing one-time callout:\n%s", tc.lang, page)
		}
		if !strings.Contains(page, tc.want) {
			t.Fatalf("eac landing (%s) missing %q", tc.lang, tc.want)
		}
		wantBare := `<pre class="install-command">` + sEAC.InstallCommand() + `</pre>`
		if !strings.Contains(page, wantBare) {
			t.Fatalf("eac landing (%s) missing bare install command %q", tc.lang, wantBare)
		}
		if strings.Contains(page, "--new") {
			t.Fatalf("eac landing (%s) must not show --new:\n%s", tc.lang, page)
		}
	}
	skillRec := httptest.NewRecorder()
	sEAC.ServeHTTP(skillRec, httptest.NewRequest("GET", "/onboard/SKILL.md", nil))
	skillBody := skillRec.Body.String()
	if !strings.Contains(skillBody, "hearth machine install-command") || !strings.Contains(skillBody, "Ruliu / EAC QR login") {
		t.Fatalf("/onboard/SKILL.md missing one-time / EAC guidance")
	}

	// 3. Loopback EAC OAuth AIGate server.
	sLoop, err := New(Config{
		DataDir:           filepath.Join(dir, "loop"),
		Logger:            log.New(io.Discard, "", 0),
		Registration:      "closed",
		AIGateAppKey:      "app",
		AIGateSecretKey:   "secret",
		AIGateRedirectURL: "loopback",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sLoop.Close()
	if info := getInfo(sLoop); info != (infoPayload{Registration: "closed", AIGate: true, AIGateOAuth: true, AIGateLoopback: true}) {
		t.Fatalf("loopback /v1/info = %+v", info)
	}

	// 4. Gateway-key-only AIGate server (no direct OAuth).
	sGW, err := New(Config{
		DataDir:          filepath.Join(dir, "gw"),
		Logger:           log.New(io.Discard, "", 0),
		Registration:     "invite",
		AIGateGatewayKey: strings.Repeat("g", 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sGW.Close()
	if info := getInfo(sGW); info != (infoPayload{Registration: "invite", AIGate: true, AIGateOAuth: false, AIGateLoopback: false}) {
		t.Fatalf("gateway /v1/info = %+v", info)
	}
}
