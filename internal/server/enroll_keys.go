package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

const (
	workerEnrollDefaultTTL = 7 * 86400
	workerEnrollMaxTTL     = 30 * 86400
	fullEnrollDefaultTTL   = 1800
	fullEnrollMaxTTL       = 86400
	defaultIdleTTLSecs     = 300
	minIdleTTLSecs         = 5
	maxIdleTTLSecs         = 7 * 86400
	maxAccountSSHKeys      = 128
	maxEnrollTags          = 32
	maxWaitPollSecs        = 30
)

var (
	enrollTagRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)
	enrollNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,62}$`)
)

// waitHub broadcasts device readiness events (enroll, heartbeat, relay connect)
// to concurrent GET /v1/machines/wait callers for the same account.
type waitHub struct {
	mu      sync.Mutex
	waiters map[int64]map[chan struct{}]struct{}
}

func newWaitHub() *waitHub {
	return &waitHub{waiters: map[int64]map[chan struct{}]struct{}{}}
}

func (h *waitHub) subscribe(uid int64) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	m := h.waiters[uid]
	if m == nil {
		m = map[chan struct{}]struct{}{}
		h.waiters[uid] = m
	}
	m[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if m := h.waiters[uid]; m != nil {
			delete(m, ch)
			if len(m) == 0 {
				delete(h.waiters, uid)
			}
		}
		h.mu.Unlock()
	}
}

func (h *waitHub) notify(uid int64) {
	h.mu.Lock()
	for ch := range h.waiters[uid] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	h.mu.Unlock()
}

func (s *Server) notifyMachineWait(uid int64) {
	if s.waiters != nil {
		s.waiters.notify(uid)
	}
}

func deviceIsOnline(d deviceRow, now int64) bool {
	if d.Status != "active" || d.OfflineAt != 0 {
		return false
	}
	win := int64(onlineWindow.Seconds())
	if d.Ephemeral && d.IdleTTLSecs > 0 && int64(d.IdleTTLSecs) < win {
		win = int64(d.IdleTTLSecs)
	}
	return d.LastSeen >= now-win
}

func normalizeTags(raw []string) ([]string, error) {
	if len(raw) > maxEnrollTags {
		return nil, fmt.Errorf("too many tags (max %d)", maxEnrollTags)
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, r := range raw {
		t := strings.ToLower(strings.TrimSpace(r))
		if !enrollTagRE.MatchString(t) {
			return nil, fmt.Errorf("invalid tag %q", r)
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out, nil
}

func mergeTags(lists ...[]string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, list := range lists {
		for _, r := range list {
			t := strings.ToLower(strings.TrimSpace(r))
			if t == "" {
				continue
			}
			if _, ok := seen[t]; ok {
				continue
			}
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

func extractMachineLabels(machine map[string]any) []string {
	if machine == nil {
		return nil
	}
	facts, ok := machine["facts"].(map[string]any)
	if !ok || facts == nil {
		return nil
	}
	switch v := facts["labels"].(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func machineHasLabelsField(machine map[string]any) bool {
	if machine == nil {
		return false
	}
	facts, ok := machine["facts"].(map[string]any)
	if !ok || facts == nil {
		return false
	}
	_, exists := facts["labels"]
	return exists
}

// preserveMachineLabelsIfOmitted keeps previously recorded facts.labels (such as
// enrollment-key inherited tags) when a heartbeat sends machine metadata without
// a facts.labels field.
func (s *Server) preserveMachineLabelsIfOmitted(did string, machine map[string]any) {
	if machine == nil || machineHasLabelsField(machine) {
		return
	}
	var existingJSON string
	if err := s.st.rdb.QueryRow(`SELECT machine_json FROM devices WHERE id=?`, did).Scan(&existingJSON); err != nil {
		return
	}
	var existing map[string]any
	if err := json.Unmarshal([]byte(existingJSON), &existing); err != nil {
		return
	}
	labels := extractMachineLabels(existing)
	if len(labels) == 0 {
		return
	}
	facts, ok := machine["facts"].(map[string]any)
	if !ok || facts == nil {
		facts = map[string]any{}
		machine["facts"] = facts
	}
	facts["labels"] = labels
}

func extractWorkerSSHEndpoint(machine map[string]any) *api.WorkerSSHEndpoint {
	if machine == nil {
		return nil
	}
	raw, ok := machine["ssh"]
	if !ok || raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var ep api.WorkerSSHEndpoint
	if err := json.Unmarshal(b, &ep); err != nil {
		return nil
	}
	if ep.Port <= 0 && ep.Address == "" && len(ep.Addresses) == 0 {
		return nil
	}
	return &ep
}

func validateAccountSSHKeys(keys []api.AccountSSHKey) ([]api.AccountSSHKey, error) {
	if len(keys) > maxAccountSSHKeys {
		return nil, fmt.Errorf("too many SSH keys (max %d)", maxAccountSSHKeys)
	}
	out := make([]api.AccountSSHKey, 0, len(keys))
	for i, k := range keys {
		line := strings.TrimSpace(k.Key)
		if line == "" {
			return nil, fmt.Errorf("SSH key #%d is empty", i+1)
		}
		if len(line) > 16384 {
			return nil, fmt.Errorf("SSH key #%d is too large", i+1)
		}
		if strings.ContainsAny(line, "\r\n") {
			return nil, fmt.Errorf("SSH key #%d must be a single line", i+1)
		}
		if len(strings.Fields(line)) < 2 {
			return nil, fmt.Errorf("SSH key #%d is not a valid public key", i+1)
		}
		k.Key = line
		k.Name = strings.TrimSpace(k.Name)
		k.ID = strings.TrimSpace(k.ID)
		out = append(out, k)
	}
	return out, nil
}

func (s *store) upsertAccountSSHKeysTx(tx *txx, uid int64, keys []api.AccountSSHKey, now int64) error {
	if keys == nil {
		keys = []api.AccountSSHKey{}
	}
	b, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO account_ssh_keys(user_id, keys_json, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET keys_json=excluded.keys_json, updated_at=excluded.updated_at`,
		uid, string(b), now)
	return err
}

func (s *store) upsertAccountSSHKeys(uid int64, keys []api.AccountSSHKey, now int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.upsertAccountSSHKeysTx(tx, uid, keys, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) getAccountSSHKeys(uid int64) ([]api.AccountSSHKey, error) {
	var raw string
	err := s.rdb.QueryRow(`SELECT keys_json FROM account_ssh_keys WHERE user_id=?`, uid).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []api.AccountSSHKey{}, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []api.AccountSSHKey
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return []api.AccountSSHKey{}, nil
	}
	if keys == nil {
		keys = []api.AccountSSHKey{}
	}
	return keys, nil
}

func (s *Server) handlePutAccountSSHKeys(w http.ResponseWriter, r *http.Request) {
	var req api.AccountSSHKeysPayload
	if !readJSON(w, r, &req) {
		return
	}
	keys, err := validateAccountSSHKeys(req.Keys)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.st.upsertAccountSSHKeys(userOf(r), keys, s.now()); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetAccountSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.st.getAccountSSHKeys(userOf(r))
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.AccountSSHKeysPayload{Keys: keys})
}

func (s *Server) handleCreateEnrollKey(w http.ResponseWriter, r *http.Request) {
	var req api.CreateEnrollKeyRequest
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.AuthHash) != sha256.Size {
		writeErr(w, http.StatusBadRequest, "invalid auth_hash")
		return
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = api.ScopeWorker
	}
	if scope != api.ScopeWorker && scope != api.ScopeFull {
		writeErr(w, http.StatusBadRequest, "scope must be \"worker\" or \"full\"")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name != "" && !enrollNameRE.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "invalid enrollment key name")
		return
	}

	var ttl int64
	var idleTTL int
	var encVaultKey []byte
	switch scope {
	case api.ScopeWorker:
		if len(req.EncVaultKey) > 0 {
			writeErr(w, http.StatusBadRequest, "worker enrollment keys must not include enc_vault_key")
			return
		}
		ttl = req.TTLSecs
		if ttl == 0 {
			ttl = workerEnrollDefaultTTL
		}
		if ttl < 0 || ttl > workerEnrollMaxTTL {
			writeErr(w, http.StatusBadRequest, "ttl_secs out of range for worker scope")
			return
		}
		if req.Ephemeral {
			idleTTL = req.IdleTTLSecs
			if idleTTL == 0 {
				idleTTL = defaultIdleTTLSecs
			}
			if idleTTL < minIdleTTLSecs || idleTTL > maxIdleTTLSecs {
				writeErr(w, http.StatusBadRequest, "idle_ttl_secs must be between 5 and 604800")
				return
			}
		} else if req.IdleTTLSecs < 0 {
			writeErr(w, http.StatusBadRequest, "invalid idle_ttl_secs")
			return
		}
	case api.ScopeFull:
		if len(req.EncVaultKey) < 40 || len(req.EncVaultKey) > 1024 {
			writeErr(w, http.StatusBadRequest, "full enrollment keys require valid enc_vault_key")
			return
		}
		encVaultKey = req.EncVaultKey
		ttl = req.TTLSecs
		if ttl == 0 {
			ttl = fullEnrollDefaultTTL
		}
		if ttl < 0 || ttl > fullEnrollMaxTTL {
			writeErr(w, http.StatusBadRequest, "ttl_secs out of range for full scope")
			return
		}
		if req.Ephemeral {
			idleTTL = req.IdleTTLSecs
			if idleTTL == 0 {
				idleTTL = defaultIdleTTLSecs
			}
			if idleTTL < minIdleTTLSecs || idleTTL > maxIdleTTLSecs {
				writeErr(w, http.StatusBadRequest, "idle_ttl_secs must be between 5 and 604800")
				return
			}
		} else if req.IdleTTLSecs < 0 {
			writeErr(w, http.StatusBadRequest, "invalid idle_ttl_secs")
			return
		}
	}

	if req.MaxUses < 0 {
		writeErr(w, http.StatusBadRequest, "max_uses must be >= 0")
		return
	}
	tags, err := normalizeTags(req.Tags)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var sshKeys []api.AccountSSHKey
	if len(req.SSHKeys) > 0 {
		sshKeys, err = validateAccountSSHKeys(req.SSHKeys)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	id := strings.TrimSpace(req.ID)
	if id != "" {
		if !installIDRE.MatchString(id) {
			writeErr(w, http.StatusBadRequest, "invalid enrollment key id")
			return
		}
	} else {
		id = hex.EncodeToString(crypto.RandomBytes(8))
	}

	uid := userOf(r)
	now := s.now()
	expiresAt := now + ttl
	tagsJSON, _ := json.Marshal(tags)
	if len(tags) == 0 {
		tagsJSON = []byte("[]")
	}

	tx, err := s.st.db.Begin()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer tx.Rollback()
	if name != "" {
		var existing int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM enroll_keys WHERE user_id=? AND name=? AND revoked_at=0 AND expires_at>?`,
			uid, name, now).Scan(&existing); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if existing > 0 {
			writeErr(w, http.StatusConflict, "an active enrollment key with that name already exists")
			return
		}
	}
	var encArg any
	if len(encVaultKey) > 0 {
		encArg = encVaultKey
	}
	_, err = tx.Exec(`INSERT INTO enroll_keys(id, user_id, name, auth_hash, scope, ephemeral, idle_ttl_secs, tags_json, max_uses, used_count, enc_vault_key, created_at, expires_at, revoked_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, 0)`,
		id, uid, name, req.AuthHash, scope, boolInt(req.Ephemeral), idleTTL, string(tagsJSON), req.MaxUses, encArg, now, expiresAt)
	if err != nil {
		if isUnique(err) {
			writeErr(w, http.StatusConflict, "enrollment key id already exists")
			return
		}
		s.writeStoreErr(w, err)
		return
	}
	if len(sshKeys) > 0 {
		if err := s.st.upsertAccountSSHKeysTx(tx, uid, sshKeys, now); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		s.writeStoreErr(w, err)
		return
	}

	email, _ := s.st.emailOf(uid)
	writeJSON(w, http.StatusCreated, api.CreateEnrollKeyResponse{
		EnrollKey: api.EnrollKey{
			ID:          id,
			Name:        name,
			Scope:       scope,
			Ephemeral:   req.Ephemeral,
			IdleTTLSecs: idleTTL,
			Tags:        tags,
			MaxUses:     req.MaxUses,
			UsedCount:   0,
			CreatedAt:   now,
			ExpiresAt:   expiresAt,
			RevokedAt:   0,
		},
		Email: email,
	})
}

func (s *Server) handleListEnrollKeys(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.rdb.Query(`SELECT id, name, scope, ephemeral, idle_ttl_secs, tags_json, max_uses, used_count, created_at, expires_at, revoked_at
		FROM enroll_keys WHERE user_id=? ORDER BY created_at DESC, id DESC`, userOf(r))
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer rows.Close()
	out := []api.EnrollKey{}
	for rows.Next() {
		var k api.EnrollKey
		var eph int
		var tagsJSON string
		if err := rows.Scan(&k.ID, &k.Name, &k.Scope, &eph, &k.IdleTTLSecs, &tagsJSON, &k.MaxUses, &k.UsedCount, &k.CreatedAt, &k.ExpiresAt, &k.RevokedAt); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		k.Ephemeral = eph != 0
		_ = json.Unmarshal([]byte(tagsJSON), &k.Tags)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRevokeEnrollKey(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.PathValue("ref"))
	if ref == "" {
		writeErr(w, http.StatusBadRequest, "missing enrollment key reference")
		return
	}
	uid := userOf(r)
	now := s.now()
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("revoke_devices")))
	revokeDevices := q == "1" || q == "true"

	tx, err := s.st.db.Begin()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer tx.Rollback()

	var keyID string
	err = tx.QueryRow(`SELECT id FROM enroll_keys WHERE user_id=? AND (id=? OR name=?) ORDER BY revoked_at ASC, created_at DESC LIMIT 1`,
		uid, ref, ref).Scan(&keyID)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "enrollment key not found")
		return
	} else if err != nil {
		s.writeStoreErr(w, err)
		return
	}

	if _, err := tx.Exec(`UPDATE enroll_keys SET revoked_at=? WHERE id=? AND user_id=? AND revoked_at=0`, now, keyID, uid); err != nil {
		s.writeStoreErr(w, err)
		return
	}

	var devIDs []string
	var revoked int64
	if revokeDevices {
		rows, err := tx.Query(`SELECT id FROM devices WHERE user_id=? AND enroll_key_id=?`, uid, keyID)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		for rows.Next() {
			var did string
			if err := rows.Scan(&did); err != nil {
				rows.Close()
				s.writeStoreErr(w, err)
				return
			}
			devIDs = append(devIDs, did)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if _, err := tx.Exec(`DELETE FROM tokens WHERE device_id IN (SELECT id FROM devices WHERE user_id=? AND enroll_key_id=?)`, uid, keyID); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		res, err := tx.Exec(`DELETE FROM devices WHERE user_id=? AND enroll_key_id=?`, uid, keyID)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		revoked, _ = res.RowsAffected()
	}

	if err := tx.Commit(); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if revokeDevices {
		s.auth.purgeUser(uid)
		for _, did := range devIDs {
			s.disconnectRelay(did)
		}
	}
	writeJSON(w, http.StatusOK, api.RevokeEnrollKeyResponse{ID: keyID, DevicesRevoked: int(revoked)})
}

type enrollKeyRow struct {
	ID          string
	UserID      int64
	Name        string
	AuthHash    []byte
	Scope       string
	Ephemeral   bool
	IdleTTLSecs int
	TagsJSON    string
	MaxUses     int
	UsedCount   int
	EncVaultKey []byte
	CreatedAt   int64
	ExpiresAt   int64
	RevokedAt   int64
}

func (s *Server) handleEnrollLogin(w http.ResponseWriter, r *http.Request) {
	var req api.EnrollLoginRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !installIDRE.MatchString(req.ID) || len(req.Auth) != sha256.Size {
		writeErr(w, http.StatusUnauthorized, "invalid enrollment key")
		return
	}
	deviceName := strings.TrimSpace(req.DeviceName)
	if deviceName == "" || len(deviceName) > 128 {
		writeErr(w, http.StatusBadRequest, errBadDevice.Error())
		return
	}
	alias := strings.TrimSpace(req.Alias)
	if alias != "" && !aliasRE.MatchString(alias) {
		writeErr(w, http.StatusBadRequest, "invalid alias: a name is 1-63 letters, digits, '.', '_' or '-'")
		return
	}
	reqTags, err := normalizeTags(req.Tags)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.IdleTTLSecs < 0 || (req.IdleTTLSecs > 0 && (req.IdleTTLSecs < minIdleTTLSecs || req.IdleTTLSecs > maxIdleTTLSecs)) {
		writeErr(w, http.StatusBadRequest, "idle_ttl_secs must be between 5 and 604800")
		return
	}

	var k enrollKeyRow
	var eph int
	err = s.st.rdb.QueryRow(`SELECT id, user_id, name, auth_hash, scope, ephemeral, idle_ttl_secs, tags_json, max_uses, used_count, enc_vault_key, created_at, expires_at, revoked_at
		FROM enroll_keys WHERE id=?`, req.ID).Scan(
		&k.ID, &k.UserID, &k.Name, &k.AuthHash, &k.Scope, &eph, &k.IdleTTLSecs,
		&k.TagsJSON, &k.MaxUses, &k.UsedCount, &k.EncVaultKey, &k.CreatedAt, &k.ExpiresAt, &k.RevokedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusUnauthorized, "invalid enrollment key")
		return
	} else if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	k.Ephemeral = eph != 0
	if !hmac.Equal(installAuthHash(req.Auth), k.AuthHash) {
		writeErr(w, http.StatusUnauthorized, "invalid enrollment key")
		return
	}
	u, err := s.st.userByID(k.UserID)
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusUnauthorized, "invalid enrollment key")
		return
	} else if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if u.Status != "active" {
		writeErr(w, http.StatusForbidden, statusMessage(u.Status))
		return
	}

	now := s.now()
	if k.RevokedAt > 0 || k.ExpiresAt <= now {
		writeErr(w, http.StatusGone, "enrollment key exhausted, expired, or revoked")
		return
	}

	scope := k.Scope
	if scope == "" {
		scope = api.ScopeWorker
	}
	var idleTTL int
	if k.Ephemeral {
		if req.IdleTTLSecs > 0 {
			idleTTL = req.IdleTTLSecs
		} else if k.IdleTTLSecs > 0 {
			idleTTL = k.IdleTTLSecs
		} else {
			idleTTL = defaultIdleTTLSecs
		}
	}

	var keyTags []string
	_ = json.Unmarshal([]byte(k.TagsJSON), &keyTags)
	machine := make(map[string]any, len(req.Machine)+1)
	for mk, mv := range req.Machine {
		machine[mk] = mv
	}
	existingLabels := extractMachineLabels(machine)
	mergedTags := mergeTags(keyTags, reqTags, existingLabels)
	if len(mergedTags) > 0 {
		facts := map[string]any{}
		if rawFacts, ok := machine["facts"].(map[string]any); ok && rawFacts != nil {
			for fk, fv := range rawFacts {
				facts[fk] = fv
			}
		}
		facts["labels"] = mergedTags
		machine["facts"] = facts
	}

	machineBytes := []byte("{}")
	if len(machine) > 0 {
		if b, err := json.Marshal(machine); err == nil && len(b) <= 64<<10 {
			machineBytes = b
		}
	}
	healthBytes := []byte("{}")
	if req.Health != nil {
		if b, err := json.Marshal(req.Health); err == nil && len(b) <= 64<<10 {
			healthBytes = b
		}
	}
	var healthAt int64
	if req.Machine != nil || req.Health != nil {
		healthAt = now
	}

	deviceID := hex.EncodeToString(crypto.RandomBytes(8))
	tok := hex.EncodeToString(crypto.RandomBytes(32))
	exp := now + int64(s.cfg.TokenTTL.Seconds())

	tx, err := s.st.db.Begin()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer tx.Rollback()

	// Atomic usage increment enforces max_uses under concurrent enrollment.
	// Acquire the enroll_keys row lock before locking users/devices so
	// concurrent enrollments (with or without alias) lock in a consistent order.
	res, err := tx.Exec(`UPDATE enroll_keys
		SET used_count = used_count + 1
		WHERE id = ? AND revoked_at = 0 AND expires_at > ? AND (max_uses = 0 OR used_count < max_uses)`,
		k.ID, now)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeErr(w, http.StatusGone, "enrollment key exhausted, expired, or revoked")
		return
	}

	if alias != "" {
		if err := lockDeviceNames(tx, u.ID); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}

	// Smooth alias takeover (RFC 7.3): reclaim aliases held by offline devices or
	// stale ephemeral devices without failing.
	var removedOldIDs []string
	if alias != "" {
		type holder struct {
			id          string
			name        string
			alias       string
			lastSeen    int64
			offlineAt   int64
			ephemeral   bool
			idleTTLSecs int
		}
		rows, err := tx.Query(`SELECT id, name, alias, last_seen, offline_at, ephemeral, idle_ttl_secs
			FROM devices WHERE user_id=? AND status='active' AND (alias=? OR (alias='' AND name=?))`,
			u.ID, alias, alias)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		var holders []holder
		for rows.Next() {
			var h holder
			var hEph int
			if err := rows.Scan(&h.id, &h.name, &h.alias, &h.lastSeen, &h.offlineAt, &hEph, &h.idleTTLSecs); err != nil {
				rows.Close()
				s.writeStoreErr(w, err)
				return
			}
			h.ephemeral = hEph != 0
			holders = append(holders, h)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			s.writeStoreErr(w, err)
			return
		}

		onlineSince := now - int64(onlineWindow.Seconds())
		for _, h := range holders {
			reclaimable := h.offlineAt > 0 || h.lastSeen < onlineSince
			if !reclaimable && h.ephemeral {
				ttl := h.idleTTLSecs
				if ttl <= 0 {
					ttl = idleTTL
				}
				if ttl > 0 && h.lastSeen < now-int64(ttl) {
					reclaimable = true
				}
			}
			if !reclaimable {
				writeErr(w, http.StatusConflict, errAliasTaken.Error())
				return
			}
		}
		for _, h := range holders {
			if h.ephemeral {
				if _, err := tx.Exec(`DELETE FROM tokens WHERE device_id=?`, h.id); err != nil {
					s.writeStoreErr(w, err)
					return
				}
				if _, err := tx.Exec(`DELETE FROM devices WHERE user_id=? AND id=?`, u.ID, h.id); err != nil {
					s.writeStoreErr(w, err)
					return
				}
				removedOldIDs = append(removedOldIDs, h.id)
			} else if h.alias == alias && h.name != alias {
				if _, err := tx.Exec(`UPDATE devices SET alias='' WHERE user_id=? AND id=?`, u.ID, h.id); err != nil {
					s.writeStoreErr(w, err)
					return
				}
			} else {
				if err := inheritTx(tx, u.ID, deviceID, h.id); err != nil {
					s.writeStoreErr(w, err)
					return
				}
				removedOldIDs = append(removedOldIDs, h.id)
			}
		}
	}

	if _, err := tx.Exec(`INSERT INTO devices(id, user_id, name, alias, status, created_at, last_seen, machine_json, health_json, health_at, scope, ephemeral, idle_ttl_secs, enroll_key_id)
		VALUES(?, ?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		deviceID, u.ID, deviceName, alias, now, now, string(machineBytes), string(healthBytes), healthAt,
		scope, boolInt(k.Ephemeral), idleTTL, k.ID); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if _, err := tx.Exec(`INSERT INTO tokens(token_hash, user_id, device_id, expires_at) VALUES(?, ?, ?, ?)`,
		tokenHash(tok), u.ID, deviceID, exp); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.writeStoreErr(w, err)
		return
	}

	if len(removedOldIDs) > 0 {
		s.auth.purgeUser(u.ID)
		for _, oldID := range removedOldIDs {
			s.disconnectRelay(oldID)
		}
	}
	s.notifyMachineWait(u.ID)

	sshKeys, _ := s.st.getAccountSSHKeys(u.ID)
	var encVaultKeyInstall []byte
	if scope == api.ScopeFull {
		encVaultKeyInstall = k.EncVaultKey
	}
	writeJSON(w, http.StatusOK, api.EnrollLoginResponse{
		Token:              tok,
		DeviceID:           deviceID,
		Email:              u.Email,
		Scope:              scope,
		Ephemeral:          k.Ephemeral,
		IdleTTLSecs:        idleTTL,
		Alias:              alias,
		Tags:               mergedTags,
		ExpiresAt:          exp,
		EncVaultKeyInstall: encVaultKeyInstall,
		SSHKeys:            sshKeys,
	})
}

func (s *Server) findReadyMachine(uid int64, tag, alias string) (*api.MachineWaitResponse, error) {
	ds, err := s.st.listDevices(uid)
	if err != nil {
		return nil, err
	}
	now := s.now()
	wantTag := strings.ToLower(strings.TrimSpace(tag))
	wantAlias := strings.TrimSpace(alias)

	var best *api.MachineWaitResponse
	var bestSeen int64 = -1

	for _, d := range ds {
		if !deviceIsOnline(d, now) {
			continue
		}
		if wantAlias != "" && d.Alias != wantAlias && d.Name != wantAlias {
			continue
		}
		var machine, health map[string]any
		_ = json.Unmarshal([]byte(d.MachineJSON), &machine)
		_ = json.Unmarshal([]byte(d.HealthJSON), &health)
		tags := extractMachineLabels(machine)
		if wantTag != "" {
			matched := false
			for _, t := range tags {
				if strings.ToLower(t) == wantTag {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}

		sshEp := extractWorkerSSHEndpoint(machine)
		relayed := s.relayConnected(d.ID)
		sshAnswers := false
		if hs, ok := health["ssh"].(map[string]any); ok {
			sshAnswers, _ = hs["answers"].(bool)
		}
		scope := d.Scope
		if scope == "" {
			scope = api.ScopeFull
		}
		if scope == api.ScopeWorker {
			if (sshEp == nil || sshEp.Port <= 0) && !sshAnswers {
				continue
			}
		}

		if d.LastSeen >= bestSeen {
			bestSeen = d.LastSeen
			dev := api.Device{
				ID:          d.ID,
				Name:        d.Name,
				Alias:       d.Alias,
				Status:      d.Status,
				LastSeen:    d.LastSeen,
				LastIP:      d.LastIP,
				Online:      true,
				Machine:     machine,
				Health:      health,
				HealthAt:    d.HealthAt,
				Scope:       scope,
				Ephemeral:   d.Ephemeral,
				IdleTTLSecs: d.IdleTTLSecs,
				EnrollKeyID: d.EnrollKeyID,
			}
			resp := &api.MachineWaitResponse{
				Device:  dev,
				Alias:   d.Alias,
				Relayed: relayed,
				Tags:    tags,
			}
			if sshEp != nil {
				resp.Address = sshEp.Address
				resp.Addresses = sshEp.Addresses
				resp.Port = sshEp.Port
				resp.User = sshEp.User
				resp.HostKey = sshEp.HostKey
			}
			best = resp
		}
	}
	return best, nil
}

func (s *Server) handleMachineWait(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tag := strings.TrimSpace(q.Get("tag"))
	alias := strings.TrimSpace(q.Get("alias"))
	timeout := maxWaitPollSecs
	if raw := strings.TrimSpace(q.Get("timeout")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "invalid timeout")
			return
		}
		timeout = n
	}
	if timeout > maxWaitPollSecs {
		timeout = maxWaitPollSecs
	}

	uid := userOf(r)
	ch, unsub := s.waiters.subscribe(uid)
	defer unsub()

	resp, err := s.findReadyMachine(uid, tag, alias)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if resp != nil {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if timeout == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	deadline := time.NewTimer(time.Duration(timeout) * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			if resp, err := s.findReadyMachine(uid, tag, alias); err == nil && resp != nil {
				writeJSON(w, http.StatusOK, resp)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case <-ch:
			resp, err := s.findReadyMachine(uid, tag, alias)
			if err != nil {
				s.writeStoreErr(w, err)
				return
			}
			if resp != nil {
				writeJSON(w, http.StatusOK, resp)
				return
			}
		case <-tick.C:
			resp, err := s.findReadyMachine(uid, tag, alias)
			if err != nil {
				s.writeStoreErr(w, err)
				return
			}
			if resp != nil {
				writeJSON(w, http.StatusOK, resp)
				return
			}
		}
	}
}
