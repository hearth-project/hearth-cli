package client

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

// ErrWorkerScope is returned when a vault- or full-scope-only operation is
// invoked on a worker-scoped device.
var ErrWorkerScope = errors.New("operation not available on worker-scoped device")

// workerTempDir is the base directory for ephemeral worker state directories
// and the latest-worker pointer file (overridable in tests).
var workerTempDir = "/tmp"

func workerLatestPath() string {
	return filepath.Join(workerTempDir, fmt.Sprintf("hearth-worker-%d.latest", os.Getuid()))
}

func workerEndpointPath(home string) string {
	return filepath.Join(sshDir(home), "worker_endpoint.json")
}

func accountSSHKeysCachePath(home string) string {
	return filepath.Join(sshDir(home), "account_keys.json")
}

// FormatEnrollKey formats "hek_<16hex-id>.<base64url-raw-32B-secret>".
func FormatEnrollKey(id string, secret []byte) string {
	return api.EnrollKeyPrefix + id + "." + base64.RawURLEncoding.EncodeToString(secret)
}

// ParseEnrollKey parses "hek_<16hex-id>.<base64url-raw-32B-secret>".
func ParseEnrollKey(raw string) (id string, secret []byte, err error) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, api.EnrollKeyPrefix) {
		return "", nil, errors.New("invalid enrollment key (expected hek_<id>.<secret>)")
	}
	rest := strings.TrimPrefix(s, api.EnrollKeyPrefix)
	id, enc, ok := strings.Cut(rest, ".")
	if !ok || len(id) != 16 || id != strings.ToLower(id) {
		return "", nil, errors.New("invalid enrollment key (expected hek_<16hex-id>.<secret>)")
	}
	if _, hexErr := hex.DecodeString(id); hexErr != nil {
		return "", nil, errors.New("invalid enrollment key id (expected 16 lowercase hex chars)")
	}
	secret, err = base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(secret) != crypto.KeySize || base64.RawURLEncoding.EncodeToString(secret) != enc {
		return "", nil, errors.New("invalid enrollment key secret (expected 32-byte raw base64url)")
	}
	return id, secret, nil
}

// IssueEnrollKeyOptions configures a new enrollment key created by a full device.
type IssueEnrollKeyOptions struct {
	Name      string
	Scope     string // "worker" (default) or "full"
	Ephemeral bool
	TTL       time.Duration
	IdleTTL   time.Duration
	MaxUses   int // 0 = unlimited
	Tags      []string
}

// IssuedEnrollKey is returned when a new enrollment key is issued; RawKey is
// shown once because the server only stores sha256(InstallAuth(secret)).
type IssuedEnrollKey struct {
	api.CreateEnrollKeyResponse
	RawKey string `json:"key"`
}

// IssueEnrollKey generates 8-byte hex id + 32-byte random secret locally,
// computes AuthHash = sha256(crypto.InstallAuth(secret)), wraps vault key with
// crypto.InstallKey(secret) ONLY when Scope == "full" (leaves EncVaultKey nil
// when Scope == "worker"), collects current active SSHKeys as
// []api.AccountSSHKey so workers immediately receive authorized keys, calls
// POST /v1/enroll-keys, and returns IssuedEnrollKey.
func (e *Engine) IssueEnrollKey(opts IssueEnrollKeyOptions) (*IssuedEnrollKey, error) {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return nil, ErrWorkerScope
	}
	scope := strings.TrimSpace(opts.Scope)
	if scope == "" {
		scope = api.ScopeWorker
	}
	if scope != api.ScopeWorker && scope != api.ScopeFull {
		return nil, fmt.Errorf("invalid enrollment key scope %q (expected %q or %q)", scope, api.ScopeWorker, api.ScopeFull)
	}
	tags, err := normalizeTagList(opts.Tags)
	if err != nil {
		return nil, err
	}
	id := hex.EncodeToString(crypto.RandomBytes(8))
	secret := crypto.RandomBytes(crypto.KeySize)
	authHash := installAuthHash(crypto.InstallAuth(secret))

	var encVaultKey []byte
	if scope == api.ScopeFull {
		encVaultKey, err = crypto.WrapWithInstall(e.Vault.Key(), crypto.InstallKey(secret))
		if err != nil {
			return nil, err
		}
	}

	var sshKeys []api.AccountSSHKey
	if keys, kerr := e.SSHKeys(); kerr == nil && len(keys) > 0 {
		sshKeys = toAccountSSHKeys(keys)
	}

	ttlSecs := int64(opts.TTL / time.Second)
	if opts.TTL > 0 && ttlSecs == 0 {
		ttlSecs = 1
	}
	idleTTLSecs := int(opts.IdleTTL / time.Second)
	if opts.IdleTTL > 0 && idleTTLSecs == 0 {
		idleTTLSecs = 1
	}

	req := api.CreateEnrollKeyRequest{
		ID:          id,
		Name:        strings.TrimSpace(opts.Name),
		AuthHash:    authHash,
		Scope:       scope,
		Ephemeral:   opts.Ephemeral,
		IdleTTLSecs: idleTTLSecs,
		TTLSecs:     ttlSecs,
		MaxUses:     opts.MaxUses,
		Tags:        tags,
		EncVaultKey: encVaultKey,
		SSHKeys:     sshKeys,
	}
	resp, err := e.API.CreateEnrollKey(req)
	if err != nil {
		return nil, err
	}
	respID := resp.ID
	if respID == "" {
		respID = id
	}
	return &IssuedEnrollKey{
		CreateEnrollKeyResponse: resp,
		RawKey:                  FormatEnrollKey(respID, secret),
	}, nil
}

// CreateEnrollKey registers a new enrollment key via POST /v1/enroll-keys.
func (a *API) CreateEnrollKey(req api.CreateEnrollKeyRequest) (api.CreateEnrollKeyResponse, error) {
	var r api.CreateEnrollKeyResponse
	_, err := a.do("POST", "/v1/enroll-keys", req, nil, nil, &r)
	return r, err
}

// ListEnrollKeys returns the account's enrollment keys via GET /v1/enroll-keys.
func (a *API) ListEnrollKeys() ([]api.EnrollKey, error) {
	var r []api.EnrollKey
	_, err := a.do("GET", "/v1/enroll-keys", nil, nil, nil, &r)
	return r, err
}

// RevokeEnrollKey revokes an enrollment key via DELETE /v1/enroll-keys/{ref}.
func (a *API) RevokeEnrollKey(ref string, revokeDevices bool) (api.RevokeEnrollKeyResponse, error) {
	path := "/v1/enroll-keys/" + url.PathEscape(ref)
	if revokeDevices {
		path += "?revoke_devices=1"
	}
	var r api.RevokeEnrollKeyResponse
	_, err := a.do("DELETE", path, nil, nil, nil, &r)
	return r, err
}

// EnrollLogin redeems an enrollment key via POST /v1/auth/enroll.
func (a *API) EnrollLogin(req api.EnrollLoginRequest) (api.EnrollLoginResponse, error) {
	var r api.EnrollLoginResponse
	_, err := a.do("POST", "/v1/auth/enroll", req, nil, nil, &r)
	return r, err
}

// SelfDeregister removes the calling device via DELETE /v1/devices/self.
func (a *API) SelfDeregister(ephemeralOnly bool) error {
	flag := "0"
	if ephemeralOnly {
		flag = "1"
	}
	_, err := a.do("DELETE", "/v1/devices/self?ephemeral_only="+flag, nil, nil, nil, nil)
	return err
}

// PutAccountSSHKeys publishes the account's active authorized SSH public keys
// via PUT /v1/account/ssh-keys for vault-less worker devices.
func (a *API) PutAccountSSHKeys(keys []api.AccountSSHKey) error {
	if keys == nil {
		keys = []api.AccountSSHKey{}
	}
	_, err := a.do("PUT", "/v1/account/ssh-keys", api.AccountSSHKeysPayload{Keys: keys}, nil, nil, nil)
	return err
}

// GetAccountSSHKeys fetches the account's authorized SSH public keys via
// GET /v1/account/ssh-keys.
func (a *API) GetAccountSSHKeys() ([]api.AccountSSHKey, error) {
	var payload api.AccountSSHKeysPayload
	_, err := a.do("GET", "/v1/account/ssh-keys", nil, nil, nil, &payload)
	if err != nil {
		return nil, err
	}
	return payload.Keys, nil
}

// WaitMachinePoll issues one long-poll request to GET /v1/machines/wait.
// Returns (nil, nil) on HTTP 204 No Content.
func (a *API) WaitMachinePoll(ctx context.Context, tag, alias string, pollTimeout time.Duration) (*api.MachineWaitResponse, error) {
	q := url.Values{}
	if tag != "" {
		q.Set("tag", tag)
	}
	if alias != "" {
		q.Set("alias", alias)
	}
	if pollTimeout > 0 {
		secs := int(pollTimeout / time.Second)
		if secs == 0 {
			secs = 1
		}
		q.Set("timeout", strconv.Itoa(secs))
	}
	path := "/v1/machines/wait"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	req, err := http.NewRequestWithContext(ctx, "GET", a.Base+path, nil)
	if err != nil {
		return nil, err
	}
	if a.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.Token)
		if Version != "" {
			req.Header.Set(api.HeaderClientVersion, Version)
		}
	}
	hc := a.HC
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	if pollTimeout > 0 && hc.Timeout > 0 && hc.Timeout < pollTimeout+15*time.Second {
		c := *hc
		c.Timeout = pollTimeout + 15*time.Second
		hc = &c
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, netError(a.Base, err)
	}
	defer resp.Body.Close()
	limit := responseLimit("GET", path)
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: response larger than %d bytes", path, limit)
	}
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode/100 != 2 {
		he := &HTTPError{Status: resp.StatusCode}
		_ = json.Unmarshal(data, &he.Body)
		return nil, he
	}
	if a.OnTokenExpires != nil {
		if raw := resp.Header.Get(api.HeaderTokenExpires); raw != "" {
			if exp, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && exp > 0 {
				a.OnTokenExpires(exp)
			}
		}
	}
	if len(data) == 0 {
		return nil, nil
	}
	var r api.MachineWaitResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decode GET %s: %w", path, err)
	}
	return &r, nil
}

// JoinOptions configures ephemeral/worker enrollment via JoinWorker.
type JoinOptions struct {
	Server      string
	CACert      string
	Insecure    bool
	RawKey      string
	DeviceName  string
	Alias       string
	Tags        []string
	StateDir    string
	IdleTTL     time.Duration
	Exe         string
	NoDaemon    bool
	DaemonExtra []string
}

// JoinResult summarizes a completed JoinWorker enrollment.
type JoinResult struct {
	StateDir   string   `json:"state_dir"`
	DeviceID   string   `json:"device_id"`
	DeviceName string   `json:"device_name"`
	Alias      string   `json:"alias,omitempty"`
	Email      string   `json:"email"`
	Scope      string   `json:"scope"`
	Ephemeral  bool     `json:"ephemeral"`
	Tags       []string `json:"tags,omitempty"`
	SSHAddress string   `json:"ssh_address,omitempty"`
	SSHPort    int      `json:"ssh_port,omitempty"`
	DaemonPID  int      `json:"daemon_pid,omitempty"`
}

func sanitizePathPart(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	out := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	out = strings.Trim(out, "._-")
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

// DefaultWorkerStateDir returns "/tmp/hearth-<uid>-<jobOrPid>" (uses
// ERNIE_LOOP_TRAINING_JOB_ID / SLURM_JOB_ID if set, else pid/random suffix).
func DefaultWorkerStateDir() string {
	suffix := ""
	for _, env := range []string{"ERNIE_LOOP_TRAINING_JOB_ID", "SLURM_JOB_ID"} {
		if v := sanitizePathPart(os.Getenv(env)); v != "" {
			suffix = v
			break
		}
	}
	if suffix == "" {
		suffix = fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(crypto.RandomBytes(3)))
	}
	return filepath.Join(workerTempDir, fmt.Sprintf("hearth-%d-%s", os.Getuid(), suffix))
}

// ResolveWorkerStateDir resolves explicit stateDir, else $HEARTH_HOME (if it
// holds an ephemeral/worker config), else the path recorded in
// /tmp/hearth-worker-<uid>.latest.
func ResolveWorkerStateDir(stateDir string) (string, error) {
	if s := strings.TrimSpace(stateDir); s != "" {
		return filepath.Clean(s), nil
	}
	if h := strings.TrimSpace(os.Getenv("HEARTH_HOME")); h != "" {
		if cfg, err := readConfig(h); err == nil && (cfg.Ephemeral || cfg.IsWorker()) {
			return filepath.Clean(h), nil
		}
	}
	if b, err := os.ReadFile(workerLatestPath()); err == nil {
		if p := strings.TrimSpace(string(b)); p != "" {
			return filepath.Clean(p), nil
		}
	}
	return "", errors.New("no worker state directory found (pass --state-dir or set HEARTH_HOME)")
}

// JoinWorker executes fast, traceless enrollment for a worker or ephemeral
// machine without touching <workspace>/.hearth/hosts/.
func JoinWorker(opts JoinOptions) (*JoinResult, error) {
	server := strings.TrimRight(strings.TrimSpace(opts.Server), "/")
	if err := CheckServerURL(server, opts.Insecure); err != nil {
		return nil, err
	}
	keyID, secret, err := ParseEnrollKey(opts.RawKey)
	if err != nil {
		return nil, err
	}
	tags, err := normalizeTagList(opts.Tags)
	if err != nil {
		return nil, err
	}

	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		stateDir = DefaultWorkerStateDir()
	}
	stateDir = filepath.Clean(stateDir)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	if opts.CACert != "" {
		if err := InstallCA(stateDir, opts.CACert); err != nil {
			return nil, err
		}
	}
	if opts.Insecure {
		if err := setNetInsecure(stateDir, true); err != nil {
			return nil, err
		}
	}
	hc, err := HTTPClient(stateDir)
	if err != nil {
		return nil, err
	}

	deviceName := strings.TrimSpace(opts.DeviceName)
	if deviceName == "" {
		deviceName = hostname()
	}
	if deviceName == "" {
		deviceName = "worker"
	}
	alias := strings.TrimSpace(opts.Alias)
	idleTTLSecs := int(opts.IdleTTL / time.Second)
	if opts.IdleTTL > 0 && idleTTLSecs == 0 {
		idleTTLSecs = 1
	}

	factsMap := buildWorkerFactsMap(tags)
	machineMap := map[string]any{"facts": factsMap}
	healthMap := map[string]any{
		"status":     "starting",
		"client":     Version,
		"resources":  SampleResources(stateDir),
		"checked_at": time.Now().Unix(),
	}

	resp, err := NewAPI(server, "", hc).EnrollLogin(api.EnrollLoginRequest{
		ID:          keyID,
		Auth:        crypto.InstallAuth(secret),
		DeviceName:  deviceName,
		Alias:       alias,
		Tags:        tags,
		IdleTTLSecs: idleTTLSecs,
		Machine:     machineMap,
		Health:      healthMap,
	})
	if err != nil {
		return nil, err
	}

	scope := resp.Scope
	if scope == "" {
		scope = api.ScopeWorker
	}
	finalTags := mergeNormalizedTags(resp.Tags, tags)
	finalAlias := resp.Alias
	if finalAlias == "" {
		finalAlias = alias
	}
	finalIdleTTL := resp.IdleTTLSecs
	if finalIdleTTL == 0 {
		finalIdleTTL = idleTTLSecs
	}

	cfg := &Config{
		Server:      server,
		Email:       resp.Email,
		DeviceID:    resp.DeviceID,
		DeviceName:  deviceName,
		Token:       resp.Token,
		ExpiresAt:   resp.ExpiresAt,
		Scope:       scope,
		Ephemeral:   resp.Ephemeral,
		IdleTTLSecs: finalIdleTTL,
		Alias:       finalAlias,
		Tags:        finalTags,
	}

	if scope == api.ScopeFull && len(resp.EncVaultKeyInstall) > 0 {
		vk, err := crypto.UnwrapWithInstall(resp.EncVaultKeyInstall, crypto.InstallKey(secret))
		if err != nil {
			return nil, fmt.Errorf("enrollment key does not decrypt the vault: %w", err)
		}
		if err := saveVaultKey(stateDir, vk); err != nil {
			return nil, err
		}
	}
	if err := SaveConfig(stateDir, cfg); err != nil {
		return nil, err
	}

	if err := saveCachedAccountSSHKeys(stateDir, resp.SSHKeys); err != nil {
		return nil, err
	}

	e, err := NewEngine(stateDir)
	if err != nil {
		return nil, err
	}

	st, sshErr := e.EnsureSSHD()
	if sshErr != nil && e.Logf != nil {
		e.Logf("worker sshd setup skipped/failed: %v", sshErr)
	}
	if hbErr := e.WorkerHeartbeatReport(Version); hbErr != nil && e.Logf != nil {
		e.Logf("initial worker heartbeat failed: %v", hbErr)
	}

	_ = writeFileAtomic(workerLatestPath(), []byte(stateDir+"\n"), 0o600)

	daemonPID := 0
	if !opts.NoDaemon && opts.Exe != "" {
		pid, err := StartDaemon(stateDir, opts.Exe, opts.DaemonExtra...)
		if err != nil {
			return nil, err
		}
		daemonPID = pid
	}

	sshAddr, sshPort := st.Address, st.Port
	if sshAddr == "" {
		if ep := e.LocalWorkerSSHEndpoint(); ep != nil {
			sshAddr, sshPort = ep.Address, ep.Port
		}
	}

	return &JoinResult{
		StateDir:   stateDir,
		DeviceID:   cfg.DeviceID,
		DeviceName: cfg.DeviceName,
		Alias:      cfg.Alias,
		Email:      cfg.Email,
		Scope:      cfg.Scope,
		Ephemeral:  cfg.Ephemeral,
		Tags:       cfg.Tags,
		SSHAddress: sshAddr,
		SSHPort:    sshPort,
		DaemonPID:  daemonPID,
	}, nil
}

// LeaveWorker safely deregisters and cleans up a worker/ephemeral stateDir.
func LeaveWorker(stateDir string) error {
	dir, err := ResolveWorkerStateDir(stateDir)
	if err != nil {
		return err
	}
	dir = filepath.Clean(dir)
	absDir, _ := filepath.Abs(dir)
	defHome := filepath.Clean(DefaultHome())
	absDefHome, _ := filepath.Abs(defHome)

	if dir == "/" || dir == "." || dir == filepath.Clean(workerTempDir) {
		return fmt.Errorf("refusing to remove unsafe state directory %q", dir)
	}
	if dir == defHome || (absDir != "" && absDir == absDefHome) {
		return fmt.Errorf("refusing to remove default Hearth home %s", dir)
	}
	if WorkspaceOf(dir) != "" {
		return fmt.Errorf("refusing to remove workspace Hearth directory %s", dir)
	}
	if fileExists(filepath.Join(dir, hostMarker)) {
		return fmt.Errorf("refusing to remove host-claimed Hearth directory %s", dir)
	}

	cfg, err := LoadConfig(dir)
	if err != nil {
		return fmt.Errorf("refusing to remove %s: %w", dir, err)
	}
	if !cfg.Ephemeral && !cfg.IsWorker() {
		return fmt.Errorf("refusing to remove non-ephemeral full device directory %s (use `hearth logout` instead)", dir)
	}

	if pid := DaemonPID(dir); pid != 0 {
		if err := StopDaemon(dir, 10*time.Second); err != nil {
			if cur := DaemonPID(dir); cur > 0 {
				_ = syscall.Kill(cur, syscall.SIGKILL)
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
					if DaemonPID(dir) == 0 {
						break
					}
				}
			}
		}
	}

	var deregErr error
	if hc, err := HTTPClient(dir); err == nil {
		err = NewAPI(cfg.Server, cfg.Token, hc).SelfDeregister(true)
		if err != nil {
			st := StatusOf(err)
			if st != http.StatusUnauthorized && st != http.StatusNotFound && st != http.StatusGone {
				deregErr = err
			}
		}
	}

	_ = StopSSHD(dir)

	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if b, err := os.ReadFile(workerLatestPath()); err == nil {
		pointed := filepath.Clean(strings.TrimSpace(string(b)))
		absPointed, _ := filepath.Abs(pointed)
		if pointed == dir || (absDir != "" && absPointed == absDir) {
			_ = os.Remove(workerLatestPath())
		}
	}
	return deregErr
}

// SyncAccountSSHKeys pushes this full device's active SSHKeys() to
// PUT /v1/account/ssh-keys so worker devices can authorize them read-only.
func (e *Engine) SyncAccountSSHKeys() error {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return ErrWorkerScope
	}
	keys, err := e.SSHKeys()
	if err != nil {
		return err
	}
	return e.API.PutAccountSSHKeys(toAccountSSHKeys(keys))
}

// LocalWorkerSSHEndpoint returns the local sshd endpoint as
// *api.WorkerSSHEndpoint (or nil if sshd is not running).
func (e *Engine) LocalWorkerSSHEndpoint() *api.WorkerSSHEndpoint {
	var ep api.WorkerSSHEndpoint
	if err := loadJSON(workerEndpointPath(e.Home), &ep); err != nil {
		return nil
	}
	if ep.Address == "" || ep.Port <= 0 {
		return nil
	}
	if !SSHServerStatus(e.Home).Running {
		return nil
	}
	return &ep
}

// WorkerHeartbeatReport sends one lightweight heartbeat for a worker device.
func (e *Engine) WorkerHeartbeatReport(clientVersion string) error {
	ver := clientVersion
	if ver == "" {
		ver = Version
	}
	factsMap := buildWorkerFactsMap(e.Cfg.Tags)
	machine := map[string]any{"facts": factsMap}
	if ep := e.LocalWorkerSSHEndpoint(); ep != nil {
		machine["ssh"] = ep
	}
	sshH := sshHealth(e.Home)
	status := "ready"
	if sshH != nil && sshH.On && !sshH.Answers {
		status = "needs_setup"
	}
	health := map[string]any{
		"status":     status,
		"client":     ver,
		"ssh":        sshH,
		"resources":  SampleResources(e.Home),
		"checked_at": time.Now().Unix(),
	}
	_, err := e.API.HeartbeatReport(machine, health)
	return err
}

// WaitForMachine loops WaitMachinePoll (in <=25s poll chunks) until ctx expires
// or a matching online machine is returned, enriching Address/Port/User/HostKey
// from e.SSHEndpoints() if missing.
func (e *Engine) WaitForMachine(ctx context.Context, tag, alias string) (*api.MachineWaitResponse, error) {
	if t := strings.TrimSpace(tag); t != "" {
		if norm, err := NormalizeTag(t); err == nil {
			tag = norm
		} else {
			tag = t
		}
	} else {
		tag = ""
	}
	alias = strings.TrimSpace(alias)

	const maxChunk = 25 * time.Second
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pollTimeout := maxChunk
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			if rem <= 0 {
				return nil, context.DeadlineExceeded
			}
			if rem < pollTimeout {
				pollTimeout = rem
			}
		}
		resp, err := e.API.WaitMachinePoll(ctx, tag, alias, pollTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if resp != nil {
			e.enrichWaitResponse(resp)
			return resp, nil
		}
		// 204 No Content: pause briefly to avoid tight loops on instant 204s.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (e *Engine) enrichWaitResponse(resp *api.MachineWaitResponse) {
	if resp == nil {
		return
	}
	if resp.Alias == "" && resp.Device.Alias != "" {
		resp.Alias = resp.Device.Alias
	}
	if len(resp.Tags) == 0 {
		resp.Tags = DeviceTags(e.Home, resp.Device)
	}
	if resp.Address != "" && resp.Port > 0 && resp.User != "" && resp.HostKey != "" {
		return
	}
	if wep, ok := workerSSHEndpointFromMachine(resp.Device.Machine); ok {
		if resp.Address == "" {
			resp.Address = wep.Address
		}
		if len(resp.Addresses) == 0 && len(wep.Addresses) > 0 {
			resp.Addresses = wep.Addresses
		}
		if resp.Port == 0 {
			resp.Port = wep.Port
		}
		if resp.User == "" {
			resp.User = wep.User
		}
		if resp.HostKey == "" {
			resp.HostKey = wep.HostKey
		}
	}
	if resp.Address != "" && resp.Port > 0 && resp.User != "" && resp.HostKey != "" {
		return
	}
	eps, err := e.SSHEndpoints()
	if err != nil {
		return
	}
	for _, ep := range eps {
		if ep.DeviceID != resp.Device.ID {
			continue
		}
		if resp.Address == "" {
			resp.Address = ep.Address
		}
		if len(resp.Addresses) == 0 && len(ep.Addresses) > 0 {
			resp.Addresses = ep.Addresses
		}
		if resp.Port == 0 {
			resp.Port = ep.Port
		}
		if resp.User == "" {
			resp.User = ep.User
		}
		if resp.HostKey == "" {
			resp.HostKey = ep.HostKey
		}
		break
	}
}

func toAccountSSHKeys(keys []SSHKey) []api.AccountSSHKey {
	out := make([]api.AccountSSHKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, api.AccountSSHKey{
			ID:       k.ID,
			Name:     k.Name,
			Key:      k.Key,
			Device:   k.Device,
			DeviceID: k.DeviceID,
			Added:    k.Added,
		})
	}
	return out
}

func fromAccountSSHKeys(keys []api.AccountSSHKey) []SSHKey {
	var out []SSHKey
	for _, k := range keys {
		if k.Key == "" {
			continue
		}
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k.Key)); err != nil {
			continue
		}
		out = append(out, SSHKey{
			ID:       k.ID,
			Name:     k.Name,
			Key:      k.Key,
			Added:    k.Added,
			Device:   k.Device,
			DeviceID: k.DeviceID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func saveCachedAccountSSHKeys(home string, keys []api.AccountSSHKey) error {
	if keys == nil {
		keys = []api.AccountSSHKey{}
	}
	if err := os.MkdirAll(sshDir(home), 0o700); err != nil {
		return err
	}
	return saveJSON(accountSSHKeysCachePath(home), keys)
}

func loadCachedAccountSSHKeys(home string) ([]api.AccountSSHKey, error) {
	b, err := os.ReadFile(accountSSHKeysCachePath(home))
	if err != nil {
		return nil, err
	}
	var keys []api.AccountSSHKey
	if err := json.Unmarshal(b, &keys); err == nil {
		return keys, nil
	}
	var payload api.AccountSSHKeysPayload
	if err := json.Unmarshal(b, &payload); err != nil {
		return nil, err
	}
	return payload.Keys, nil
}

func (e *Engine) workerAuthorizedKeys() ([]SSHKey, error) {
	ak, err := e.API.GetAccountSSHKeys()
	if err == nil {
		_ = saveCachedAccountSSHKeys(e.Home, ak)
		return fromAccountSSHKeys(ak), nil
	}
	cached, cacheErr := loadCachedAccountSSHKeys(e.Home)
	if cacheErr == nil {
		return fromAccountSSHKeys(cached), nil
	}
	return nil, err
}

func workerSSHEndpointFromMachine(m map[string]any) (api.WorkerSSHEndpoint, bool) {
	if m == nil {
		return api.WorkerSSHEndpoint{}, false
	}
	raw, ok := m["ssh"]
	if !ok || raw == nil {
		return api.WorkerSSHEndpoint{}, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return api.WorkerSSHEndpoint{}, false
	}
	var wep api.WorkerSSHEndpoint
	if err := json.Unmarshal(b, &wep); err != nil {
		return api.WorkerSSHEndpoint{}, false
	}
	if wep.Address == "" || wep.Port <= 0 {
		return api.WorkerSSHEndpoint{}, false
	}
	return wep, true
}

func mergeNormalizedTags(groups ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range groups {
		for _, raw := range g {
			for _, part := range strings.Split(raw, ",") {
				if t, err := NormalizeTag(part); err == nil && !seen[t] {
					seen[t] = true
					out = append(out, t)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func buildWorkerFactsMap(tags []string) map[string]any {
	f := Facts()
	f.Labels = mergeNormalizedTags(f.Labels, tags)
	var m map[string]any
	if b, err := json.Marshal(f); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if m == nil {
		m = map[string]any{}
	}
	if len(f.Labels) > 0 {
		m["labels"] = f.Labels
	}
	return m
}
