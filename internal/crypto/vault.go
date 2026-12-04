package crypto

import (
	"errors"
)

// AAD labels for wrapped vault keys.
const (
	aadVaultKEK      = "hearth/vault-key/kek/v1"
	aadVaultRecovery = "hearth/vault-key/recovery/v1"
	aadVaultInstall  = "hearth/vault-key/install/v1"
)

// Vault holds the decrypted vault key and its derived subkeys.
type Vault struct {
	key     []byte
	pathKey []byte
}

// NewVaultKey generates a fresh random vault key.
func NewVaultKey() []byte { return RandomBytes(KeySize) }

// OpenVault wraps an existing raw vault key.
func OpenVault(key []byte) (*Vault, error) {
	if len(key) != KeySize {
		return nil, errors.New("crypto: bad vault key size")
	}
	k := append([]byte(nil), key...)
	return &Vault{key: k, pathKey: HKDF(k, "hearth-path-index")}, nil
}

// Key returns the raw vault key (for local caching only).
func (v *Vault) Key() []byte { return append([]byte(nil), v.key...) }

// WrapVaultKey encrypts the vault key with the KEK and the recovery key.
func WrapVaultKey(vaultKey, kek, recoveryKey []byte) (byKEK, byRecovery []byte, err error) {
	if byKEK, err = Seal(kek, vaultKey, []byte(aadVaultKEK)); err != nil {
		return nil, nil, err
	}
	if byRecovery, err = Seal(recoveryKey, vaultKey, []byte(aadVaultRecovery)); err != nil {
		return nil, nil, err
	}
	return byKEK, byRecovery, nil
}

// WrapWithKEK encrypts the vault key with a (new) password-derived KEK.
func WrapWithKEK(vaultKey, kek []byte) ([]byte, error) {
	return Seal(kek, vaultKey, []byte(aadVaultKEK))
}

// RecoveryAuth derives the value that proves possession of the recovery key
// to the server without revealing the key itself.
func RecoveryAuth(recoveryKey []byte) []byte { return HKDF(recoveryKey, "hearth-recovery-auth") }

// UnwrapWithKEK decrypts the vault key using the password-derived KEK.
func UnwrapWithKEK(wrapped, kek []byte) ([]byte, error) {
	return Open(kek, wrapped, []byte(aadVaultKEK))
}

// UnwrapWithRecovery decrypts the vault key using the recovery key.
func UnwrapWithRecovery(wrapped, recoveryKey []byte) ([]byte, error) {
	return Open(recoveryKey, wrapped, []byte(aadVaultRecovery))
}

// One-time install commands. The client picks a random secret, wraps
// the vault key with InstallKey(secret) and gives the server only that
// ciphertext and sha256(InstallAuth(secret)); the secret itself travels in
// the command. The console builds these values in JavaScript (panel/seal.js)
// and must derive them identically.

// InstallKey derives the key that wraps the vault key for an install command.
func InstallKey(secret []byte) []byte { return HKDF(secret, "hearth-install-key") }

// InstallAuth is what the new machine shows the server to redeem the command.
func InstallAuth(secret []byte) []byte { return HKDF(secret, "hearth-install-auth") }

// WrapWithInstall encrypts the vault key for a one-time install command.
func WrapWithInstall(vaultKey, key []byte) ([]byte, error) {
	return Seal(key, vaultKey, []byte(aadVaultInstall))
}

// UnwrapWithInstall reverses WrapWithInstall.
func UnwrapWithInstall(wrapped, key []byte) ([]byte, error) {
	return Open(key, wrapped, []byte(aadVaultInstall))
}

// SecretID is the opaque server-side id of a named secret.
func (v *Vault) SecretID(name string) string { return MAC(v.pathKey, "secret:"+name) }

func (v *Vault) secretKey() []byte { return HKDF(v.key, "hearth-secret") }

// SealSecret encrypts a secret payload bound to its id.
func (v *Vault) SealSecret(id string, payload []byte) ([]byte, error) {
	return Seal(v.secretKey(), payload, []byte("hearth/secret/v1/"+id))
}

// OpenSecret decrypts a secret payload.
func (v *Vault) OpenSecret(id string, data []byte) ([]byte, error) {
	return Open(v.secretKey(), data, []byte("hearth/secret/v1/"+id))
}
