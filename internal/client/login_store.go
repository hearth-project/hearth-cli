package client

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/zalando/go-keyring"
)

const loginService = "org.hearth-project.hearth-cli.login"

type storedLogin struct {
	Server   string
	DeviceID string
	Token    string
	Key      []byte
}

func preferKeychain() bool {
	return runtime.GOOS == "darwin" && os.Getenv("HEARTH_CREDENTIAL_STORE") != "file"
}

// Lock the directory itself so an empty or moved home needs no lock-file migration.
func lockLogin(home string) (func(), error) {
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	f, err := os.Open(home)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func keychainLogin(c *Config) (storedLogin, error) {
	var s storedLogin
	data, err := keyring.Get(loginService, c.KeychainID)
	if err != nil {
		return s, fmt.Errorf("read Hearth login from Keychain: %w", err)
	}
	if err = json.Unmarshal([]byte(data), &s); err != nil {
		return s, err
	}
	if s.Server != c.Server || s.DeviceID != c.DeviceID || s.Token == "" || len(s.Key) != crypto.KeySize {
		return s, errors.New("Keychain login does not match device configuration")
	}
	return s, nil
}

func forgetKeychain(id string) error {
	if id == "" {
		return nil
	}
	err := keyring.Delete(loginService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

func saveLogin(home string, c *Config, key []byte) error {
	unlock, err := lockLogin(home)
	if err != nil {
		return err
	}
	defer unlock()
	return saveLoginLocked(home, c, key)
}

func saveLoginLocked(home string, c *Config, key []byte) error {
	old, err := readConfig(home)
	if err != nil && !errors.Is(err, ErrNotLoggedIn) {
		return err
	}
	if preferKeychain() || (old != nil && old.KeychainID != "") {
		ref := hex.EncodeToString(crypto.RandomBytes(16))
		b, err := json.Marshal(storedLogin{c.Server, c.DeviceID, c.Token, key})
		if err != nil {
			return err
		}
		if err = keyring.Set(loginService, ref, string(b)); err != nil {
			return fmt.Errorf("save Hearth login in Keychain: %w", err)
		}
		c.KeychainID = ref
		// Verify persistence before removing the only file-backed copy.
		if _, err := keychainLogin(c); err != nil {
			return errors.Join(err, forgetKeychain(ref))
		}
		if err := SaveConfig(home, c); err != nil {
			return errors.Join(err, forgetKeychain(ref))
		}
		if err := removeLoginFile(home, "vault.key"); err != nil {
			return err
		}
		if old != nil {
			return forgetKeychain(old.KeychainID)
		}
		return nil
	}
	if err := saveVaultKey(home, key); err != nil {
		return err
	}
	return SaveConfig(home, c)
}

func removeLoginFile(home, name string) error {
	err := os.Remove(filepath.Join(home, name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Load one consistent pair and upgrade existing macOS logins under the same
// lock used by re-login, expiry updates and logout.
func loadSession(home string) (*Config, *crypto.Vault, error) {
	if _, err := os.Stat(filepath.Join(home, "config.json")); os.IsNotExist(err) {
		return nil, nil, ErrNotLoggedIn
	}
	unlock, err := lockLogin(home)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	c, err := readConfig(home)
	if err != nil {
		return nil, nil, err
	}
	if c.IsWorker() {
		return c, nil, nil
	}
	if c.KeychainID != "" {
		s, err := keychainLogin(c)
		if err != nil {
			return nil, nil, err
		}
		c.Token = s.Token
		v, err := crypto.OpenVault(s.Key)
		if err == nil {
			err = removeLoginFile(home, "vault.key")
		}
		return c, v, err
	}
	v, err := loadFileVault(home)
	if err == nil && preferKeychain() && !c.Ephemeral {
		err = saveLoginLocked(home, c, v.Key())
	}
	return c, v, err
}
