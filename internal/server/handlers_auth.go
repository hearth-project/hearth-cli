package server

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

type ctxKey int

const (
	ctxUser ctxKey = iota
	ctxDevice
	ctxScope
)

// loadOrCreateSecret returns the prelogin secret shared by all instances
// (stored in the database; a server.secret file from older versions is
// adopted on first start so fake salts stay stable).
func loadOrCreateSecret(st *store, dir string) ([]byte, error) {
	return st.setting("prelogin_secret", func() []byte {
		if b, err := os.ReadFile(filepath.Join(dir, "server.secret")); err == nil && len(b) == crypto.KeySize {
			return b
		}
		return crypto.RandomBytes(crypto.KeySize)
	})
}

func (s *Server) routes() {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	m.HandleFunc("GET /{$}", s.handleLanding)
	m.HandleFunc("GET /install.sh", s.handleInstall)
	m.HandleFunc("GET /ca.pem", s.handleCA)
	m.HandleFunc("GET /download/{name}", s.handleDownload)
	m.HandleFunc("GET /bootstrap/{name}", s.handleBundle)
	m.HandleFunc("GET /v1/dist", s.handleDistManifest)
	m.HandleFunc("GET /v1/info", s.handleInfo)
	m.HandleFunc("GET /onboard/SKILL.md", s.handleOnboardSkill)
	m.HandleFunc("POST /v1/auth/prelogin", s.limited(s.handlePrelogin))
	m.HandleFunc("POST /v1/auth/register", s.limited(s.handleRegister))
	m.HandleFunc("POST /v1/auth/login", s.limited(s.handleLogin))
	m.HandleFunc("POST /v1/auth/install/login", s.limited(s.handleInstallLogin))
	m.HandleFunc("POST /v1/auth/install/reuse", s.limited(s.authed(s.handleInstallReuse)))
	m.HandleFunc("POST /v1/auth/enroll", s.enrollLimited(s.handleEnrollLogin))
	m.HandleFunc("POST /v1/auth/reset-code", s.limited(s.handleResetCode))
	m.HandleFunc("POST /v1/auth/recovery-delegation/vault", s.authed(s.handleRecoveryDelegation))
	m.HandleFunc("PUT /v1/auth/recovery-delegation", s.authed(s.handleRecoveryDelegation))
	m.HandleFunc("POST /v1/auth/recover", s.limited(s.handleRecover))
	m.HandleFunc("POST /v1/auth/password", s.authed(s.handleChangePassword))
	m.HandleFunc("POST /v1/auth/recovery-key", s.authed(s.handleRotateRecovery))

	m.HandleFunc("POST /v1/enroll-keys", s.authed(s.handleCreateEnrollKey))
	m.HandleFunc("GET /v1/enroll-keys", s.authed(s.handleListEnrollKeys))
	m.HandleFunc("DELETE /v1/enroll-keys/{ref}", s.authed(s.handleRevokeEnrollKey))
	m.HandleFunc("PUT /v1/account/ssh-keys", s.authed(s.handlePutAccountSSHKeys))
	m.HandleFunc("GET /v1/account/ssh-keys", s.authedWorkerOK(s.handleGetAccountSSHKeys))
	m.HandleFunc("GET /v1/machines/wait", s.authed(s.handleMachineWait))

	m.HandleFunc("GET /v1/devices", s.authed(s.handleListDevices))
	m.HandleFunc("GET /v1/account/usage", s.authed(s.handleAccountUsage))
	m.HandleFunc("DELETE /v1/devices/self", s.authedWorkerOK(s.handleDeleteSelfDevice))
	m.HandleFunc("DELETE /v1/devices/{id}", s.authed(s.handleRevokeDevice))
	m.HandleFunc("PUT /v1/devices/{id}/alias", s.authed(func(w http.ResponseWriter, r *http.Request) {
		s.putDeviceAlias(w, r, userOf(r))
	}))
	m.HandleFunc("POST /v1/devices/self/replace", s.authed(s.handleReplaceDevice))
	// The heartbeat answers how many console changes wait for this user.
	m.HandleFunc("POST /v1/devices/self/heartbeat", s.authedWorkerOK(s.handleDeviceHeartbeat))
	m.HandleFunc("GET /v1/intents", s.authed(s.handleListIntents))
	m.HandleFunc("DELETE /v1/intents/{id}", s.authed(s.handleDoneIntent))
	m.HandleFunc("POST /v1/devices/self/offline", s.authedWorkerOK(s.handleDeviceOffline))

	if s.aigateEnabled() {
		m.HandleFunc("POST /v1/auth/aigate/attest", s.aigateAttest)
		m.HandleFunc("POST /v1/auth/aigate/session", s.limited(s.aigateSession))
		m.HandleFunc("POST /v1/auth/aigate/vault", s.authed(s.aigateEnrollVault))
	}
	if s.aigateApiGoEnabled() {
		m.HandleFunc("POST /v1/auth/aigate/start", s.limited(s.aigateOAuthStart))
		m.HandleFunc("GET /v1/auth/aigate/go/{id}", s.limited(s.aigateOAuthGo))
		m.HandleFunc("GET /v1/auth/aigate/callback", s.limited(s.aigateOAuthCallbackGet))
		m.HandleFunc("POST /v1/auth/aigate/callback", s.limited(s.aigateOAuthCallbackPost))
		m.HandleFunc("POST /v1/auth/aigate/poll", s.enrollLimited(s.aigateOAuthPoll))
	}
	s.teamRoutes(m)
	s.teamRepoRoutes(m)
	s.adminRoutes(m)
	m.HandleFunc("GET /v1/secrets", s.authed(s.handleListSecrets))
	m.HandleFunc("GET /v1/secrets/{id}", s.authed(s.handleGetSecret))
	m.HandleFunc("GET /v1/secret-index", s.authed(s.handleSecretIndex))
	m.HandleFunc("PUT /v1/secrets/{id}/indexed", s.authed(s.handlePutSecret))
	m.HandleFunc("PATCH /v1/secrets/{id}/indexed", s.authed(s.handleBackfillSecret))
	m.HandleFunc("PUT /v1/secrets/{id}", s.authed(s.handlePutSecret))
	m.HandleFunc("DELETE /v1/secrets/{id}", s.authed(s.handleDeleteSecret))
	m.HandleFunc("GET /v1/library", s.authed(s.handleGetLibrary))
	m.HandleFunc("GET /v1/transfer/config", s.authed(s.handleTransferConfig))
	m.HandleFunc("GET /v1/relay/status", s.authed(s.handleRelayStatus))
	m.HandleFunc("GET /v1/relay/agent", s.authedWorkerOK(s.handleRelayAgent))
	m.HandleFunc("GET /v1/relay/connect", s.authed(s.handleRelayConnect))
	m.HandleFunc("GET /v1/relay/accept", s.authedWorkerOK(s.handleRelayAccept))
	m.HandleFunc("PUT /v1/library", s.authed(s.handlePutLibrary))
	s.mux = m
}

// limited rate-limits unauthenticated endpoints per client IP.
func (s *Server) limited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.limiter.allow(clientIP(r), s.cfg.Now()) {
			writeErr(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		h(w, r)
	}
}

// enrollLimited applies a higher per-IP rate limit suitable for clusters of
// headless workers enrolling from behind a shared NAT IP.
func (s *Server) enrollLimited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.enrollLimiter.allow(clientIP(r), s.cfg.Now()) {
			writeErr(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		h(w, r)
	}
}

// authed requires a valid bearer token with full device scope (default-deny
// for worker-scoped tokens).
func (s *Server) authed(h http.HandlerFunc) http.HandlerFunc {
	return s.authedWithScope(false, h)
}

// authedWorkerOK allows both full-scoped and worker-scoped device tokens.
func (s *Server) authedWorkerOK(h http.HandlerFunc) http.HandlerFunc {
	return s.authedWithScope(true, h)
}

func (s *Server) authedWithScope(allowWorker bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" {
			writeErr(w, http.StatusUnauthorized, "missing token")
			return
		}
		uid, did, scope, exp, err := s.auth.check(s, tokenHash(tok))
		if errors.Is(err, errNotFound) {
			if s.st.tokenRemoved(tokenHash(tok), s.now()) {
				// The owner removed this machine: tell it, so the client
				// stops and cleans up instead of asking to log in again.
				writeErr(w, http.StatusGone, api.DeviceRemoved)
				return
			}
			writeErr(w, http.StatusUnauthorized, "invalid or expired token")
			return
		} else if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if !allowWorker && scope == api.ScopeWorker {
			writeErr(w, http.StatusForbidden, "worker scope is not permitted for this operation")
			return
		}
		if exp > 0 {
			w.Header().Set(api.HeaderTokenExpires, strconv.FormatInt(exp, 10))
		}
		s.activity.device(did, r.Header.Get(api.HeaderClientVersion), clientIP(r))
		ctx := context.WithValue(r.Context(), ctxUser, uid)
		ctx = context.WithValue(ctx, ctxDevice, did)
		ctx = context.WithValue(ctx, ctxScope, scope)
		h(w, r.WithContext(ctx))
	}
}

func userOf(r *http.Request) int64    { return r.Context().Value(ctxUser).(int64) }
func deviceOf(r *http.Request) string { return r.Context().Value(ctxDevice).(string) }
func scopeOf(r *http.Request) string {
	if v, ok := r.Context().Value(ctxScope).(string); ok && v != "" {
		return v
	}
	return api.ScopeFull
}

func (s *Server) handlePrelogin(w http.ResponseWriter, r *http.Request) {
	var req api.PreloginRequest
	if !readJSON(w, r, &req) {
		return
	}
	email := normEmail(req.Email)
	u, err := s.st.userByEmail(email)
	if errors.Is(err, errNotFound) {
		// Same shape as a real answer, so accounts cannot be enumerated.
		writeJSON(w, http.StatusOK, api.PreloginResponse{KDF: crypto.DefaultKDF, Salt: fakeSalt(s.secret, email)})
		return
	} else if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var p crypto.KDFParams
	if err := json.Unmarshal([]byte(u.KDFParams), &p); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.PreloginResponse{KDF: p, Salt: u.KDFSalt})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req api.RegisterRequest
	if !readJSON(w, r, &req) {
		return
	}
	var inviteHash []byte
	mode := s.registration()
	switch mode {
	case RegistrationClosed:
		writeErr(w, http.StatusForbidden, "registration is closed on this server")
		return
	case RegistrationInvite:
		if strings.TrimSpace(req.InviteCode) == "" {
			writeErr(w, http.StatusForbidden, "registration requires an invite code")
			return
		}
		inviteHash = tokenHash(strings.TrimSpace(req.InviteCode))
	}
	email := normEmail(req.Email)
	if !strings.Contains(email, "@") || len(email) > 254 {
		writeErr(w, http.StatusBadRequest, "invalid email")
		return
	}
	if err := req.KDF.Validate(); err != nil || len(req.Salt) < 16 || len(req.AuthKey) != crypto.KeySize ||
		len(req.EncVaultKey) == 0 || len(req.EncVaultKeyRecovery) == 0 || len(req.RecoveryAuth) != crypto.KeySize {
		writeErr(w, http.StatusBadRequest, "invalid key material")
		return
	}
	kdf, _ := json.Marshal(req.KDF)
	authSalt, recSalt := crypto.RandomBytes(16), crypto.RandomBytes(16)
	status := "active"
	if mode == RegistrationApproval {
		status = "pending"
	}
	_, err := s.st.createUser(userRow{
		Status: status,
		Email:  email, KDFParams: string(kdf), KDFSalt: req.Salt, AuthSalt: authSalt,
		AuthHash: authHash(authSalt, req.AuthKey), EncVaultKey: req.EncVaultKey, EncVaultKeyRecovery: req.EncVaultKeyRecovery,
		RecoverySalt: recSalt, RecoveryHash: authHash(recSalt, req.RecoveryAuth),
	}, inviteHash, s.now())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if status == "pending" {
		writeJSON(w, http.StatusCreated, map[string]string{"status": "pending"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "registered"})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req api.LoginRequest
	if !readJSON(w, r, &req) {
		return
	}
	email := normEmail(req.Email)
	u, err := s.st.userByEmail(email)
	if err != nil || !hmac.Equal(authHash(u.AuthSalt, req.AuthKey), u.AuthHash) {
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if u.Status != "active" {
		writeErr(w, http.StatusForbidden, statusMessage(u.Status))
		return
	}
	lr, err := s.issueLogin(u, req.DeviceName)
	if errors.Is(err, errBadDevice) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.LoginResponse{Token: lr.Token, DeviceID: lr.DeviceID, ExpiresAt: lr.ExpiresAt, EncVaultKey: u.EncVaultKey})
}

var errBadDevice = errors.New("invalid device name")

type loginResult struct {
	Token     string
	DeviceID  string
	ExpiresAt int64
}

// issueLogin registers a device and returns a new bearer token.
func (s *Server) issueLogin(u *userRow, deviceName string) (loginResult, error) {
	name := strings.TrimSpace(deviceName)
	if name == "" || len(name) > 128 {
		return loginResult{}, errBadDevice
	}
	now := s.now()
	deviceID := hex.EncodeToString(crypto.RandomBytes(8))
	if err := s.st.createDevice(u.ID, deviceID, name, now); err != nil {
		return loginResult{}, err
	}
	tok := hex.EncodeToString(crypto.RandomBytes(32))
	exp := now + int64(s.cfg.TokenTTL.Seconds())
	if err := s.st.createToken(tokenHash(tok), u.ID, deviceID, exp); err != nil {
		return loginResult{}, err
	}
	return loginResult{Token: tok, DeviceID: deviceID, ExpiresAt: exp}, nil
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	ds, err := s.st.listDevices(userOf(r))
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := make([]api.Device, 0, len(ds))
	now := s.now()
	for _, d := range ds {
		online := deviceIsOnline(d, now)
		var machine, health map[string]any
		_ = json.Unmarshal([]byte(d.MachineJSON), &machine)
		_ = json.Unmarshal([]byte(d.HealthJSON), &health)
		scope := d.Scope
		if scope == "" {
			scope = api.ScopeFull
		}
		dev := api.Device{
			ID:          d.ID,
			Name:        d.Name,
			Alias:       d.Alias,
			Status:      d.Status,
			LastSeen:    d.LastSeen,
			LastIP:      d.LastIP,
			Online:      online,
			Machine:     machine,
			Health:      health,
			HealthAt:    d.HealthAt,
			Scope:       scope,
			Ephemeral:   d.Ephemeral,
			IdleTTLSecs: d.IdleTTLSecs,
			EnrollKeyID: d.EnrollKeyID,
		}
		if d.Status == "active" {
			b, _ := json.Marshal(s.machineEnv(d.HealthJSON, d.ClientVersion, d.LastIP, d.ID))
			_ = json.Unmarshal(b, &dev.Env)
		}
		out = append(out, dev)
	}
	writeJSON(w, http.StatusOK, out)
}

// putDeviceAlias names one of the user's machines (body {"alias": ...};
// "" clears it). The name of offline machines only is taken over with
// them: the machine continues them (their conversations; they leave the
// list), unless only_if_unused requests a name without any takeover.
func (s *Server) putDeviceAlias(w http.ResponseWriter, r *http.Request, uid int64) {
	var req struct {
		Alias        string `json:"alias"`
		OnlyIfUnused bool   `json:"only_if_unused"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if dev, ok := r.Context().Value(ctxDevice).(string); ok && id == "self" {
		id = dev // a device naming itself
	}
	since := s.now() - int64(onlineWindow.Seconds())
	if err := s.st.setDeviceAlias(uid, id, strings.TrimSpace(req.Alias), since, req.OnlyIfUnused); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.purgeUser(uid) // a machine it took the name of is logged out
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.st.revokeDevice(userOf(r), id); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.purgeUser(userOf(r))
	s.disconnectRelay(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteSelfDevice(w http.ResponseWriter, r *http.Request) {
	uid := userOf(r)
	did := deviceOf(r)
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("ephemeral_only")))
	ephemeralOnly := q == "1" || q == "true"

	tx, err := s.st.db.Begin()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer tx.Rollback()
	var eph int
	var scope string
	if err := tx.QueryRow(`SELECT ephemeral, scope FROM devices WHERE id=? AND user_id=?`, did, uid).Scan(&eph, &scope); errors.Is(err, sql.ErrNoRows) {
		s.writeStoreErr(w, errNotFound)
		return
	} else if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if ephemeralOnly && eph == 0 && scope != api.ScopeWorker {
		writeErr(w, http.StatusConflict, "refusing to deregister non-ephemeral device")
		return
	}
	if _, err := tx.Exec(`DELETE FROM tokens WHERE device_id=? AND user_id=?`, did, uid); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM devices WHERE id=? AND user_id=?`, did, uid); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.purgeUser(uid)
	s.disconnectRelay(did)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeviceHeartbeat(w http.ResponseWriter, r *http.Request) {
	var hb api.DeviceHeartbeat
	_ = json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&hb)
	now := s.now()
	did := deviceOf(r)
	uid := userOf(r)

	// Always update last_seen and clear offline_at on heartbeat so short-TTL
	// ephemeral devices are never falsely reaped while actively heartbeating
	// (authCache throttles touchToken to touchEvery = 5m).
	switch {
	case hb.Machine != nil && hb.Health != nil:
		s.preserveMachineLabelsIfOmitted(did, hb.Machine)
		machine, _ := json.Marshal(hb.Machine)
		health, _ := json.Marshal(hb.Health)
		if len(machine) > 64<<10 {
			machine = []byte("{}")
		}
		if len(health) > 64<<10 {
			health = []byte("{}")
		}
		_, _ = s.st.db.Exec(`UPDATE devices SET machine_json=?, health_json=?, health_at=?, last_seen=?, offline_at=0 WHERE id=?`,
			string(machine), string(health), now, now, did)
	case hb.Machine != nil:
		s.preserveMachineLabelsIfOmitted(did, hb.Machine)
		machine, _ := json.Marshal(hb.Machine)
		if len(machine) > 64<<10 {
			machine = []byte("{}")
		}
		_, _ = s.st.db.Exec(`UPDATE devices SET machine_json=?, health_at=?, last_seen=?, offline_at=0 WHERE id=?`,
			string(machine), now, now, did)
	case hb.Health != nil:
		health, _ := json.Marshal(hb.Health)
		if len(health) > 64<<10 {
			health = []byte("{}")
		}
		_, _ = s.st.db.Exec(`UPDATE devices SET health_json=?, health_at=?, last_seen=?, offline_at=0 WHERE id=?`,
			string(health), now, now, did)
	default:
		_, _ = s.st.db.Exec(`UPDATE devices SET last_seen=?, offline_at=0 WHERE id=?`, now, did)
	}
	s.notifyMachineWait(uid)
	if scopeOf(r) == api.ScopeWorker {
		writeJSON(w, http.StatusOK, api.HeartbeatResponse{})
		return
	}
	revision, _ := s.st.teamRevision(uid)
	writeJSON(w, http.StatusOK, api.HeartbeatResponse{Intents: s.countIntents(uid), TeamRevision: revision})
}

// handleReplaceDevice: this device continues one of the user's offline
// machines (body {"device": id, "alias": name}), one the server cannot
// find by name: this machine before its disk was reset (same host name),
// or the name the client makes from a host name. The old device is logged
// out and leaves the list; its conversations count as this device's.
func (s *Server) handleReplaceDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device string `json:"device"`
		Alias  string `json:"alias"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	since := s.now() - int64(onlineWindow.Seconds())
	if err := s.st.replaceDevice(userOf(r), deviceOf(r), strings.TrimSpace(req.Device), strings.TrimSpace(req.Alias), since); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.purgeUser(userOf(r))
	w.WriteHeader(http.StatusNoContent)
}

// statusMessage explains why an account that is not active cannot log in.
func statusMessage(status string) string {
	if status == "pending" {
		return "account waiting for the server admin's approval; try again once it is approved"
	}
	return "account disabled by the server admin"
}

// onlineWindow: a device counts as online when it was seen this recently.
// Daemons heartbeat every minute; last_seen is written at most every
// touchEvery (5 min), so the window allows for that.
const onlineWindow = 3 * touchEvery

// handleDeviceOffline: the daemon signs off on a graceful stop, so other
// machines restore its conversations right away. The next request from the
// device marks it online again.
func (s *Server) handleDeviceOffline(w http.ResponseWriter, r *http.Request) {
	did := deviceOf(r)
	if _, err := s.st.db.Exec(`UPDATE devices SET offline_at=? WHERE id=?`, s.now(), did); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.retouchDevice(did)
	w.WriteHeader(http.StatusNoContent)
}
