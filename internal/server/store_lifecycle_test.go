package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/hearth-project/hearth-cli/internal/server/servertest"
)

type gcTestHarness struct {
	t       *testing.T
	srv     *Server
	ts      *httptest.Server
	clock   *atomic.Int64
	email   string
	authKey []byte
}

func newGCTestHarness(t *testing.T, deviceTTL time.Duration) *gcTestHarness {
	t.Helper()
	var clk atomic.Int64
	clk.Store(1_800_000_000)

	db, blobs := servertest.Backends(t)
	srv, err := New(Config{
		DataDir:             t.TempDir(),
		Database:            db,
		Blobs:               blobs,
		Registration:        RegistrationOpen,
		DeviceTTL:           deviceTTL,
		EphemeralGCInterval: -1,
		TokenTTL:            365 * 24 * time.Hour,
		AuthPerMin:          1000,
		Now:                 func() time.Time { return time.Unix(clk.Load(), 0) },
		Logger:              log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	h := &gcTestHarness{
		t:       t,
		srv:     srv,
		ts:      ts,
		clock:   &clk,
		email:   "gc@example.com",
		authKey: crypto.RandomBytes(crypto.KeySize),
	}

	resp := h.doJSON(http.MethodPost, "/v1/auth/register", "", api.RegisterRequest{
		Email:               h.email,
		KDF:                 crypto.DefaultKDF,
		Salt:                crypto.RandomBytes(16),
		AuthKey:             h.authKey,
		EncVaultKey:         crypto.RandomBytes(64),
		EncVaultKeyRecovery: crypto.RandomBytes(64),
		RecoveryAuth:        crypto.RandomBytes(crypto.KeySize),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: status %d", resp.StatusCode)
	}
	resp.Body.Close()
	return h
}

func (h *gcTestHarness) doJSON(method, path, token string, body any) *http.Response {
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp
}

func (h *gcTestHarness) login(name string) (devID, token string) {
	h.t.Helper()
	resp := h.doJSON(http.MethodPost, "/v1/auth/login", "", api.LoginRequest{
		Email:      h.email,
		AuthKey:    h.authKey,
		DeviceName: name,
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("login %s: status %d", name, resp.StatusCode)
	}
	var lr api.LoginResponse
	if err := json.NewDecoder(resp.Body).Decode(&lr); err != nil {
		h.t.Fatal(err)
	}
	return lr.DeviceID, lr.Token
}

func (h *gcTestHarness) heartbeat(token string) int {
	h.t.Helper()
	resp := h.doJSON(http.MethodPost, "/v1/devices/self/heartbeat", token, api.DeviceHeartbeat{})
	defer resp.Body.Close()
	return resp.StatusCode
}

func (h *gcTestHarness) listDevices(token string) []api.Device {
	h.t.Helper()
	resp := h.doJSON(http.MethodGet, "/v1/devices", token, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("list devices: status %d", resp.StatusCode)
	}
	var ds []api.Device
	if err := json.NewDecoder(resp.Body).Decode(&ds); err != nil {
		h.t.Fatal(err)
	}
	return ds
}

func (h *gcTestHarness) advance(d time.Duration) {
	h.clock.Add(int64(d.Seconds()))
}

func hasDevice(ds []api.Device, id string) bool {
	for _, d := range ds {
		if d.ID == id {
			return true
		}
	}
	return false
}

func TestOfflineDevicesRetained24HoursThenCleaned(t *testing.T) {
	h := newGCTestHarness(t, 0) // default DeviceTTL = 24 hours
	if h.srv.cfg.DeviceTTL != 24*time.Hour {
		t.Fatalf("default DeviceTTL = %v, want 24h", h.srv.cfg.DeviceTTL)
	}

	idOnline, tokOnline := h.login("online-box")
	idUngraceful, tokUngraceful := h.login("offline-ungraceful")
	idGraceful, tokGraceful := h.login("offline-graceful")
	idRevoked, tokRevoked := h.login("revoked-box")

	// 5 minutes later: graceful machine signs off (offline_at = T0 + 5m, last_seen = T0),
	// revoked machine is revoked.
	h.advance(5 * time.Minute)
	if code := h.heartbeat(tokOnline); code != http.StatusOK {
		t.Fatalf("online heartbeat: %d", code)
	}
	resp := h.doJSON(http.MethodPost, "/v1/devices/self/offline", tokGraceful, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("graceful offline: %d", resp.StatusCode)
	}
	resp = h.doJSON(http.MethodDelete, "/v1/devices/"+idRevoked, tokOnline, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}

	// At exactly T0 + 24h: all offline devices are still within the 24h window.
	h.advance(24*time.Hour - 5*time.Minute)
	if code := h.heartbeat(tokOnline); code != http.StatusOK {
		t.Fatalf("online heartbeat at 24h: %d", code)
	}
	st, err := h.srv.RunGC()
	if err != nil {
		t.Fatalf("RunGC at 24h: %v", err)
	}
	if st.DevicesRemoved != 0 {
		t.Fatalf("at 24h exact: DevicesRemoved = %d, want 0", st.DevicesRemoved)
	}
	// Revoked machine still gets 410 while retained within 24h.
	if code := h.heartbeat(tokRevoked); code != http.StatusGone {
		t.Fatalf("revoked device within 24h: status %d, want 410", code)
	}

	// At T0 + 24h + 1s: ungraceful offline and revoked devices exceed 24h and are cleaned up;
	// graceful offline device signed off at T0 + 5m so it is still within 24h of going offline.
	h.advance(time.Second)
	if code := h.heartbeat(tokOnline); code != http.StatusOK {
		t.Fatalf("online heartbeat at 24h+1s: %d", code)
	}
	st, err = h.srv.RunGC()
	if err != nil {
		t.Fatalf("RunGC at 24h+1s: %v", err)
	}
	if st.DevicesRemoved != 2 {
		t.Fatalf("at 24h+1s: DevicesRemoved = %d, want 2", st.DevicesRemoved)
	}
	ds := h.listDevices(tokOnline)
	if !hasDevice(ds, idOnline) {
		t.Fatal("online device was removed")
	}
	if hasDevice(ds, idUngraceful) {
		t.Fatal("ungraceful offline device kept past 24h")
	}
	if hasDevice(ds, idRevoked) {
		t.Fatal("revoked device kept past 24h")
	}
	if !hasDevice(ds, idGraceful) {
		t.Fatal("gracefully offlined device removed before 24h after offline_at")
	}
	if code := h.heartbeat(tokUngraceful); code != http.StatusUnauthorized {
		t.Fatalf("cleaned offline device heartbeat: status %d, want 401", code)
	}
	if code := h.heartbeat(tokRevoked); code != http.StatusUnauthorized {
		t.Fatalf("cleaned revoked device heartbeat: status %d, want 401", code)
	}

	// At T0 + 24h + 5m + 1s: graceful offline device has now been offline > 24h and is cleaned up.
	h.advance(5 * time.Minute)
	if code := h.heartbeat(tokOnline); code != http.StatusOK {
		t.Fatalf("online heartbeat at 24h+5m+1s: %d", code)
	}
	st, err = h.srv.RunGC()
	if err != nil {
		t.Fatalf("RunGC at 24h+5m+1s: %v", err)
	}
	if st.DevicesRemoved != 1 {
		t.Fatalf("at 24h+5m+1s: DevicesRemoved = %d, want 1", st.DevicesRemoved)
	}
	ds = h.listDevices(tokOnline)
	if len(ds) != 1 || ds[0].ID != idOnline {
		t.Fatalf("remaining devices = %+v, want only %s", ds, idOnline)
	}
	if code := h.heartbeat(tokGraceful); code != http.StatusUnauthorized {
		t.Fatalf("cleaned graceful device heartbeat: status %d, want 401", code)
	}
}

func TestOfflineDeviceReconnectingWithin24HoursIsKept(t *testing.T) {
	h := newGCTestHarness(t, 0)
	_, tokOnline := h.login("online-box")
	idB, tokB := h.login("reconnecting-box")

	resp := h.doJSON(http.MethodPost, "/v1/devices/self/offline", tokB, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("offline: %d", resp.StatusCode)
	}

	// Come back online after 23 hours.
	h.advance(23 * time.Hour)
	if code := h.heartbeat(tokB); code != http.StatusOK {
		t.Fatalf("reconnect heartbeat: %d", code)
	}
	if code := h.heartbeat(tokOnline); code != http.StatusOK {
		t.Fatalf("online heartbeat: %d", code)
	}

	// 2 hours later (25h since initial offline, 2h since reconnect): both stay.
	h.advance(2 * time.Hour)
	st, err := h.srv.RunGC()
	if err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	if st.DevicesRemoved != 0 {
		t.Fatalf("DevicesRemoved = %d, want 0", st.DevicesRemoved)
	}
	if ds := h.listDevices(tokOnline); !hasDevice(ds, idB) {
		t.Fatalf("reconnected device %s was removed", idB)
	}
}

func TestDeviceTTLDisabledKeepsOfflineDevices(t *testing.T) {
	h := newGCTestHarness(t, -1)
	_, tokOnline := h.login("online-box")
	idOffline, _ := h.login("offline-forever")

	h.advance(30 * 24 * time.Hour)
	if code := h.heartbeat(tokOnline); code != http.StatusOK {
		t.Fatalf("online heartbeat: %d", code)
	}
	st, err := h.srv.RunGC()
	if err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	if st.DevicesRemoved != 0 {
		t.Fatalf("DevicesRemoved = %d, want 0", st.DevicesRemoved)
	}
	if ds := h.listDevices(tokOnline); !hasDevice(ds, idOffline) {
		t.Fatalf("offline device %s removed when DeviceTTL < 0", idOffline)
	}
}
