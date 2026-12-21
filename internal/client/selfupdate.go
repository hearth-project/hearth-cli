package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// PlatformBinary is this client's name in the server's distribution.
func PlatformBinary() string { return "hearth-" + runtime.GOOS + "-" + runtime.GOARCH }

// UpdateResult describes a self-update.
type UpdateResult struct {
	Path    string
	Updated bool
	SHA256  string
	Version string // version of the server's builds ("" if it does not say)
	// Disabled: the server asked daemons not to update by themselves.
	Disabled bool
	// Skipped: why an automatic update left this build in place (a
	// development build, or the server's build is not newer).
	Skipped string
	// OnDisk: the server's build was already at exe (put there by the
	// installer, `hearth self-update` in a terminal, or a server deploy)
	// while an older one runs; Updated is set so the daemon restarts on it.
	OnDisk bool
	// Staged is a verified temporary executable owned by the caller.
	Staged   string
	Original os.FileInfo
}

// UpdateOptions tunes SelfUpdateWith.
type UpdateOptions struct {
	// Auto is a daemon's periodic check: it honours the server's
	// auto_update switch and this machine's opt-out, and only moves to a
	// newer release (see AutoUpdateSkip).
	Auto bool
	// Current is the running build's version ("" = unknown: checksums decide).
	Current   string
	StageOnly bool
	Prepared  *UpdateResult // verified download waiting for an idle relay
	SkipSHA   string
	Context   context.Context
}

// releaseRE: the versions the release scripts stamp (0.2.1, 0.2.1-20261208.1200).
var releaseRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-(\d{8})\.(\d{4}))?$`)

func releaseParts(v string) ([]int, bool) {
	m := releaseRE.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return nil, false
	}
	out := make([]int, 0, 5)
	for _, s := range m[1:] {
		n, _ := strconv.Atoi(s) // "" (no date) is 0: 0.1.0 sorts before 0.1.0-<date>
		out = append(out, n)
	}
	return out, true
}

// DevBuild reports a build made by hand from a branch: build metadata
// (0.1.0-20261030.1156+isolate) or anything the release scripts do not
// stamp (0.1.0-dev from a plain `go build`, a commit hash).
func DevBuild(v string) bool {
	_, ok := releaseParts(v)
	return v != "" && !ok
}

// AutoUpdateSkip says why the daemon must not replace the build current
// with the server's build served ("" = go ahead). A development build is
// kept (its config may be one the release does not know, and the release
// would rewrite it), and so is a build as new as or newer than the
// server's: the same version with another checksum is a build of a branch.
// When the server's version is not a release one, checksums decide.
func AutoUpdateSkip(current, served string) string {
	sv, ok := releaseParts(served)
	if !ok || current == "" {
		return ""
	}
	if DevBuild(current) {
		return "development build " + current + " (hearth self-update replaces it with the server's " + served + ")"
	}
	cv, _ := releaseParts(current)
	for i := range sv {
		switch {
		case sv[i] > cv[i]:
			return ""
		case sv[i] < cv[i]:
			return "the server's build " + served + " is older than this one, " + current
		}
	}
	return "the server's build has the same version " + served + " (this one is another build of it; hearth self-update replaces it)"
}

// VersionNewer reports whether served is newer than current. Release builds
// use the same version format as the daemon, while development builds may
// carry a suffix that is intentionally not part of the release ordering.
// Unknown versions are treated as different so a caller that has an app
// bundle without a stamped version can still offer the server's build.
func VersionNewer(current, served string) bool {
	current = strings.TrimSpace(current)
	served = strings.TrimSpace(served)
	if current == "" || served == "" || current == served {
		return false
	}
	// Local menu bar builds keep the release stamp before the -local suffix.
	cv, cok := releaseParts(strings.TrimSuffix(current, "-local"))
	sv, sok := releaseParts(served)
	if !cok || !sok {
		return true
	}
	for i := range sv {
		switch {
		case sv[i] > cv[i]:
			return true
		case sv[i] < cv[i]:
			return false
		}
	}
	return false
}

// SelfUpdate replaces the binary at exe with the server's build for this
// platform when their checksums differ. The download is verified against
// the manifest and swapped in atomically (rename in the same directory).
func SelfUpdate(home, server, exe string) (UpdateResult, error) {
	return SelfUpdateWith(home, server, exe, UpdateOptions{})
}

// SelfUpdateWith is SelfUpdate with options.
func SelfUpdateWith(home, server, exe string, o UpdateOptions) (UpdateResult, error) {
	res := UpdateResult{Path: exe}
	if o.Auto && !AutoUpdateEnabled(home) {
		res.Disabled = true
		return res, nil
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return res, err
	}
	hc.Timeout = 10 * time.Minute
	base := NewAPI(server, "", hc).Base
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return nil, err
		}
		return hc.Do(req)
	}
	resp, err := get("/v1/dist")
	if err != nil {
		return res, err
	}
	var m struct {
		Binaries   map[string]string `json:"binaries"`
		Version    string            `json:"version"`
		AutoUpdate *bool             `json:"auto_update"`
	}
	err = json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || err != nil {
		return res, fmt.Errorf("server has no client distribution (status %d); it must run with --public-url", resp.StatusCode)
	}
	res.Version = m.Version
	if o.Auto && m.AutoUpdate != nil && !*m.AutoUpdate {
		res.Disabled = true
		return res, nil
	}
	want, ok := m.Binaries[PlatformBinary()]
	if !ok {
		return res, fmt.Errorf("server has no build for %s", PlatformBinary())
	}
	res.SHA256 = want
	if o.Auto && want != "" && want == o.SkipSHA {
		res.Skipped = "this build previously failed daemon startup"
		return res, nil
	}
	res.Original, _ = os.Stat(exe)
	if p := o.Prepared; p != nil && p.Staged != "" && p.SHA256 == want && p.Version == m.Version && os.SameFile(p.Original, res.Original) {
		return *p, nil
	}
	if cur, err := fileSum(exe); err == nil && cur == want {
		// The file is the server's build, but the running daemon may be an
		// older one: the file was replaced under it. Restart on it.
		if o.Auto && o.Current != "" && m.Version != "" && o.Current != m.Version && AutoUpdateSkip(o.Current, m.Version) == "" {
			res.Updated, res.OnDisk = true, true
		}
		return res, nil
	}
	if o.Auto {
		if res.Skipped = AutoUpdateSkip(o.Current, m.Version); res.Skipped != "" {
			return res, nil
		}
	}
	resp, err = get("/download/" + PlatformBinary())
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("download: status %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".hearth-update-*")
	if err != nil {
		return res, err
	}
	defer func() {
		if res.Staged == "" {
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		tmp.Close()
		return res, err
	}
	if err := tmp.Close(); err != nil {
		return res, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return res, fmt.Errorf("checksum mismatch: got %s, manifest says %s", got, want)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return res, err
	}
	if o.StageOnly {
		res.Updated, res.Staged = true, tmp.Name()
		return res, nil
	}
	lock, err := LockUpdate(exe)
	if err != nil {
		return res, err
	}
	defer lock.Close()
	if cur, _ := os.Stat(exe); !os.SameFile(res.Original, cur) && (res.Original != nil || cur != nil) {
		return res, fmt.Errorf("installed executable changed during update")
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return res, err
	}
	res.Updated = true
	return res, nil
}

// LockUpdate serializes binary replacement across workspaces and manual
// updates sharing an installation directory. A busy updater retries later.
func LockUpdate(exe string) (*os.File, error) {
	f, err := os.Open(filepath.Dir(exe))
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ServerInfo describes the public sign-up and login capabilities advertised by
// GET /v1/info.
type ServerInfo struct {
	Registration   string `json:"registration"`
	AIGate         bool   `json:"aigate"`
	AIGateOAuth    bool   `json:"aigate_oauth"`
	AIGateLoopback bool   `json:"aigate_loopback"`
}

// FetchServerInfo queries GET /v1/info on server and returns its advertised
// registration and authentication capabilities.
func FetchServerInfo(home, server string) (ServerInfo, error) {
	hc, err := HTTPClient(home)
	if err != nil {
		return ServerInfo{}, err
	}
	hc.Timeout = 5 * time.Second
	resp, err := hc.Get(NewAPI(server, "", hc).Base + "/v1/info")
	if err != nil {
		return ServerInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ServerInfo{}, fmt.Errorf("server info: HTTP %d", resp.StatusCode)
	}
	var info ServerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return ServerInfo{}, err
	}
	return info, nil
}

// Registration returns how a server accepts new accounts: invite, open or
// closed ("" when the server does not say).
func Registration(home, server string) string {
	info, err := FetchServerInfo(home, server)
	if err != nil {
		return ""
	}
	return info.Registration
}

// autoUpdatePath: this machine's opt-out of daemon self-updates (not synced).
func autoUpdatePath(home string) string { return filepath.Join(home, "auto-update.json") }

// AutoUpdateEnabled reports whether the daemon installs new builds by
// itself on this machine (default yes; HEARTH_AUTO_UPDATE=0 turns it off).
func AutoUpdateEnabled(home string) bool {
	if os.Getenv("HEARTH_AUTO_UPDATE") == "0" {
		return false
	}
	var f struct {
		Enabled *bool `json:"enabled"`
	}
	if err := loadJSON(autoUpdatePath(home), &f); err == nil && f.Enabled != nil {
		return *f.Enabled
	}
	return true
}

// SetAutoUpdate turns daemon self-updates on or off for this machine.
func SetAutoUpdate(home string, on bool) error {
	b, err := jsonIndent(map[string]bool{"enabled": on})
	if err != nil {
		return err
	}
	return writeFileAtomic(autoUpdatePath(home), b, 0o600)
}

// ServerBuild returns the client version the server hands out ("" when
// unknown or unreachable; quick, for `hearth status`).
func ServerBuild(home, server string) string {
	hc, err := HTTPClient(home)
	if err != nil {
		return ""
	}
	hc.Timeout = 3 * time.Second
	resp, err := hc.Get(NewAPI(server, "", hc).Base + "/v1/dist")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var m struct {
		Version string `json:"version"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&m) != nil {
		return ""
	}
	return m.Version
}

// FileSHA256 is the hex SHA-256 of a file.
func FileSHA256(p string) (string, error) { return fileSum(p) }
