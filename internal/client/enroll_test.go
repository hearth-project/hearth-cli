package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

func isolateWorkerTmp(t *testing.T) string {
	t.Helper()
	prev := workerTempDir
	dir := t.TempDir()
	workerTempDir = dir
	t.Cleanup(func() { workerTempDir = prev })
	return dir
}

func TestEnrollKeyFormatParse(t *testing.T) {
	id := "0123456789abcdef"
	secret := crypto.RandomBytes(crypto.KeySize)
	raw := FormatEnrollKey(id, secret)

	if !strings.HasPrefix(raw, api.EnrollKeyPrefix+id+".") {
		t.Fatalf("unexpected format: %q", raw)
	}
	gotID, gotSecret, err := ParseEnrollKey("  " + raw + "\n")
	if err != nil {
		t.Fatalf("ParseEnrollKey valid: %v", err)
	}
	if gotID != id || !bytes.Equal(gotSecret, secret) {
		t.Fatalf("round-trip mismatch: id=%q secret_eq=%v", gotID, bytes.Equal(gotSecret, secret))
	}

	bad := []string{
		"",
		"0123456789abcdef." + base64.RawURLEncoding.EncodeToString(secret),
		"foo_0123456789abcdef." + base64.RawURLEncoding.EncodeToString(secret),
		"hek_0123456789abcdef",
		"hek_0123456789abcde." + base64.RawURLEncoding.EncodeToString(secret),
		"hek_0123456789abcdef0." + base64.RawURLEncoding.EncodeToString(secret),
		"hek_0123456789ABCDEF." + base64.RawURLEncoding.EncodeToString(secret),
		"hek_zzzzzzzzzzzzzzzz." + base64.RawURLEncoding.EncodeToString(secret),
		"hek_0123456789abcdef." + base64.URLEncoding.EncodeToString(secret), // padded
		"hek_0123456789abcdef." + base64.RawURLEncoding.EncodeToString(secret[:16]),
		"hek_0123456789abcdef.!!!notbase64!!!",
	}
	for _, in := range bad {
		if _, _, err := ParseEnrollKey(in); err == nil {
			t.Errorf("ParseEnrollKey(%q) succeeded, want error", in)
		}
	}
}

func TestWorkerEngineVaultless(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	home := t.TempDir()
	cfg := &Config{
		Server:     "http://127.0.0.1:9999",
		Email:      "worker@example.com",
		DeviceID:   "dev-worker-1",
		DeviceName: "gpu-worker-1",
		Token:      "tok-worker",
		Scope:      api.ScopeWorker,
		Ephemeral:  true,
		Tags:       []string{"gpu:rtx4090", "job:123"},
	}
	if err := SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(home, "vault.key")) {
		t.Fatal("vault.key must not exist on worker home")
	}

	e, err := NewEngine(home)
	if err != nil {
		t.Fatalf("NewEngine on worker home failed: %v", err)
	}
	if e.Vault != nil {
		t.Fatal("expected e.Vault == nil on worker device")
	}
	if !e.Cfg.IsWorker() {
		t.Fatal("expected e.Cfg.IsWorker() == true")
	}

	checkWorkerErr := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrWorkerScope) {
			t.Errorf("%s: got %v, want ErrWorkerScope", name, err)
		}
	}
	_, err = e.Secrets()
	checkWorkerErr("Secrets", err)
	checkWorkerErr("SetSecret", e.SetSecret(Secret{Name: "FOO", Value: []byte("bar")}))
	_, err = e.Secret("FOO")
	checkWorkerErr("Secret", err)
	checkWorkerErr("DeleteSecret", e.DeleteSecret("FOO"))
	_, err = e.ListSecretMetadata()
	checkWorkerErr("ListSecretMetadata", err)
	_, err = e.RestoreSecretFiles(false)
	checkWorkerErr("RestoreSecretFiles", err)
	_, err = e.SecretEnv()
	checkWorkerErr("SecretEnv", err)
	checkWorkerErr("ChangePassword", e.ChangePassword([]byte("oldpass123"), []byte("newpass123")))
	_, err = e.RotateRecoveryKey([]byte("oldpass123"))
	checkWorkerErr("RotateRecoveryKey", err)
	_, err = e.MakeInstallCommand()
	checkWorkerErr("MakeInstallCommand", err)
	checkWorkerErr("SyncAccountSSHKeys", e.SyncAccountSSHKeys())
	_, err = e.IssueEnrollKey(IssueEnrollKeyOptions{Name: "nested"})
	checkWorkerErr("IssueEnrollKey", err)
	_, err = LoadVault(home)
	checkWorkerErr("LoadVault", err)
}

func TestSaveConfigEphemeralNoHostMarker(t *testing.T) {
	isolateAgentHomes(t)
	ws1 := t.TempDir()
	h1, err := InitWorkspace(ws1)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(h1, &Config{
		Server:    "http://127.0.0.1:8080",
		Email:     "a@example.com",
		DeviceID:  "d1",
		Token:     "t1",
		Ephemeral: true,
	}); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(h1, hostMarker)) {
		t.Fatal("ephemeral SaveConfig must not write host marker")
	}

	ws2 := t.TempDir()
	h2, err := InitWorkspace(ws2)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(h2, &Config{
		Server:   "http://127.0.0.1:8080",
		Email:    "a@example.com",
		DeviceID: "d2",
		Token:    "t2",
		Scope:    api.ScopeWorker,
	}); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(h2, hostMarker)) {
		t.Fatal("worker SaveConfig must not write host marker")
	}

	// Persistent full workspace login still writes host marker.
	ws3 := t.TempDir()
	h3, err := InitWorkspace(ws3)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(h3, &Config{
		Server:   "http://127.0.0.1:8080",
		Email:    "a@example.com",
		DeviceID: "d3",
		Token:    "t3",
	}); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(h3, hostMarker)) {
		t.Fatal("persistent full SaveConfig should write host marker")
	}
}

func TestLeaveWorkerSafetyGuardsAndCleanup(t *testing.T) {
	isolateAgentHomes(t)
	isolateWorkerTmp(t)
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")

	// 1. Refuse DefaultHome (~/.hearth) even if config is ephemeral.
	defHome := DefaultHome()
	if err := os.MkdirAll(defHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(defHome, &Config{Server: "http://127.0.0.1:1", DeviceID: "def", Token: "t", Ephemeral: true, Scope: api.ScopeWorker}); err != nil {
		t.Fatal(err)
	}
	if err := LeaveWorker(defHome); err == nil {
		t.Fatal("LeaveWorker must refuse DefaultHome")
	}
	if !fileExists(filepath.Join(defHome, "config.json")) {
		t.Fatal("DefaultHome config was unexpectedly removed")
	}

	// 2. Refuse workspace .hearth directory.
	ws := t.TempDir()
	wsHome, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(wsHome, &Config{Server: "http://127.0.0.1:1", DeviceID: "ws", Token: "t", Ephemeral: true, Scope: api.ScopeWorker}); err != nil {
		t.Fatal(err)
	}
	if err := LeaveWorker(wsHome); err == nil {
		t.Fatal("LeaveWorker must refuse workspace .hearth directory")
	}
	if !fileExists(filepath.Join(wsHome, "config.json")) {
		t.Fatal("workspace config was unexpectedly removed")
	}

	// 3. Refuse directory with host marker file.
	hostDir := t.TempDir()
	if err := SaveConfig(hostDir, &Config{Server: "http://127.0.0.1:1", DeviceID: "hm", Token: "t", Ephemeral: true, Scope: api.ScopeWorker}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, hostMarker), []byte("myhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LeaveWorker(hostDir); err == nil {
		t.Fatal("LeaveWorker must refuse directory containing host marker")
	}

	// 4. Refuse non-ephemeral full device directory.
	fullDir := t.TempDir()
	if err := SaveConfig(fullDir, &Config{Server: "http://127.0.0.1:1", DeviceID: "full", Token: "t", Scope: api.ScopeFull}); err != nil {
		t.Fatal(err)
	}
	if err := LeaveWorker(fullDir); err == nil {
		t.Fatal("LeaveWorker must refuse non-ephemeral full device directory")
	}
	if !fileExists(filepath.Join(fullDir, "config.json")) {
		t.Fatal("non-ephemeral full dir was unexpectedly removed")
	}

	// 5. Refuse empty dir without config.json.
	emptyDir := t.TempDir()
	if err := LeaveWorker(emptyDir); err == nil {
		t.Fatal("LeaveWorker must refuse directory without config.json")
	}

	// 6. Valid ephemeral worker leave: calls SelfDeregister(true), removes dir, clears .latest.
	var sawDereg atomic.Bool
	var sawEphemeralOnly string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" && r.URL.Path == "/v1/devices/self" {
			sawDereg.Store(true)
			sawEphemeralOnly = r.URL.Query().Get("ephemeral_only")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	wDir := filepath.Join(workerTempDir, "hearth-test-leave")
	if err := os.MkdirAll(wDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(wDir, &Config{
		Server:    srv.URL,
		Email:     "u@example.com",
		DeviceID:  "w1",
		Token:     "wtok",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(workerLatestPath(), []byte(wDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := LeaveWorker(""); err != nil {
		t.Fatalf("LeaveWorker via .latest failed: %v", err)
	}
	if !sawDereg.Load() || sawEphemeralOnly != "1" {
		t.Fatalf("SelfDeregister called=%v ephemeral_only=%q", sawDereg.Load(), sawEphemeralOnly)
	}
	if _, err := os.Stat(wDir); !os.IsNotExist(err) {
		t.Fatalf("worker state dir still exists: %v", err)
	}
	if fileExists(workerLatestPath()) {
		t.Fatal("workerLatestPath was not cleared")
	}

	// 7. Already GC'd (410 Gone) is ignored cleanly.
	srv410 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		_ = json.NewEncoder(w).Encode(api.Error{Error: api.DeviceRemoved})
	}))
	defer srv410.Close()
	wDir2 := filepath.Join(workerTempDir, "hearth-test-leave-410")
	_ = os.MkdirAll(wDir2, 0o700)
	_ = SaveConfig(wDir2, &Config{
		Server: srv410.URL, Email: "u@example.com", DeviceID: "w2", Token: "wtok2",
		Scope: api.ScopeWorker, Ephemeral: true,
	})
	if err := LeaveWorker(wDir2); err != nil {
		t.Fatalf("LeaveWorker on 410 should succeed: %v", err)
	}
	if _, err := os.Stat(wDir2); !os.IsNotExist(err) {
		t.Fatal("wDir2 still exists")
	}
}

func TestSSHEndpointsMergesWorkerAndSecrets(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	isolateAgentHomes(t)

	vaultKey := crypto.NewVaultKey()
	vault, err := crypto.OpenVault(vaultKey)
	if err != nil {
		t.Fatal(err)
	}

	fullEP := SSHEndpoint{
		DeviceID: "dev-full",
		Name:     "macbook",
		Address:  "10.0.0.10",
		Port:     22,
		User:     "alice",
		HostKey:  "ssh-ed25519 AAAAfull",
		Updated:  1000,
	}
	fullEPJSON, _ := json.Marshal(fullEP)
	secPayload, _ := json.Marshal(Secret{Name: sshHostPrefix + "dev-full", Value: fullEPJSON, UpdatedAt: 1000})
	secID := vault.SecretID(sshHostPrefix + "dev-full")
	secCT, err := vault.SealSecret(secID, secPayload)
	if err != nil {
		t.Fatal(err)
	}

	var workerPresent atomic.Bool
	workerPresent.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/secrets":
			_ = json.NewEncoder(w).Encode([]api.Secret{{ID: secID, Ciphertext: secCT, UpdatedAt: 1000}})
		case "/v1/devices":
			devs := []api.Device{
				{ID: "dev-full", Name: "macbook", Status: "active", Online: true},
				{
					ID: "dev-revoked", Name: "old-worker", Status: "revoked", Online: false,
					Machine: map[string]any{"ssh": api.WorkerSSHEndpoint{Address: "10.0.0.99", Port: 8022, User: "root"}},
				},
			}
			if workerPresent.Load() {
				devs = append(devs, api.Device{
					ID:        "dev-worker",
					Name:      "gpu-node-7",
					Alias:     "train-0",
					Status:    "active",
					Online:    true,
					Scope:     api.ScopeWorker,
					Ephemeral: true,
					Machine: map[string]any{
						"ssh": api.WorkerSSHEndpoint{
							Address:   "10.0.1.7",
							Addresses: []string{"10.0.1.7", "10.0.2.7"},
							Port:      8022,
							User:      "root",
							HostKey:   "ssh-ed25519 AAAAworker",
							Updated:   2000,
						},
					},
				})
			}
			_ = json.NewEncoder(w).Encode(devs)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	if err := saveVaultKey(home, vaultKey); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(home, &Config{Server: srv.URL, Email: "a@example.com", DeviceID: "dev-full", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(home)
	if err != nil {
		t.Fatal(err)
	}

	eps, err := e.SSHEndpoints()
	if err != nil {
		t.Fatalf("SSHEndpoints: %v", err)
	}
	if len(eps) != 2 {
		t.Fatalf("got %d endpoints, want 2: %+v", len(eps), eps)
	}
	byID := map[string]SSHEndpoint{}
	for _, ep := range eps {
		byID[ep.DeviceID] = ep
	}
	if _, ok := byID["dev-full"]; !ok {
		t.Fatal("missing full device endpoint")
	}
	wep, ok := byID["dev-worker"]
	if !ok {
		t.Fatal("missing worker device endpoint")
	}
	if wep.Name != "gpu-node-7" || wep.Address != "10.0.1.7" || wep.Port != 8022 || wep.User != "root" || wep.HostKey != "ssh-ed25519 AAAAworker" || !wep.Online {
		t.Fatalf("unexpected worker endpoint: %+v", wep)
	}
	if len(wep.Addresses) != 2 {
		t.Fatalf("expected 2 addresses on worker endpoint, got %v", wep.Addresses)
	}

	// Simulate worker leaving / GC'd: disappears from /v1/devices -> dropped from SSHEndpoints.
	workerPresent.Store(false)
	eps2, err := e.SSHEndpoints()
	if err != nil {
		t.Fatal(err)
	}
	if len(eps2) != 1 || eps2[0].DeviceID != "dev-full" {
		t.Fatalf("expected only dev-full after worker gone, got %+v", eps2)
	}

	// Worker-scoped engine (no Vault) can still call SSHEndpoints without calling /v1/secrets.
	workerPresent.Store(true)
	wHome := t.TempDir()
	_ = SaveConfig(wHome, &Config{Server: srv.URL, Email: "a@example.com", DeviceID: "dev-worker", Token: "wtok", Scope: api.ScopeWorker})
	we, err := NewEngine(wHome)
	if err != nil {
		t.Fatal(err)
	}
	weps, err := we.SSHEndpoints()
	if err != nil {
		t.Fatalf("worker SSHEndpoints: %v", err)
	}
	if len(weps) != 1 || weps[0].DeviceID != "dev-worker" {
		t.Fatalf("worker SSHEndpoints = %+v", weps)
	}
}

func TestIssueEnrollKeyAndJoinWorker(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	isolateAgentHomes(t)
	isolateWorkerTmp(t)

	vaultKey := crypto.NewVaultKey()
	vault, err := crypto.OpenVault(vaultKey)
	if err != nil {
		t.Fatal(err)
	}

	pubKeyLine := testKeyLine(t, "laptop")
	sshKeySecretVal, _ := json.Marshal(SSHKey{ID: "dev-full", Name: "laptop", Key: pubKeyLine, Device: true, DeviceID: "dev-full", Added: 100})
	sshKeyPayload, _ := json.Marshal(Secret{Name: sshKeyPrefix + "dev-full", Value: sshKeySecretVal, UpdatedAt: 100})
	sshKeyID := vault.SecretID(sshKeyPrefix + "dev-full")
	sshKeyCT, _ := vault.SealSecret(sshKeyID, sshKeyPayload)

	var lastCreateReq api.CreateEnrollKeyRequest
	var lastEnrollReq api.EnrollLoginRequest
	var sawHeartbeat atomic.Bool
	var lastHB api.DeviceHeartbeat
	var syncedKeys []api.AccountSSHKey
	var storedKeys []api.EnrollKey

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/secrets":
			_ = json.NewEncoder(w).Encode([]api.Secret{{ID: sshKeyID, Ciphertext: sshKeyCT, UpdatedAt: 100}})
		case r.Method == "GET" && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode([]api.Device{{ID: "dev-full", Name: "laptop", Status: "active", Online: true}})
		case r.Method == "PUT" && r.URL.Path == "/v1/account/ssh-keys":
			var p api.AccountSSHKeysPayload
			_ = json.NewDecoder(r.Body).Decode(&p)
			syncedKeys = p.Keys
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "GET" && r.URL.Path == "/v1/account/ssh-keys":
			_ = json.NewEncoder(w).Encode(api.AccountSSHKeysPayload{Keys: syncedKeys})
		case r.Method == "POST" && r.URL.Path == "/v1/enroll-keys":
			_ = json.NewDecoder(r.Body).Decode(&lastCreateReq)
			ek := api.EnrollKey{
				ID:          lastCreateReq.ID,
				Name:        lastCreateReq.Name,
				Scope:       lastCreateReq.Scope,
				Ephemeral:   lastCreateReq.Ephemeral,
				IdleTTLSecs: lastCreateReq.IdleTTLSecs,
				Tags:        lastCreateReq.Tags,
				MaxUses:     lastCreateReq.MaxUses,
				CreatedAt:   time.Now().Unix(),
			}
			storedKeys = append(storedKeys, ek)
			syncedKeys = lastCreateReq.SSHKeys
			_ = json.NewEncoder(w).Encode(api.CreateEnrollKeyResponse{EnrollKey: ek, Email: "dev@example.com"})
		case r.Method == "GET" && r.URL.Path == "/v1/enroll-keys":
			_ = json.NewEncoder(w).Encode(storedKeys)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1/enroll-keys/"):
			ref := strings.TrimPrefix(r.URL.Path, "/v1/enroll-keys/")
			rev := 0
			if r.URL.Query().Get("revoke_devices") == "1" {
				rev = 2
			}
			_ = json.NewEncoder(w).Encode(api.RevokeEnrollKeyResponse{ID: ref, DevicesRevoked: rev})
		case r.Method == "POST" && r.URL.Path == "/v1/auth/enroll":
			_ = json.NewDecoder(r.Body).Decode(&lastEnrollReq)
			gotHash := sha256.Sum256(lastEnrollReq.Auth)
			if !bytes.Equal(gotHash[:], lastCreateReq.AuthHash) {
				http.Error(w, "bad auth", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(api.EnrollLoginResponse{
				Token:              "worker-bearer-token",
				DeviceID:           "dev-worker-99",
				Email:              "dev@example.com",
				Scope:              lastCreateReq.Scope,
				Ephemeral:          lastCreateReq.Ephemeral,
				IdleTTLSecs:        lastCreateReq.IdleTTLSecs,
				Alias:              lastEnrollReq.Alias,
				Tags:               append(append([]string(nil), lastCreateReq.Tags...), lastEnrollReq.Tags...),
				ExpiresAt:          time.Now().Add(24 * time.Hour).Unix(),
				EncVaultKeyInstall: lastCreateReq.EncVaultKey,
				SSHKeys:            lastCreateReq.SSHKeys,
			})
		case r.Method == "POST" && r.URL.Path == "/v1/devices/self/heartbeat":
			sawHeartbeat.Store(true)
			_ = json.NewDecoder(r.Body).Decode(&lastHB)
			_ = json.NewEncoder(w).Encode(api.HeartbeatResponse{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Full device issues a worker enrollment key.
	fullHome := t.TempDir()
	_ = saveVaultKey(fullHome, vaultKey)
	_ = SaveConfig(fullHome, &Config{Server: srv.URL, Email: "dev@example.com", DeviceID: "dev-full", Token: "full-tok"})
	fe, err := NewEngine(fullHome)
	if err != nil {
		t.Fatal(err)
	}

	issued, err := fe.IssueEnrollKey(IssueEnrollKeyOptions{
		Name:      "train-pool",
		Ephemeral: true,
		TTL:       2 * time.Hour,
		IdleTTL:   15 * time.Minute,
		MaxUses:   10,
		Tags:      []string{"cluster:a", "gpu:rtx4090"},
	})
	if err != nil {
		t.Fatalf("IssueEnrollKey(worker): %v", err)
	}
	if lastCreateReq.Scope != api.ScopeWorker {
		t.Fatalf("default scope = %q, want worker", lastCreateReq.Scope)
	}
	if len(lastCreateReq.EncVaultKey) != 0 {
		t.Fatal("worker enroll key must NOT include EncVaultKey")
	}
	if len(lastCreateReq.SSHKeys) != 1 || lastCreateReq.SSHKeys[0].Key != pubKeyLine {
		t.Fatalf("expected active SSH keys sent with CreateEnrollKey, got %+v", lastCreateReq.SSHKeys)
	}
	if _, _, err := ParseEnrollKey(issued.RawKey); err != nil {
		t.Fatalf("issued RawKey invalid: %v", err)
	}

	// List & Revoke API methods.
	listed, err := fe.API.ListEnrollKeys()
	if err != nil || len(listed) != 1 || listed[0].ID != issued.ID {
		t.Fatalf("ListEnrollKeys = %+v, %v", listed, err)
	}
	revResp, err := fe.API.RevokeEnrollKey(issued.ID, true)
	if err != nil || revResp.ID != issued.ID || revResp.DevicesRevoked != 2 {
		t.Fatalf("RevokeEnrollKey = %+v, %v", revResp, err)
	}

	// SyncAccountSSHKeys pushes active keys to PUT /v1/account/ssh-keys.
	syncedKeys = nil
	if err := fe.SyncAccountSSHKeys(); err != nil {
		t.Fatalf("SyncAccountSSHKeys: %v", err)
	}
	if len(syncedKeys) != 1 || syncedKeys[0].Key != pubKeyLine {
		t.Fatalf("SyncAccountSSHKeys pushed %+v", syncedKeys)
	}

	// JoinWorker with the worker enroll key (NoDaemon: true, SSH disabled in state to keep test hermetic).
	wState := filepath.Join(workerTempDir, "worker-state-1")
	_ = os.MkdirAll(sshDir(wState), 0o700)
	_ = saveSSHState(wState, sshState{Disabled: true})

	joinRes, err := JoinWorker(JoinOptions{
		Server:     srv.URL,
		RawKey:     issued.RawKey,
		DeviceName: "worker-box-01",
		Alias:      "w01",
		Tags:       []string{"job:42"},
		StateDir:   wState,
		NoDaemon:   true,
	})
	if err != nil {
		t.Fatalf("JoinWorker: %v", err)
	}
	if joinRes.DeviceID != "dev-worker-99" || joinRes.Scope != api.ScopeWorker || !joinRes.Ephemeral || joinRes.Alias != "w01" {
		t.Fatalf("unexpected JoinResult: %+v", joinRes)
	}
	if fileExists(filepath.Join(wState, "vault.key")) {
		t.Fatal("worker JoinWorker must never create vault.key")
	}
	if fileExists(filepath.Join(wState, hostMarker)) {
		t.Fatal("worker JoinWorker must never create host marker")
	}
	cached, err := loadCachedAccountSSHKeys(wState)
	if err != nil || len(cached) != 1 || cached[0].Key != pubKeyLine {
		t.Fatalf("cached account_keys.json = %+v, %v", cached, err)
	}
	if !sawHeartbeat.Load() {
		t.Fatal("expected initial WorkerHeartbeatReport")
	}
	if facts, ok := lastHB.Machine["facts"].(map[string]any); !ok || facts["labels"] == nil {
		t.Fatalf("expected facts.labels in heartbeat, got %+v", lastHB.Machine)
	}
	for _, wantTag := range []string{"cluster:a", "gpu:rtx4090", "job:42"} {
		if !slices.Contains(joinRes.Tags, wantTag) {
			t.Errorf("missing merged tag %q in %v", wantTag, joinRes.Tags)
		}
	}

	// ResolveWorkerStateDir finds .latest when stateDir is empty and HEARTH_HOME is a persistent full home.
	t.Setenv("HEARTH_HOME", fullHome)
	resolved, err := ResolveWorkerStateDir("")
	if err != nil || resolved != filepath.Clean(wState) {
		t.Fatalf("ResolveWorkerStateDir = %q, %v; want %q", resolved, err, wState)
	}
	// When HEARTH_HOME is an ephemeral/worker dir, ResolveWorkerStateDir prefers it over .latest.
	t.Setenv("HEARTH_HOME", wState)
	if r2, err := ResolveWorkerStateDir(""); err != nil || r2 != filepath.Clean(wState) {
		t.Fatalf("ResolveWorkerStateDir(HEARTH_HOME) = %q, %v", r2, err)
	}

	// Full-scope enrollment key wraps vault key and JoinWorker unwraps it.
	issuedFull, err := fe.IssueEnrollKey(IssueEnrollKeyOptions{
		Name:  "full-key",
		Scope: api.ScopeFull,
	})
	if err != nil {
		t.Fatalf("IssueEnrollKey(full): %v", err)
	}
	if len(lastCreateReq.EncVaultKey) == 0 {
		t.Fatal("full enroll key must include EncVaultKey")
	}
	fullJoinState := filepath.Join(workerTempDir, "full-state-1")
	_ = os.MkdirAll(sshDir(fullJoinState), 0o700)
	_ = saveSSHState(fullJoinState, sshState{Disabled: true})
	if _, err := JoinWorker(JoinOptions{
		Server:   srv.URL,
		RawKey:   issuedFull.RawKey,
		StateDir: fullJoinState,
		NoDaemon: true,
	}); err != nil {
		t.Fatalf("JoinWorker(full): %v", err)
	}
	gotVault, err := LoadVault(fullJoinState)
	if err != nil {
		t.Fatalf("LoadVault after full join: %v", err)
	}
	if !bytes.Equal(gotVault.Key(), vaultKey) {
		t.Fatal("unwrapped vault key does not match issuer vault key")
	}
}

func TestDefaultWorkerStateDir(t *testing.T) {
	tmp := isolateWorkerTmp(t)
	uid := os.Getuid()

	t.Setenv("ERNIE_LOOP_TRAINING_JOB_ID", "job-9876")
	t.Setenv("SLURM_JOB_ID", "slurm-111")
	got := DefaultWorkerStateDir()
	want := filepath.Join(tmp, fmt.Sprintf("hearth-%d-job-9876", uid))
	if got != want {
		t.Fatalf("ERNIE_LOOP_TRAINING_JOB_ID: got %q, want %q", got, want)
	}

	t.Setenv("ERNIE_LOOP_TRAINING_JOB_ID", "")
	got = DefaultWorkerStateDir()
	want = filepath.Join(tmp, fmt.Sprintf("hearth-%d-slurm-111", uid))
	if got != want {
		t.Fatalf("SLURM_JOB_ID: got %q, want %q", got, want)
	}

	t.Setenv("SLURM_JOB_ID", "")
	a := DefaultWorkerStateDir()
	b := DefaultWorkerStateDir()
	prefix := filepath.Join(tmp, fmt.Sprintf("hearth-%d-%d-", uid, os.Getpid()))
	if !strings.HasPrefix(a, prefix) || a == b {
		t.Fatalf("pid/random fallback: a=%q b=%q prefix=%q", a, b, prefix)
	}
}

func TestWaitForMachineAndPoll(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	isolateAgentHomes(t)

	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/machines/wait":
			if r.URL.Query().Get("tag") != "gpu:rtx4090" {
				t.Errorf("unexpected tag query: %q", r.URL.Query().Get("tag"))
			}
			n := polls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(api.MachineWaitResponse{
				Device: api.Device{
					ID:     "dev-w1",
					Name:   "node-1",
					Alias:  "train-1",
					Status: "active",
					Online: true,
				},
			})
		case "/v1/devices":
			_ = json.NewEncoder(w).Encode([]api.Device{
				{
					ID:     "dev-w1",
					Name:   "node-1",
					Alias:  "train-1",
					Status: "active",
					Online: true,
					Machine: map[string]any{
						"facts": map[string]any{"labels": []string{"gpu:rtx4090"}},
						"ssh": api.WorkerSSHEndpoint{
							Address: "10.9.8.7",
							Port:    8022,
							User:    "root",
							HostKey: "ssh-ed25519 AAAAwait",
							Updated: 500,
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	_ = SaveConfig(home, &Config{Server: srv.URL, Email: "a@example.com", DeviceID: "dev-self", Token: "tok", Scope: api.ScopeWorker})
	e, err := NewEngine(home)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := e.WaitForMachine(ctx, "GPU:RTX4090", "")
	if err != nil {
		t.Fatalf("WaitForMachine: %v", err)
	}
	if polls.Load() != 2 {
		t.Fatalf("polls = %d, want 2", polls.Load())
	}
	if got.Address != "10.9.8.7" || got.Port != 8022 || got.User != "root" || got.HostKey != "ssh-ed25519 AAAAwait" || got.Alias != "train-1" {
		t.Fatalf("unexpected enriched MachineWaitResponse: %+v", got)
	}
}

func TestLocalWorkerSSHEndpointAndFallbackKeys(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	isolateAgentHomes(t)

	// Start a dummy TCP listener to simulate a running sshd.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	home := t.TempDir()
	_ = SaveConfig(home, &Config{Server: srv.URL, Email: "a@example.com", DeviceID: "dev-w", Token: "tok", Scope: api.ScopeWorker, Ephemeral: true})

	pubLine := testKeyLine(t, "cached-key")
	if err := saveCachedAccountSSHKeys(home, []api.AccountSSHKey{{ID: "k1", Name: "cached", Key: pubLine}}); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(home)
	if err != nil {
		t.Fatal(err)
	}

	// Fallback to cached account_keys.json when GET /v1/account/ssh-keys fails.
	keys, err := e.workerAuthorizedKeys()
	if err != nil || len(keys) != 1 || keys[0].Key != pubLine {
		t.Fatalf("workerAuthorizedKeys fallback = %+v, %v", keys, err)
	}

	// Before worker_endpoint.json exists, LocalWorkerSSHEndpoint is nil.
	if ep := e.LocalWorkerSSHEndpoint(); ep != nil {
		t.Fatalf("expected nil endpoint, got %+v", ep)
	}

	// Write worker_endpoint.json + running sshState.
	_ = saveSSHState(home, sshState{Address: "127.0.0.1", Port: port, External: true, HostKey: "ssh-ed25519 AAAAlocal"})
	_ = saveJSON(workerEndpointPath(home), api.WorkerSSHEndpoint{
		Address: "127.0.0.1", Port: port, User: "root", HostKey: "ssh-ed25519 AAAAlocal", Updated: 123,
	})
	ep := e.LocalWorkerSSHEndpoint()
	if ep == nil || ep.Address != "127.0.0.1" || ep.Port != port {
		t.Fatalf("LocalWorkerSSHEndpoint = %+v", ep)
	}

	// StopSSHD removes worker_endpoint.json and clears endpoint.
	if err := StopSSHD(home); err != nil {
		t.Fatalf("StopSSHD: %v", err)
	}
	if ep := e.LocalWorkerSSHEndpoint(); ep != nil {
		t.Fatalf("expected nil endpoint after StopSSHD, got %+v", ep)
	}
	if fileExists(workerEndpointPath(home)) {
		t.Fatal("worker_endpoint.json still exists after StopSSHD")
	}
}

func TestNetInsecurePreservedAcrossRememberProxy(t *testing.T) {
	home := t.TempDir()
	if err := setNetInsecure(home, true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("https_proxy", "http://proxy:8080")
	RememberProxy(home)

	var st netState
	if err := loadJSON(netStatePath(home), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Insecure || st.HTTPSProxy != "http://proxy:8080" {
		t.Fatalf("netState = %+v", st)
	}
	hc, err := HTTPClient(home)
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := hc.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("HTTPClient did not enable InsecureSkipVerify from net.json")
	}
}

func TestEnrollEndToEndWithRealServer(t *testing.T) {
	isolateWorkerTmp(t)
	en := newEnv(t)
	primary := en.machine("primary")

	// Publish primary device SSH key -> synced automatically to /v1/account/ssh-keys.
	pubLine, err := primary.PublishDeviceKey()
	if err != nil {
		t.Fatalf("PublishDeviceKey: %v", err)
	}
	ak, err := primary.API.GetAccountSSHKeys()
	if err != nil || len(ak) == 0 {
		t.Fatalf("GetAccountSSHKeys after PublishDeviceKey = %+v, %v", ak, err)
	}

	// Issue a worker ephemeral enroll key.
	issued, err := primary.IssueEnrollKey(IssueEnrollKeyOptions{
		Name:      "e2e-pool",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		TTL:       time.Hour,
		IdleTTL:   2 * time.Minute,
		MaxUses:   5,
		Tags:      []string{"pool:train"},
	})
	if err != nil {
		t.Fatalf("IssueEnrollKey: %v", err)
	}

	// Join worker (with SSH disabled in state so test does not spawn real sshd).
	wState := filepath.Join(workerTempDir, "e2e-worker-1")
	_ = os.MkdirAll(sshDir(wState), 0o700)
	_ = saveSSHState(wState, sshState{Disabled: true})
	res, err := JoinWorker(JoinOptions{
		Server:     en.url,
		RawKey:     issued.RawKey,
		DeviceName: "gpu-worker-e2e",
		Alias:      "w-e2e",
		Tags:       []string{"job:99"},
		StateDir:   wState,
		NoDaemon:   true,
	})
	if err != nil {
		t.Fatalf("JoinWorker: %v", err)
	}
	if res.Scope != api.ScopeWorker || !res.Ephemeral || res.Alias != "w-e2e" {
		t.Fatalf("unexpected JoinResult: %+v", res)
	}

	// Verify cached account SSH keys received during enroll.
	cached, err := loadCachedAccountSSHKeys(wState)
	if err != nil || len(cached) == 0 || cached[0].Key != pubLine {
		t.Fatalf("cached keys = %+v, %v", cached, err)
	}

	// Simulate worker sshd listening + heartbeat so worker becomes SSH-ready for WaitForMachine & SSHEndpoints.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	we, err := NewEngine(wState)
	if err != nil {
		t.Fatalf("NewEngine(worker): %v", err)
	}
	_ = saveSSHState(wState, sshState{Address: "127.0.0.1", Port: port, External: true, HostKey: "ssh-ed25519 AAAAe2e"})
	_ = saveJSON(workerEndpointPath(wState), api.WorkerSSHEndpoint{
		Address: "127.0.0.1", Port: port, User: "root", HostKey: "ssh-ed25519 AAAAe2e", Updated: en.clock.now().Unix(),
	})
	if err := we.WorkerHeartbeatReport("test-1.0"); err != nil {
		t.Fatalf("WorkerHeartbeatReport: %v", err)
	}

	// Primary waits for machine by tag and discovers its SSH endpoint.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	waited, err := primary.WaitForMachine(ctx, "job:99", "")
	if err != nil {
		t.Fatalf("WaitForMachine: %v", err)
	}
	if waited.Device.ID != res.DeviceID || waited.Address != "127.0.0.1" || waited.Port != port {
		t.Fatalf("unexpected WaitForMachine result: %+v", waited)
	}

	eps, err := primary.SSHEndpoints()
	if err != nil {
		t.Fatalf("SSHEndpoints: %v", err)
	}
	foundWorker := false
	for _, ep := range eps {
		if ep.DeviceID == res.DeviceID && ep.Address == "127.0.0.1" && ep.Port == port {
			foundWorker = true
		}
	}
	if !foundWorker {
		t.Fatalf("worker endpoint missing from SSHEndpoints: %+v", eps)
	}

	// Worker leaves -> deregistered on server, removed from SSHEndpoints, stateDir deleted.
	if err := LeaveWorker(wState); err != nil {
		t.Fatalf("LeaveWorker: %v", err)
	}
	if _, err := os.Stat(wState); !os.IsNotExist(err) {
		t.Fatalf("wState still exists after LeaveWorker")
	}
	epsAfter, err := primary.SSHEndpoints()
	if err != nil {
		t.Fatalf("SSHEndpoints after leave: %v", err)
	}
	for _, ep := range epsAfter {
		if ep.DeviceID == res.DeviceID {
			t.Fatalf("worker endpoint still present after LeaveWorker: %+v", ep)
		}
	}
}
