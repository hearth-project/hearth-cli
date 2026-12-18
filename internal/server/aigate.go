package server

import (
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

// The ingress authenticates the caller and overwrites these headers. Its
// backend credential must never be distributed to an end user or Skill.
func (s *Server) aigateAttest(w http.ResponseWriter, r *http.Request) {
	if !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.AIGateGatewayKey)) || r.Header.Get("X-Hearth-Identity-Type") != "PERSONAL" {
		writeErr(w, 403, "trusted personal gateway required")
		return
	}
	email := normEmail(r.Header.Get("X-Hearth-Email"))
	subject := strings.TrimSpace(r.Header.Get("X-Hearth-Subject"))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 || subject == "" || len(subject) > 256 {
		writeErr(w, 400, "invalid gateway identity")
		return
	}
	var q struct {
		Challenge string `json:"challenge"`
	}
	if !readJSON(w, r, &q) {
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
		(q.BootstrapKey != nil && len(q.BootstrapKey) != crypto.KeySize) {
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
	var salt, hash, wrapped, identityWrapped []byte
	newUser := false
	err = tx.QueryRow("SELECT id,auth_salt,auth_hash,enc_vault_key,enc_vault_key_identity FROM users WHERE email=? AND status='active'"+s.st.d.forUpdate(), email).Scan(&uid, &salt, &hash, &wrapped, &identityWrapped)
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
	var result api.LoginResponse
	result.ExpiresAt = now + int64(s.cfg.TokenTTL.Seconds())
	bearer, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if hasBearer {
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
				writeErr(w, http.StatusPreconditionRequired, "vault unlock required")
				return
			}
		} else {
			if !hmac.Equal(authHash(salt, q.AuthKey), hash) {
				writeErr(w, 401, "vault unlock required")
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
		result.EncVaultKey, err = s.rewrapAIGateVault(identityWrapped, subject, q.BootstrapKey)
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
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.auth.purgeUser(uid)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}

func (s *Server) aigateIdentityKey(subject string) []byte {
	return crypto.HKDF([]byte(s.cfg.AIGateGatewayKey), "hearth-aigate-identity/"+subject)
}

func (s *Server) rewrapAIGateVault(identityWrapped []byte, subject string, bootstrapKey []byte) ([]byte, error) {
	vaultKey, err := crypto.UnwrapWithKEK(identityWrapped, s.aigateIdentityKey(subject))
	if err != nil {
		return nil, err
	}
	return crypto.WrapWithKEK(vaultKey, bootstrapKey)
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
