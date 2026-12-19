package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

const (
	defaultUUAPProdURL       = "https://uuap.baidu.com/session/validate"
	defaultUUAPBetaURL       = "https://itebeta.baidu.com/session/validate"
	aigateJWTClockSkew int64 = 30
)

func (s *Server) aigateApiGoEnabled() bool {
	return s.cfg.AIGateAppKey != "" && s.cfg.AIGateSecretKey != ""
}

func (s *Server) aigateEnabled() bool {
	return s.aigateApiGoEnabled() || s.cfg.AIGateGatewayKey != ""
}

type aigateJWTClaims struct {
	PToken     string `json:"pToken"`
	SToken     string `json:"sToken"`
	Iss        string `json:"iss"`
	FromAppKey string `json:"fromAppKey"`
	Exp        int64  `json:"exp"`
	Iat        int64  `json:"iat"`
}

type uuapUser struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email"`
}

func validAIGateEmail(email string) bool {
	if email == "" || len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email
}

func verifyApiGoJWT(authHeader, secretKey string, now int64) (*aigateJWTClaims, error) {
	raw := strings.TrimSpace(authHeader)
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "Bearer ") {
		raw = strings.TrimSpace(raw[7:])
	}
	if raw == "" {
		return nil, errors.New("missing authorization token")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, errors.New("malformed JWT")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("invalid JWT header encoding")
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "HS256" {
		return nil, errors.New("unsupported JWT algorithm")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("invalid JWT signature encoding")
	}
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(parts[0]))
	mac.Write([]byte("."))
	mac.Write([]byte(parts[1]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, errors.New("invalid JWT signature")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("invalid JWT payload encoding")
	}
	var claims aigateJWTClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, errors.New("invalid JWT claims")
	}
	if claims.Iss != "uuap" {
		return nil, errors.New("unexpected JWT issuer")
	}
	if strings.TrimSpace(claims.PToken) == "" || strings.TrimSpace(claims.SToken) == "" {
		return nil, errors.New("missing UUAP tokens in JWT")
	}
	if claims.Exp <= 0 || now > claims.Exp+aigateJWTClockSkew {
		return nil, errors.New("JWT expired")
	}
	if claims.Iat > 0 && claims.Iat > now+aigateJWTClockSkew {
		return nil, errors.New("JWT issued in the future")
	}
	return &claims, nil
}

func uuapValidateSign(params map[string]string, secretKey string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "sign" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(params[k])
	}
	b.WriteString(secretKey)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func (s *Server) validateUUAPSession(ctx context.Context, pToken, sToken string) (*uuapUser, error) {
	params := map[string]string{
		"apiToken":  "true",
		"appKey":    s.cfg.AIGateAppKey,
		"pToken":    pToken,
		"sRandom":   hex.EncodeToString(crypto.RandomBytes(16)),
		"sToken":    sToken,
		"timestamp": strconv.FormatInt(s.now(), 10),
	}
	sign := uuapValidateSign(params, s.cfg.AIGateSecretKey)
	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}
	form.Set("sign", sign)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.aigateUUAPURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.uuapClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("UUAP validate HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code   int       `json:"code"`
		Result *uuapUser `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return nil, err
	}
	if out.Code != 200 || out.Result == nil || strings.TrimSpace(out.Result.Username) == "" {
		return nil, fmt.Errorf("UUAP validate code=%d", out.Code)
	}
	return out.Result, nil
}

func (s *Server) verifyAIGateIdentity(r *http.Request) (subject, email string, status int, msg string) {
	if s.aigateApiGoEnabled() {
		claims, err := verifyApiGoJWT(r.Header.Get("Authorization"), s.cfg.AIGateSecretKey, s.now())
		if err != nil {
			return "", "", http.StatusForbidden, "trusted personal gateway required"
		}
		u, err := s.validateUUAPSession(r.Context(), claims.PToken, claims.SToken)
		if err != nil {
			return "", "", http.StatusForbidden, "UUAP session validation failed"
		}
		subject = strings.ToLower(strings.TrimSpace(u.Username))
		if subject == "" || len(subject) > 256 {
			return "", "", http.StatusForbidden, "invalid UUAP account identity"
		}
		email = normEmail(u.Email)
		if !validAIGateEmail(email) {
			if s.cfg.AIGateEmailDomain == "" {
				return "", "", http.StatusForbidden, "UUAP account has no verified email"
			}
			email = normEmail(subject + "@" + s.cfg.AIGateEmailDomain)
			if !validAIGateEmail(email) {
				return "", "", http.StatusForbidden, "invalid UUAP account identity"
			}
		}
		return subject, email, 0, ""
	}
	if !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.AIGateGatewayKey)) || r.Header.Get("X-Hearth-Identity-Type") != "PERSONAL" {
		return "", "", http.StatusForbidden, "trusted personal gateway required"
	}
	email = normEmail(r.Header.Get("X-Hearth-Email"))
	subject = strings.TrimSpace(r.Header.Get("X-Hearth-Subject"))
	if !validAIGateEmail(email) || subject == "" || len(subject) > 256 {
		return "", "", http.StatusBadRequest, "invalid gateway identity"
	}
	return subject, email, 0, ""
}

// The ingress authenticates the caller via ApiGo Skill auth (HS256 JWT +
// UUAP /session/validate) or legacy shared-key headers.
func (s *Server) aigateAttest(w http.ResponseWriter, r *http.Request) {
	subject, email, status, msg := s.verifyAIGateIdentity(r)
	if status != 0 {
		writeErr(w, status, msg)
		return
	}
	var q struct {
		Challenge string `json:"challenge"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		writeErr(w, 400, "invalid JSON body")
		return
	}
	b, err := hex.DecodeString(q.Challenge)
	if err != nil || len(b) != 32 {
		writeErr(w, 400, "invalid challenge")
		return
	}
	if _, err = s.st.db.Exec("DELETE FROM aigate_grants WHERE expires_at<=?", s.now()); err == nil {
		_, err = s.st.db.Exec("INSERT INTO aigate_grants(challenge,subject,email,expires_at) VALUES(?,?,?,?)", q.Challenge, subject, email, s.now()+300)
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"email": email})
}

// Complete proof of gateway identity, account ownership, binding and device
// issuance in one transaction. A failed attempt leaves the local login and
// the one-time install credential usable.
func (s *Server) aigateSession(w http.ResponseWriter, r *http.Request) {
	var q api.AIGateSessionRequest
	if !readJSON(w, r, &q) {
		return
	}
	if len(q.Verifier) != 64 || len(q.DeviceName) > 128 || strings.TrimSpace(q.DeviceName) == "" ||
		(q.BootstrapKey != nil && len(q.BootstrapKey) != crypto.KeySize) ||
		(q.ResetVault && (len(q.BootstrapKey) != crypto.KeySize || q.InstallID != "")) {
		writeErr(w, 400, "invalid login request")
		return
	}
	tx, err := s.st.db.Begin()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer tx.Rollback()
	now := s.now()
	challenge := hex.EncodeToString(tokenHash(q.Verifier))
	var email, subject string
	err = tx.QueryRow("SELECT email,subject FROM aigate_grants WHERE challenge=? AND expires_at>?"+s.st.d.forUpdate(), challenge, now).Scan(&email, &subject)
	if errors.Is(err, sql.ErrNoRows) || err == nil && email != normEmail(q.Email) {
		writeErr(w, 403, "missing, expired or mismatched gateway identity")
		return
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}

	var uid int64
	var salt, hash, wrapped, identityWrapped, identitySalt, identityHash []byte
	var identityDisabled int
	newUser := false
	err = tx.QueryRow("SELECT id,auth_salt,auth_hash,enc_vault_key,enc_vault_key_identity,identity_salt,identity_hash,identity_disabled FROM users WHERE email=? AND status='active'"+s.st.d.forUpdate(), email).Scan(&uid, &salt, &hash, &wrapped, &identityWrapped, &identitySalt, &identityHash, &identityDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		if len(q.BootstrapKey) != crypto.KeySize {
			writeErr(w, http.StatusPreconditionRequired, "first AIGate login needs a bootstrap key")
			return
		}
		uid, salt, hash, identityWrapped, err = s.createAIGateUser(tx, email, subject, now)
		newUser = true
		if err != nil {
			if isUnique(err) {
				writeErr(w, http.StatusConflict, "AIGate identity is already bound to another Hearth account")
				return
			}
			s.writeStoreErr(w, err)
			return
		}
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if q.ResetVault && identityDisabled != 0 {
		writeErr(w, http.StatusForbidden, "identity vault reset is disabled for this account")
		return
	}
	var result api.LoginResponse
	result.ExpiresAt = now + int64(s.cfg.TokenTTL.Seconds())
	var resetOldDevices []string
	var didResetVault bool
	bearer, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if hasBearer {
		if q.ResetVault {
			writeErr(w, 400, "invalid login request")
			return
		}
		// Possession of the original device credential plus a fresh personal scan
		// can renew an expired token while its full device still exists.
		var previousExpiry int64
		err = tx.QueryRow(`SELECT d.id,t.expires_at FROM devices d JOIN tokens t ON t.device_id=d.id
            WHERE t.token_hash=? AND t.user_id=? AND d.user_id=? AND d.scope IN ('','full') AND d.status='active'
            AND (t.expires_at>? OR EXISTS (SELECT 1 FROM aigate_accounts WHERE user_id=? AND subject=?))`+s.st.d.forUpdate(),
			tokenHash(bearer), uid, uid, now, uid, subject).Scan(&result.DeviceID, &previousExpiry)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, 412, "device login needs vault unlock")
			return
		}
		result.Token = bearer
		if previousExpiry <= now {
			result.Token = hex.EncodeToString(crypto.RandomBytes(32))
		}
		if err == nil {
			_, err = tx.Exec("UPDATE tokens SET token_hash=?,expires_at=? WHERE token_hash=?", tokenHash(result.Token), result.ExpiresAt, tokenHash(bearer))
		}
	} else if q.InstallID == "" && !newUser {
		if len(q.BootstrapKey) == crypto.KeySize {
			if len(identityWrapped) == 0 {
				if !q.ResetVault {
					writeErr(w, http.StatusPreconditionRequired, "vault unlock required")
					return
				}
				// Verify AIGate subject binding before erasing any user data.
				if _, err = tx.Exec("INSERT INTO aigate_accounts(user_id,subject) VALUES(?,?) ON CONFLICT DO NOTHING", uid, subject); err != nil {
					s.writeStoreErr(w, err)
					return
				}
				var bound string
				err = tx.QueryRow("SELECT subject FROM aigate_accounts WHERE user_id=?", uid).Scan(&bound)
				if errors.Is(err, sql.ErrNoRows) || err == nil && bound != subject {
					writeErr(w, 403, "different AIGate account binding")
					return
				}
				if err != nil {
					s.writeStoreErr(w, err)
					return
				}
				identityWrapped, identitySalt, identityHash, resetOldDevices, err = s.resetAIGateVaultTx(tx, uid, subject, now)
				if err != nil {
					s.writeStoreErr(w, err)
					return
				}
				didResetVault = true
			}
		} else {
			if !hmac.Equal(authHash(salt, q.AuthKey), hash) {
				writeErr(w, 401, "incorrect master password")
				return
			}
			result.EncVaultKey = wrapped
		}
	}
	if _, err = tx.Exec("DELETE FROM aigate_grants WHERE challenge=?", challenge); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if q.InstallID != "" {
		var installEnvelope []byte
		err = tx.QueryRow(`DELETE FROM install_tokens WHERE id=? AND user_id=? AND auth_hash=? AND expires_at>? RETURNING enc_vault_key`,
			q.InstallID, uid, installAuthHash(q.InstallAuth), now).Scan(&installEnvelope)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, 401, "invalid install credential")
			return
		}
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if !hasBearer {
			result.EncVaultKey = installEnvelope
		}
	}
	if _, err = tx.Exec("INSERT INTO aigate_accounts(user_id,subject) VALUES(?,?) ON CONFLICT DO NOTHING", uid, subject); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var bound string
	err = tx.QueryRow("SELECT subject FROM aigate_accounts WHERE user_id=?", uid).Scan(&bound)
	if errors.Is(err, sql.ErrNoRows) || err == nil && bound != subject {
		writeErr(w, 403, "different AIGate account binding")
		return
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if len(q.BootstrapKey) == crypto.KeySize && len(result.EncVaultKey) == 0 && !hasBearer {
		var vaultKey []byte
		var needsRewrap bool
		vaultKey, needsRewrap, err = s.unwrapAIGateVault(identityWrapped, identitySalt, identityHash, subject, email)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if needsRewrap {
			identityKey := s.aigateIdentityKey(subject)
			rewrapped, wrapErr := crypto.WrapWithKEK(vaultKey, identityKey)
			if wrapErr != nil {
				s.writeStoreErr(w, wrapErr)
				return
			}
			newIdentitySalt := crypto.RandomBytes(16)
			if _, err = tx.Exec("UPDATE users SET enc_vault_key_identity=?, identity_salt=?, identity_hash=? WHERE id=?",
				rewrapped, newIdentitySalt, authHash(newIdentitySalt, identityKey), uid); err != nil {
				s.writeStoreErr(w, err)
				return
			}
		}
		result.EncVaultKey, err = crypto.WrapWithKEK(vaultKey, q.BootstrapKey)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}
	if result.DeviceID == "" {
		result.DeviceID = hex.EncodeToString(crypto.RandomBytes(8))
		result.Token = hex.EncodeToString(crypto.RandomBytes(32))
		_, err = tx.Exec("INSERT INTO devices(id,user_id,name,created_at,last_seen) VALUES(?,?,?,?,?)", result.DeviceID, uid, q.DeviceName, now, now)
		if err == nil {
			_, err = tx.Exec("INSERT INTO tokens(token_hash,user_id,device_id,expires_at) VALUES(?,?,?,?)", tokenHash(result.Token), uid, result.DeviceID, result.ExpiresAt)
		}
	}
	if len(identityWrapped) == 0 && identityDisabled == 0 {
		result.NeedsIdentityVault = true
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.purgeUser(uid)
	if didResetVault {
		s.quota.forget(uid)
		for _, oldDID := range resetOldDevices {
			s.disconnectRelay(oldDID)
		}
		_ = s.st.flushDeletes()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}

// resetAIGateVaultTx replaces an unrecoverable legacy password vault with a
// fresh identity-wrapped vault key, erases undecryptable E2EE cloud data, and
// revokes old tokens/devices while preserving the account, AIGate binding,
// teams, and admin roles.
func (s *Server) resetAIGateVaultTx(tx *txx, uid int64, subject string, now int64) (identityWrapped, identitySalt, identityHash []byte, oldDevices []string, err error) {
	kdf, _ := json.Marshal(crypto.DefaultKDF)
	kdfSalt := crypto.RandomBytes(16)
	authSalt := crypto.RandomBytes(16)
	authKey := crypto.RandomBytes(crypto.KeySize)
	vaultKey := crypto.NewVaultKey()
	identityKey := s.aigateIdentityKey(subject)
	identityWrapped, err = crypto.WrapWithKEK(vaultKey, identityKey)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	identitySalt = crypto.RandomBytes(16)
	identityHash = authHash(identitySalt, identityKey)

	if _, err = tx.Exec(`UPDATE users
		SET kdf_params=?, kdf_salt=?, auth_salt=?, auth_hash=?,
		    enc_vault_key=?, enc_vault_key_recovery=?, recovery_salt=?, recovery_hash=?,
		    enc_vault_key_identity=?, identity_salt=?, identity_hash=?
		WHERE id=?`,
		string(kdf), kdfSalt, authSalt, authHash(authSalt, authKey),
		[]byte{}, []byte{}, []byte{}, []byte{},
		identityWrapped, identitySalt, identityHash,
		uid); err != nil {
		return nil, nil, nil, nil, err
	}

	if _, err = tx.Exec(`INSERT INTO pending_deletes(object) SELECT object FROM libraries WHERE user_id=? ON CONFLICT DO NOTHING`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM libraries WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM secrets WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if err = queueChunkDeletes(tx, "user_id=?", uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM sessions WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM session_tombstones WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM password_reset_codes WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM recovery_delegations WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM install_tokens WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`UPDATE enroll_keys SET revoked_at=? WHERE user_id=? AND revoked_at=0 AND enc_vault_key IS NOT NULL`, now, uid); err != nil {
		return nil, nil, nil, nil, err
	}

	rows, err := tx.Query(`SELECT id FROM devices WHERE user_id=? AND status='active'`, uid)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var did string
		if scanErr := rows.Scan(&did); scanErr != nil {
			rows.Close()
			return nil, nil, nil, nil, scanErr
		}
		oldDevices = append(oldDevices, did)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	if _, err = tx.Exec(`DELETE FROM tokens WHERE user_id=?`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	if _, err = tx.Exec(`UPDATE devices SET status='revoked' WHERE user_id=? AND status='active'`, uid); err != nil {
		return nil, nil, nil, nil, err
	}
	return identityWrapped, identitySalt, identityHash, oldDevices, nil
}

// aigateEnrollVault stores an AIGate identity-wrapped copy of an existing
// account's vault key from any authenticated full-scope device (during QR login
// or background daemon sync). When the account has already bound an AIGate
// subject, the key is wrapped under that subject; otherwise it is wrapped under
// the account's verified email and upgraded to the subject key on first QR login.
// It is idempotent and respects identity_disabled=1.
func (s *Server) aigateEnrollVault(w http.ResponseWriter, r *http.Request) {
	if scopeOf(r) != api.ScopeFull {
		writeErr(w, http.StatusForbidden, "full device scope required")
		return
	}
	var q api.AIGateVaultRequest
	if !readJSON(w, r, &q) {
		return
	}
	if len(q.VaultKey) != crypto.KeySize {
		writeErr(w, http.StatusBadRequest, "invalid vault key")
		return
	}
	uid := userOf(r)
	tx, err := s.st.db.Begin()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	defer tx.Rollback()

	var email string
	var identityWrapped []byte
	var identityDisabled int
	err = tx.QueryRow("SELECT email,enc_vault_key_identity,identity_disabled FROM users WHERE id=? AND status='active'"+s.st.d.forUpdate(), uid).Scan(&email, &identityWrapped, &identityDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusForbidden, "account is not active")
		return
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}

	if identityDisabled != 0 || len(identityWrapped) > 0 {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var identityKey []byte
	var subject string
	err = tx.QueryRow("SELECT subject FROM aigate_accounts WHERE user_id=?", uid).Scan(&subject)
	switch {
	case err == nil && subject != "":
		identityKey = s.aigateIdentityKey(subject)
	case errors.Is(err, sql.ErrNoRows):
		identityKey = s.aigateEmailKey(email)
	default:
		s.writeStoreErr(w, err)
		return
	}

	wrapped, err := crypto.WrapWithKEK(q.VaultKey, identityKey)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	identitySalt := crypto.RandomBytes(16)
	if _, err = tx.Exec("UPDATE users SET enc_vault_key_identity=?, identity_salt=?, identity_hash=? WHERE id=?",
		wrapped, identitySalt, authHash(identitySalt, identityKey), uid); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) aigateIdentityKey(subject string) []byte {
	return crypto.HKDF(s.aigateVaultKey, "hearth-aigate-identity/"+subject)
}

func (s *Server) aigateEmailKey(email string) []byte {
	return crypto.HKDF(s.aigateVaultKey, "hearth-aigate-email/"+normEmail(email))
}

func (s *Server) unwrapAIGateVault(identityWrapped, identitySalt, identityHash []byte, subject, email string) ([]byte, bool, error) {
	subjectKey := s.aigateIdentityKey(subject)
	emailKey := s.aigateEmailKey(email)
	if len(identitySalt) > 0 && len(identityHash) > 0 {
		if hmac.Equal(authHash(identitySalt, subjectKey), identityHash) {
			vk, err := crypto.UnwrapWithKEK(identityWrapped, subjectKey)
			return vk, false, err
		}
		if hmac.Equal(authHash(identitySalt, emailKey), identityHash) {
			vk, err := crypto.UnwrapWithKEK(identityWrapped, emailKey)
			return vk, true, err
		}
	}
	if vk, err := crypto.UnwrapWithKEK(identityWrapped, subjectKey); err == nil {
		return vk, false, nil
	}
	vk, err := crypto.UnwrapWithKEK(identityWrapped, emailKey)
	return vk, true, err
}

func (s *Server) createAIGateUser(tx *txx, email, subject string, now int64) (int64, []byte, []byte, []byte, error) {
	kdf, _ := json.Marshal(crypto.DefaultKDF)
	kdfSalt := crypto.RandomBytes(16)
	authSalt := crypto.RandomBytes(16)
	authKey := crypto.RandomBytes(crypto.KeySize)
	identitySalt := crypto.RandomBytes(16)
	vaultKey := crypto.NewVaultKey()
	identityKey := s.aigateIdentityKey(subject)
	identityWrapped, err := crypto.WrapWithKEK(vaultKey, identityKey)
	if err != nil {
		return 0, nil, nil, nil, err
	}
	var uid int64
	err = tx.QueryRow(`INSERT INTO users(email,kdf_params,kdf_salt,auth_salt,auth_hash,enc_vault_key,enc_vault_key_recovery,enc_vault_key_identity,identity_salt,identity_hash,created_at,status)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, email, string(kdf), kdfSalt, authSalt, authHash(authSalt, authKey), []byte{}, []byte{}, identityWrapped, identitySalt, authHash(identitySalt, identityKey), now, "active").Scan(&uid)
	return uid, authSalt, authHash(authSalt, authKey), identityWrapped, err
}
