package client

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// Tests use synthetic credentials and never need the user’s login Keychain.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

func TestLogoutRevocationAndCleanup(t *testing.T) {
	env := newEnv(t)
	m := env.machine("one")
	other := env.machine("two")
	p := filepath.Join(t.TempDir(), "temporary")
	if err := m.SetSecret(Secret{Name: "file", Value: []byte("fixture"), RestoreTo: p}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UseCredentials([]string{"file"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	st := &SetupState{Server: m.Cfg.Server, Email: m.Cfg.Email, DeviceID: m.Cfg.DeviceID, Home: m.Home}
	if err := st.MarkDone(m.Home, SetupStageLogin, "signed in"); err != nil {
		t.Fatal(err)
	}
	status, err := Logout(m.Home)
	if err != nil || !strings.Contains(strings.Join(status, " "), "revoked") {
		t.Fatal(status, err)
	}
	for _, f := range []string{p, filepath.Join(m.Home, "config.json"), filepath.Join(m.Home, "vault.key"), SetupStatePath(m.Home)} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatal("remains", f)
		}
	}
	if _, err := m.API.Devices(); !IsDeviceRemoved(err) {
		t.Fatal("device still valid", err)
	}
	if _, err := other.Secret("file"); err != nil {
		t.Fatal("account backup unavailable", err)
	}
}

func TestKeychainMigration(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS login store")
	}
	env := newEnv(t)
	m := env.machine("migration")
	keyring.MockInit()
	t.Setenv("HEARTH_CREDENTIAL_STORE", "")
	e, err := NewEngine(m.Home)
	if err != nil {
		t.Fatal(err)
	}
	if e.Cfg.Token != m.Cfg.Token || string(e.Vault.Key()) != string(m.Vault.Key()) {
		t.Fatal("login changed")
	}
	cfg, err := readConfig(m.Home)
	if err != nil || cfg.Token != "" || cfg.KeychainID == "" {
		t.Fatal("config still holds credentials")
	}
	if _, err := os.Stat(filepath.Join(m.Home, "vault.key")); !os.IsNotExist(err) {
		t.Fatal("legacy key remains")
	}
	if _, err := Logout(m.Home); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(loginService, cfg.KeychainID); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("keychain item remains")
	}
}

func TestOfflineLogoutReportsPendingRevocation(t *testing.T) {
	m := newEnv(t).machine("offline")
	cfg := *m.Cfg
	cfg.Server = "http://127.0.0.1:1"
	if err := SaveConfig(m.Home, &cfg); err != nil {
		t.Fatal(err)
	}
	status, err := Logout(m.Home)
	if err == nil || !strings.Contains(strings.Join(status, " "), "hearth device revoke "+cfg.DeviceID) {
		t.Fatal(status, err)
	}
	if _, err := LoadConfig(m.Home); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatal("local login remains", err)
	}
	if _, err := m.API.Devices(); err != nil {
		t.Fatal("unverified remote authorization", err)
	}
}
