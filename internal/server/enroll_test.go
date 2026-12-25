package server

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/hearth-project/hearth-cli/internal/server/servertest"
)

type enrollTestHarness struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	clock  *atomic.Int64
	token  string
	devID  string
	email  string
	vaultK []byte
}

func newEnrollTestHarness(t *testing.T) *enrollTestHarness {
	t.Helper()
	var clk atomic.Int64
	clk.Store(1_750_000_000)

	db, blobs := servertest.Backends(t)
	srv, err := New(Config{
		DataDir:             t.TempDir(),
		Database:            db,
		Blobs:               blobs,
		Registration:        RegistrationOpen,
		EphemeralGCInterval: -1, // tests drive RunEphemeralGC deterministically
		Now:                 func() time.Time { return time.Unix(clk.Load(), 0) },
		Logger:              log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	h := &enrollTestHarness{
		t:      t,
		srv:    srv,
		ts:     ts,
		clock:  &clk,
		email:  "owner@example.com",
		vaultK: crypto.RandomBytes(32),
	}

	// Register and log in a permanent full-scope device.
	authKey := crypto.RandomBytes(crypto.KeySize)
	recAuth := crypto.RandomBytes(crypto.KeySize)
	regBody := api.RegisterRequest{
		Email:               h.email,
		KDF:                 crypto.DefaultKDF,
		Salt:                crypto.RandomBytes(16),
		AuthKey:             authKey,
		EncVaultKey:         crypto.RandomBytes(64),
		EncVaultKeyRecovery: crypto.RandomBytes(64),
		RecoveryAuth:        recAuth,
	}
	resp := h.doJSON(http.MethodPost, "/v1/auth/register", "", regBody)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = h.doJSON(http.MethodPost, "/v1/auth/login", "", api.LoginRequest{
		Email:      h.email,
		AuthKey:    authKey,
		DeviceName: "macbook-pro",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: got %d", resp.StatusCode)
	}
	var lr api.LoginResponse
	if err := json.NewDecoder(resp.Body).Decode(&lr); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	h.token = lr.Token
	h.devID = lr.DeviceID
	return h
}

func (h *enrollTestHarness) doJSON(method, path, token string, body any) *http.Response {
	h.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.ts.URL+path, rdr)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.ts.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp
}

func makeEnrollSecret() (secret, auth, authHash []byte) {
	secret = crypto.RandomBytes(32)
	auth = crypto.InstallAuth(secret)
	sum := sha256.Sum256(auth)
	return secret, auth, sum[:]
}

func (h *enrollTestHarness) createEnrollKey(req api.CreateEnrollKeyRequest) (api.CreateEnrollKeyResponse, []byte) {
	h.t.Helper()
	_, auth, hash := makeEnrollSecret()
	if len(req.AuthHash) == 0 {
		req.AuthHash = hash
	}
	resp := h.doJSON(http.MethodPost, "/v1/enroll-keys", h.token, req)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		h.t.Fatalf("create enroll key: status %d: %s", resp.StatusCode, string(b))
	}
	var out api.CreateEnrollKeyResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		h.t.Fatal(err)
	}
	return out, auth
}

func (h *enrollTestHarness) enroll(req api.EnrollLoginRequest) (int, api.EnrollLoginResponse) {
	h.t.Helper()
	resp := h.doJSON(http.MethodPost, "/v1/auth/enroll", "", req)
	defer resp.Body.Close()
	var out api.EnrollLoginResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			h.t.Fatal(err)
		}
	}
	return resp.StatusCode, out
}

func (h *enrollTestHarness) listDevices() []api.Device {
	h.t.Helper()
	resp := h.doJSON(http.MethodGet, "/v1/devices", h.token, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("list devices: %d", resp.StatusCode)
	}
	var out []api.Device
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestWorkerScopeIsolation(t *testing.T) {
	h := newEnrollTestHarness(t)

	// Sync account SSH keys from full device.
	sshKeys := []api.AccountSSHKey{
		{ID: "k1", Name: "laptop", Key: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockKeyDataForTestingOnly user@laptop", Device: true, DeviceID: h.devID, Added: h.clock.Load()},
	}
	resp := h.doJSON(http.MethodPut, "/v1/account/ssh-keys", h.token, api.AccountSSHKeysPayload{Keys: sshKeys})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT /v1/account/ssh-keys: got %d", resp.StatusCode)
	}

	// Store a secret and verify worker cannot touch it.
	secretID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	resp = h.doJSON(http.MethodPut, "/v1/secrets/"+secretID, h.token, api.PutSecretRequest{Ciphertext: crypto.RandomBytes(48)})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT secret: got %d", resp.StatusCode)
	}

	// Reject worker enroll key that attempts to carry EncVaultKey.
	_, _, badHash := makeEnrollSecret()
	resp = h.doJSON(http.MethodPost, "/v1/enroll-keys", h.token, api.CreateEnrollKeyRequest{
		Name:        "bad-worker",
		AuthHash:    badHash,
		Scope:       api.ScopeWorker,
		EncVaultKey: crypto.RandomBytes(64),
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("worker key with enc_vault_key: want 400, got %d", resp.StatusCode)
	}

	// Reject full enroll key missing EncVaultKey.
	resp = h.doJSON(http.MethodPost, "/v1/enroll-keys", h.token, api.CreateEnrollKeyRequest{
		Name:     "bad-full",
		AuthHash: badHash,
		Scope:    api.ScopeFull,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("full key without enc_vault_key: want 400, got %d", resp.StatusCode)
	}

	// Create valid worker enroll key.
	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:        "gpu-pool",
		Scope:       api.ScopeWorker,
		Ephemeral:   true,
		IdleTTLSecs: 120,
		Tags:        []string{"gpu", "ci"},
	})
	if ek.Email != h.email || ek.Scope != api.ScopeWorker || !ek.Ephemeral || ek.IdleTTLSecs != 120 {
		t.Fatalf("unexpected enroll key response: %+v", ek)
	}

	// Duplicate active key name -> 409 Conflict.
	_, _, dupHash := makeEnrollSecret()
	resp = h.doJSON(http.MethodPost, "/v1/enroll-keys", h.token, api.CreateEnrollKeyRequest{
		Name:     "gpu-pool",
		AuthHash: dupHash,
		Scope:    api.ScopeWorker,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate active key name: want 409, got %d", resp.StatusCode)
	}

	// Enroll a worker.
	code, enrolled := h.enroll(api.EnrollLoginRequest{
		ID:         ek.ID,
		Auth:       auth,
		DeviceName: "worker-node-1",
		Alias:      "w1",
		Tags:       []string{"ci", "rtx4090"},
	})
	if code != http.StatusOK {
		t.Fatalf("enroll worker: got %d", code)
	}
	if len(enrolled.EncVaultKeyInstall) != 0 {
		t.Fatalf("worker must not receive EncVaultKeyInstall, got %d bytes", len(enrolled.EncVaultKeyInstall))
	}
	if enrolled.Scope != api.ScopeWorker || !enrolled.Ephemeral || enrolled.IdleTTLSecs != 120 {
		t.Fatalf("unexpected enroll login response: %+v", enrolled)
	}
	if len(enrolled.SSHKeys) != 1 || enrolled.SSHKeys[0].ID != "k1" {
		t.Fatalf("expected account ssh keys in enroll response, got %+v", enrolled.SSHKeys)
	}

	// Full device sees worker metadata in GET /v1/devices.
	devs := h.listDevices()
	var foundWorker *api.Device
	for i := range devs {
		if devs[i].ID == enrolled.DeviceID {
			foundWorker = &devs[i]
		}
	}
	if foundWorker == nil {
		t.Fatalf("worker missing from GET /v1/devices")
	}
	if foundWorker.Scope != api.ScopeWorker || !foundWorker.Ephemeral || foundWorker.IdleTTLSecs != 120 || foundWorker.EnrollKeyID != ek.ID {
		t.Fatalf("unexpected device fields: %+v", foundWorker)
	}

	// Verify strict 403 default-deny across full-only routes for worker token.
	forbiddenChecks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/v1/secrets", nil},
		{http.MethodGet, "/v1/secrets/" + secretID, nil},
		{http.MethodPut, "/v1/secrets/" + secretID, api.PutSecretRequest{Ciphertext: crypto.RandomBytes(32)}},
		{http.MethodDelete, "/v1/secrets/" + secretID, nil},
		{http.MethodGet, "/v1/library", nil},
		{http.MethodPut, "/v1/library", nil},
		{http.MethodGet, "/v1/enroll-keys", nil},
		{http.MethodPost, "/v1/enroll-keys", api.CreateEnrollKeyRequest{AuthHash: badHash}},
		{http.MethodDelete, "/v1/enroll-keys/" + ek.ID, nil},
		{http.MethodPut, "/v1/account/ssh-keys", api.AccountSSHKeysPayload{Keys: sshKeys}},
		{http.MethodGet, "/v1/devices", nil},
		{http.MethodDelete, "/v1/devices/" + h.devID, nil},
		{http.MethodGet, "/v1/relay/connect?device=" + h.devID, nil},
		{http.MethodGet, "/v1/relay/status", nil},
		{http.MethodGet, "/v1/machines/wait?timeout=0", nil},
		{http.MethodGet, "/v1/teams", nil},
		{http.MethodGet, "/v1/intents", nil},
	}
	for _, tc := range forbiddenChecks {
		r := h.doJSON(tc.method, tc.path, enrolled.Token, tc.body)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("worker %s %s: want 403 Forbidden, got %d", tc.method, tc.path, r.StatusCode)
		}
	}

	// Verify allowed worker routes succeed (not 403).
	r := h.doJSON(http.MethodGet, "/v1/account/ssh-keys", enrolled.Token, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("worker GET /v1/account/ssh-keys: want 200, got %d", r.StatusCode)
	}
	var gotKeys api.AccountSSHKeysPayload
	if err := json.NewDecoder(r.Body).Decode(&gotKeys); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(gotKeys.Keys) != 1 || gotKeys.Keys[0].Key != sshKeys[0].Key {
		t.Fatalf("unexpected ssh keys: %+v", gotKeys)
	}

	r = h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", enrolled.Token, api.DeviceHeartbeat{
		Machine: map[string]any{"ssh": map[string]any{"address": "10.1.2.3", "port": 2222, "user": "worker"}},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("worker heartbeat: want 200, got %d", r.StatusCode)
	}

	// /v1/relay/accept should pass scope middleware and reach handler (404 for unknown id, not 403).
	r = h.doJSON(http.MethodGet, "/v1/relay/accept?id=missing", enrolled.Token, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("worker GET /v1/relay/accept: want 404 (not 403), got %d", r.StatusCode)
	}

	r = h.doJSON(http.MethodPost, "/v1/devices/self/offline", enrolled.Token, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("worker offline: want 204, got %d", r.StatusCode)
	}

	// Verify full-scope enroll key DOES deliver EncVaultKeyInstall and grants full access.
	wrapped := crypto.RandomBytes(64)
	fullEK, fullAuth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:        "full-box",
		Scope:       api.ScopeFull,
		EncVaultKey: wrapped,
	})
	code, fullEnrolled := h.enroll(api.EnrollLoginRequest{
		ID:         fullEK.ID,
		Auth:       fullAuth,
		DeviceName: "dev-box",
	})
	if code != http.StatusOK {
		t.Fatalf("full enroll: got %d", code)
	}
	if !bytes.Equal(fullEnrolled.EncVaultKeyInstall, wrapped) {
		t.Fatalf("full enroll did not return wrapped vault key")
	}
	r = h.doJSON(http.MethodGet, "/v1/secrets", fullEnrolled.Token, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("full-enrolled GET /v1/secrets: want 200, got %d", r.StatusCode)
	}
}

func TestEnrollKeyMaxUsesConcurrency(t *testing.T) {
	h := newEnrollTestHarness(t)

	// Bounded key: MaxUses = 4, redeem from 8 concurrent goroutines.
	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "bounded-4",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		MaxUses:   4,
	})

	const callers = 8
	results := make([]int, callers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			code, _ := h.enroll(api.EnrollLoginRequest{
				ID:         ek.ID,
				Auth:       auth,
				DeviceName: "worker-conc",
			})
			results[idx] = code
		}(i)
	}
	close(start)
	wg.Wait()

	var okCount, goneCount int
	for _, c := range results {
		switch c {
		case http.StatusOK:
			okCount++
		case http.StatusGone:
			goneCount++
		default:
			t.Errorf("unexpected status code %d", c)
		}
	}
	if okCount != 4 || goneCount != callers-4 {
		t.Fatalf("want 4 OK and %d Gone, got %d OK and %d Gone (results=%v)", callers-4, okCount, goneCount, results)
	}

	// Sequential 5th attempt also gets 410 Gone.
	if code, _ := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "late"}); code != http.StatusGone {
		t.Fatalf("5th enroll: want 410, got %d", code)
	}

	// Wrong auth gets 401 Unauthorized.
	if code, _ := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: crypto.RandomBytes(32), DeviceName: "wrong"}); code != http.StatusUnauthorized {
		t.Fatalf("wrong auth: want 401, got %d", code)
	}

	// Unlimited key (MaxUses = 0) succeeds repeatedly.
	unlim, unlimAuth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "unlimited",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		MaxUses:   0,
	})
	for i := 0; i < 6; i++ {
		code, _ := h.enroll(api.EnrollLoginRequest{
			ID:         unlim.ID,
			Auth:       unlimAuth,
			DeviceName: "unlim-worker",
		})
		if code != http.StatusOK {
			t.Fatalf("unlimited enroll #%d: want 200, got %d", i+1, code)
		}
	}

	// Verify GET /v1/enroll-keys reports accurate used_count.
	resp := h.doJSON(http.MethodGet, "/v1/enroll-keys", h.token, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list enroll keys: %d", resp.StatusCode)
	}
	var listed []api.EnrollKey
	if err := json.NewDecoder(resp.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, k := range listed {
		counts[k.ID] = k.UsedCount
	}
	if counts[ek.ID] != 4 || counts[unlim.ID] != 6 {
		t.Fatalf("unexpected used counts: %+v", counts)
	}
}

func TestRevokeEnrollKeyAndDevices(t *testing.T) {
	h := newEnrollTestHarness(t)

	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "ci-pool",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
	})

	_, w1 := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "w1"})
	_, w2 := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "w2"})

	// Warm authCache for both workers.
	for _, tok := range []string{w1.Token, w2.Token} {
		r := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", tok, api.DeviceHeartbeat{})
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("warm heartbeat: want 200, got %d", r.StatusCode)
		}
	}

	// Revoke key by name with revoke_devices=1.
	resp := h.doJSON(http.MethodDelete, "/v1/enroll-keys/ci-pool?revoke_devices=1", h.token, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("revoke enroll key: want 200, got %d: %s", resp.StatusCode, string(b))
	}
	var rev api.RevokeEnrollKeyResponse
	if err := json.NewDecoder(resp.Body).Decode(&rev); err != nil {
		t.Fatal(err)
	}
	if rev.ID != ek.ID || rev.DevicesRevoked != 2 {
		t.Fatalf("unexpected revoke response: %+v", rev)
	}

	// Both workers' tokens fail IMMEDIATELY (even with authCache warm & clock unchanged).
	for i, tok := range []string{w1.Token, w2.Token} {
		r := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", tok, api.DeviceHeartbeat{})
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized && r.StatusCode != http.StatusGone {
			t.Fatalf("revoked worker %d heartbeat: want 401 or 410, got %d", i+1, r.StatusCode)
		}
	}

	// Workers vanished from GET /v1/devices; permanent device remains.
	devs := h.listDevices()
	if len(devs) != 1 || devs[0].ID != h.devID {
		t.Fatalf("expected only permanent device left, got %+v", devs)
	}

	// New enrollment with revoked key gets 410 Gone.
	if code, _ := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "w3"}); code != http.StatusGone {
		t.Fatalf("enroll after revoke: want 410, got %d", code)
	}

	// Reusing the name for a fresh key now succeeds.
	ek2, _ := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "ci-pool",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
	})
	if ek2.ID == ek.ID {
		t.Fatalf("expected a new key id")
	}
}

func TestDeleteSelfDeviceAndEphemeralProtection(t *testing.T) {
	h := newEnrollTestHarness(t)

	// Permanent full device protected when ephemeral_only=1.
	resp := h.doJSON(http.MethodDelete, "/v1/devices/self?ephemeral_only=1", h.token, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("permanent self-delete with ephemeral_only=1: want 409, got %d", resp.StatusCode)
	}
	if len(h.listDevices()) != 1 {
		t.Fatalf("permanent device should still exist")
	}

	// Enroll ephemeral worker and warm its auth cache.
	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "eph-self-del",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
	})
	_, w := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "ephemeral-1"})
	r := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", w.Token, api.DeviceHeartbeat{})
	r.Body.Close()

	// Worker self-deregisters cleanly with ephemeral_only=1.
	r = h.doJSON(http.MethodDelete, "/v1/devices/self?ephemeral_only=1", w.Token, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("worker DELETE /v1/devices/self: want 204, got %d", r.StatusCode)
	}

	// Immediately invalidated and gone from devices list.
	r = h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", w.Token, api.DeviceHeartbeat{})
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deregistered worker heartbeat: want 401, got %d", r.StatusCode)
	}
	if devs := h.listDevices(); len(devs) != 1 || devs[0].ID != h.devID {
		t.Fatalf("expected only permanent device, got %+v", devs)
	}
}

func TestEphemeralGCAndHeartbeatKeepalive(t *testing.T) {
	h := newEnrollTestHarness(t)

	// Put permanent full device offline to ensure ephemeral GC never touches it.
	r := h.doJSON(http.MethodPost, "/v1/devices/self/offline", h.token, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("offline: %d", r.StatusCode)
	}

	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:        "short-ttl",
		Scope:       api.ScopeWorker,
		Ephemeral:   true,
		IdleTTLSecs: 30,
	})
	_, alive := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "worker-alive"})
	_, stale := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "worker-stale"})

	// Warm authCache for both workers at T0.
	for _, tok := range []string{alive.Token, stale.Token} {
		resp := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", tok, api.DeviceHeartbeat{})
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("initial heartbeat: %d", resp.StatusCode)
		}
	}

	// Advance clock in 20s increments past touchEvery (5 minutes = 300s; run 18 steps = 360s).
	// worker-alive heartbeats every 20s; worker-stale does not.
	staleReaped := false
	for step := 1; step <= 18; step++ {
		h.clock.Add(20)
		resp := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", alive.Token, api.DeviceHeartbeat{})
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("step %d alive heartbeat failed: %d", step, resp.StatusCode)
		}
		removed, err := h.srv.RunEphemeralGC()
		if err != nil {
			t.Fatalf("RunEphemeralGC step %d: %v", step, err)
		}
		if step == 2 {
			// T0 + 40s: worker-stale last_seen=T0 < (T0+40-30), so it must be reaped.
			if removed != 1 {
				t.Fatalf("step 2: want 1 stale worker reaped, got %d", removed)
			}
			staleReaped = true
			resp := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", stale.Token, api.DeviceHeartbeat{})
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("reaped stale worker heartbeat: want 401, got %d", resp.StatusCode)
			}
		} else if removed != 0 {
			t.Fatalf("step %d: expected 0 reaped (alive worker & permanent device only), got %d", step, removed)
		}
	}
	if !staleReaped {
		t.Fatal("stale worker was not reaped")
	}

	// Verify alive worker survived past 5 minutes (360s > touchEvery) and permanent device is untouched.
	devs := h.listDevices()
	if len(devs) != 2 {
		t.Fatalf("expected permanent + alive worker (2 devices), got %d", len(devs))
	}

	// Now stop heartbeating alive worker and advance 31s -> reaped!
	h.clock.Add(31)
	removed, err := h.srv.RunEphemeralGC()
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("expected alive worker reaped after 31s idle, got %d", removed)
	}
	resp := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", alive.Token, api.DeviceHeartbeat{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reaped alive worker heartbeat: want 401, got %d", resp.StatusCode)
	}

	// Permanent offline device (ephemeral=0) is STILL untouched.
	devs = h.listDevices()
	if len(devs) != 1 || devs[0].ID != h.devID {
		t.Fatalf("permanent offline device should survive ephemeral GC, got %+v", devs)
	}
}

func TestSmoothAliasTakeover(t *testing.T) {
	h := newEnrollTestHarness(t)

	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:        "alias-pool",
		Scope:       api.ScopeWorker,
		Ephemeral:   true,
		IdleTTLSecs: 30,
	})
	code, w1 := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "host-1", Alias: "gpu-0"})
	if code != http.StatusOK {
		t.Fatalf("w1 enroll: %d", code)
	}

	// While w1 is online, another worker cannot hijack its alias.
	if code, _ := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "host-2", Alias: "gpu-0"}); code != http.StatusConflict {
		t.Fatalf("online alias conflict: want 409, got %d", code)
	}

	// Advance past w1's idle_ttl_secs (without running GC yet): w2 reclaims alias smoothly!
	h.clock.Add(31)
	code, w2 := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "host-2", Alias: "gpu-0"})
	if code != http.StatusOK {
		t.Fatalf("stale ephemeral alias takeover: want 200, got %d", code)
	}
	if w2.Alias != "gpu-0" || w2.DeviceID == w1.DeviceID {
		t.Fatalf("unexpected w2 response: %+v", w2)
	}

	// Old stale ephemeral worker was cleanly removed and its token invalidated.
	r := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", w1.Token, api.DeviceHeartbeat{})
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replaced w1 heartbeat: want 401, got %d", r.StatusCode)
	}

	// Also verify explicit offline sign-off allows immediate alias takeover.
	r = h.doJSON(http.MethodPost, "/v1/devices/self/offline", w2.Token, nil)
	r.Body.Close()
	code, w3 := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "host-3", Alias: "gpu-0"})
	if code != http.StatusOK || w3.Alias != "gpu-0" {
		t.Fatalf("offline alias takeover: want 200, got %d (%+v)", code, w3)
	}
}

func TestMachineWait(t *testing.T) {
	h := newEnrollTestHarness(t)

	// Immediate check with no matching worker returns 204.
	r := h.doJSON(http.MethodGet, "/v1/machines/wait?tag=gpu&timeout=0", h.token, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("immediate wait with no match: want 204, got %d", r.StatusCode)
	}

	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "wait-pool",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		Tags:      []string{"gpu"},
	})

	type waitResult struct {
		status int
		body   api.MachineWaitResponse
		dur    time.Duration
	}
	done := make(chan waitResult, 1)
	go func() {
		start := time.Now()
		resp := h.doJSON(http.MethodGet, "/v1/machines/wait?tag=gpu&alias=gpu-node&timeout=5", h.token, nil)
		defer resp.Body.Close()
		var res waitResult
		res.status = resp.StatusCode
		res.dur = time.Since(start)
		if resp.StatusCode == http.StatusOK {
			_ = json.NewDecoder(resp.Body).Decode(&res.body)
		}
		done <- res
	}()

	// Enroll worker without SSH endpoint yet (should NOT trigger premature readiness).
	time.Sleep(40 * time.Millisecond)
	code, w := h.enroll(api.EnrollLoginRequest{
		ID:         ek.ID,
		Auth:       auth,
		DeviceName: "pod-gpu-1",
		Alias:      "gpu-node",
	})
	if code != http.StatusOK {
		t.Fatalf("enroll: %d", code)
	}
	select {
	case res := <-done:
		t.Fatalf("wait returned before worker reported SSH endpoint or relay: %+v", res)
	case <-time.After(60 * time.Millisecond):
	}

	// Worker sends heartbeat with SSH endpoint (deliberately omitting facts.labels
	// to verify enrollment-inherited tags are preserved!).
	r = h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", w.Token, api.DeviceHeartbeat{
		Machine: map[string]any{
			"ssh": map[string]any{
				"address":   "10.0.0.42",
				"addresses": []string{"10.0.0.42", "fd00::42"},
				"port":      2222,
				"user":      "worker",
				"host_key":  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHostKey",
				"updated":   h.clock.Load(),
			},
		},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("worker heartbeat: %d", r.StatusCode)
	}

	select {
	case res := <-done:
		if res.status != http.StatusOK {
			t.Fatalf("wait status: want 200, got %d", res.status)
		}
		if res.dur > 2*time.Second {
			t.Fatalf("wait took too long to wake: %v", res.dur)
		}
		if res.body.Device.ID != w.DeviceID || res.body.Alias != "gpu-node" ||
			res.body.Address != "10.0.0.42" || res.body.Port != 2222 ||
			res.body.User != "worker" || res.body.HostKey == "" {
			t.Fatalf("unexpected wait response: %+v", res.body)
		}
		if len(res.body.Tags) != 1 || res.body.Tags[0] != "gpu" {
			t.Fatalf("expected preserved tag [gpu], got %+v", res.body.Tags)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for GET /v1/machines/wait to wake")
	}
}

func TestSchemaUpgradeFromLegacyDevicesTable(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "hearth.db")

	// Simulate an older SQLite database whose devices table predates worker columns.
	rawDB, err := sql.Open("sqlite", "file:"+dbFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			kdf_params TEXT NOT NULL,
			kdf_salt BLOB NOT NULL,
			auth_salt BLOB NOT NULL,
			auth_hash BLOB NOT NULL,
			enc_vault_key BLOB NOT NULL,
			enc_vault_key_recovery BLOB NOT NULL,
			created_at INTEGER NOT NULL
		);
		CREATE TABLE devices (
			id TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at INTEGER NOT NULL,
			last_seen INTEGER NOT NULL
		);
		INSERT INTO users(id,email,kdf_params,kdf_salt,auth_salt,auth_hash,enc_vault_key,enc_vault_key_recovery,created_at)
			VALUES(1,'legacy@example.com','{}',x'01',x'01',x'01',x'01',x'01',100);
		INSERT INTO devices(id,user_id,name,status,created_at,last_seen)
			VALUES('dev-legacy',1,'old-mac','active',100,100);
	`)
	if err != nil {
		t.Fatal(err)
	}
	rawDB.Close()

	st, err := openStore(dir, "", "")
	if err != nil {
		t.Fatalf("openStore on legacy db: %v", err)
	}
	defer st.close()

	devs, err := st.listDevices(1)
	if err != nil {
		t.Fatalf("listDevices after migration: %v", err)
	}
	if len(devs) != 1 {
		t.Fatalf("want 1 device, got %d", len(devs))
	}
	if devs[0].Scope != api.ScopeFull || devs[0].Ephemeral || devs[0].IdleTTLSecs != 0 || devs[0].EnrollKeyID != "" {
		t.Fatalf("unexpected migrated device defaults: %+v", devs[0])
	}
}

func TestEnrollKeyExpiryInlineSSHKeysAndRateLimit(t *testing.T) {
	h := newEnrollTestHarness(t)

	// Create key with inline SSHKeys and short TTL (60s).
	inlineKeys := []api.AccountSSHKey{
		{ID: "inline-1", Name: "ci-key", Key: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIInlineKeyData user@host", Added: h.clock.Load()},
	}
	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "burst-key",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		TTLSecs:   60,
		SSHKeys:   inlineKeys,
	})

	// 16 enrollments from the same IP must NOT hit the 10/min password AuthPerMin limiter.
	for i := 0; i < 16; i++ {
		code, res := h.enroll(api.EnrollLoginRequest{
			ID:         ek.ID,
			Auth:       auth,
			DeviceName: "cluster-node",
		})
		if code != http.StatusOK {
			t.Fatalf("burst enroll #%d: want 200, got %d", i+1, code)
		}
		if i == 0 && (len(res.SSHKeys) != 1 || res.SSHKeys[0].ID != "inline-1") {
			t.Fatalf("expected inline ssh keys from enroll key creation, got %+v", res.SSHKeys)
		}
	}

	// Advance clock past TTL -> 410 Gone.
	h.clock.Add(61)
	if code, _ := h.enroll(api.EnrollLoginRequest{ID: ek.ID, Auth: auth, DeviceName: "expired-node"}); code != http.StatusGone {
		t.Fatalf("expired enroll key: want 410, got %d", code)
	}
}

func TestMigrateCopiesEnrollKeysAndSSHKeys(t *testing.T) {
	h := newEnrollTestHarness(t)

	ekWorker, _ := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "mig-worker",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		Tags:      []string{"mig"},
		SSHKeys: []api.AccountSSHKey{
			{ID: "mk1", Name: "main", Key: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMigKeyData user@host", Added: h.clock.Load()},
		},
	})
	ekFull, _ := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:        "mig-full",
		Scope:       api.ScopeFull,
		EncVaultKey: crypto.RandomBytes(64),
	})

	dstDir := t.TempDir()
	_, err := Migrate(Config{DataDir: h.srv.cfg.DataDir, Database: h.srv.cfg.Database, Blobs: h.srv.cfg.Blobs}, Config{DataDir: dstDir}, nil)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	dst, err := openStore(dstDir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.close()

	var nKeys int
	if err := dst.rdb.QueryRow(`SELECT COUNT(*) FROM enroll_keys WHERE id IN (?, ?)`, ekWorker.ID, ekFull.ID).Scan(&nKeys); err != nil {
		t.Fatal(err)
	}
	if nKeys != 2 {
		t.Fatalf("want 2 migrated enroll_keys, got %d", nKeys)
	}
	keys, err := dst.getAccountSSHKeys(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].ID != "mk1" {
		t.Fatalf("want migrated account_ssh_keys, got %+v", keys)
	}
}

func TestWaitMachineDoesNotTreatRelayWithoutSSHDAsReady(t *testing.T) {
	h := newEnrollTestHarness(t)
	ek, auth := h.createEnrollKey(api.CreateEnrollKeyRequest{
		Name:      "no-sshd-pool",
		Scope:     api.ScopeWorker,
		Ephemeral: true,
		Tags:      []string{"gpu"},
	})
	code, w := h.enroll(api.EnrollLoginRequest{
		ID:         ek.ID,
		Auth:       auth,
		DeviceName: "pod-no-sshd",
		Alias:      "worker-no-sshd",
	})
	if code != http.StatusOK {
		t.Fatalf("enroll: %d", code)
	}

	// Simulate the worker's relay agent being connected while sshd failed to start.
	h.srv.relay.mu.Lock()
	h.srv.relay.agents[w.DeviceID] = &relayAgent{uid: 1, open: make(chan string, 1), done: make(chan struct{})}
	h.srv.relay.mu.Unlock()
	t.Cleanup(func() { h.srv.disconnectRelay(w.DeviceID) })

	r := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", w.Token, api.DeviceHeartbeat{
		Health: map[string]any{
			"status": "needs_setup",
			"ssh": map[string]any{
				"on":      true,
				"running": false,
				"answers": false,
				"detail":  "no sshd on this machine",
			},
			"checked_at": h.clock.Load(),
		},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat: %d", r.StatusCode)
	}

	// Even though relay is connected, sshd is down (Port==0 & answers==false), so wait must return 204.
	wr := h.doJSON(http.MethodGet, "/v1/machines/wait?tag=gpu&timeout=0", h.token, nil)
	wr.Body.Close()
	if wr.StatusCode != http.StatusNoContent {
		t.Fatalf("wait with relay only and no sshd: want 204, got %d", wr.StatusCode)
	}

	// Once worker publishes an SSH endpoint, wait succeeds and preserves Relayed=true.
	r = h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", w.Token, api.DeviceHeartbeat{
		Machine: map[string]any{
			"ssh": map[string]any{
				"address":  "127.0.0.1",
				"port":     8022,
				"user":     "worker",
				"host_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBuiltinKey",
				"updated":  h.clock.Load(),
			},
		},
		Health: map[string]any{
			"status": "ready",
			"ssh": map[string]any{
				"on":      true,
				"running": true,
				"builtin": true,
				"answers": true,
				"address": "127.0.0.1",
				"port":    8022,
			},
			"checked_at": h.clock.Load(),
		},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("ready heartbeat: %d", r.StatusCode)
	}

	wr = h.doJSON(http.MethodGet, "/v1/machines/wait?tag=gpu&timeout=0", h.token, nil)
	defer wr.Body.Close()
	if wr.StatusCode != http.StatusOK {
		t.Fatalf("wait after ssh ready: want 200, got %d", wr.StatusCode)
	}
	var got api.MachineWaitResponse
	if err := json.NewDecoder(wr.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if !got.Relayed || got.Port != 8022 || got.Address != "127.0.0.1" {
		t.Fatalf("unexpected wait response: %+v", got)
	}
}
