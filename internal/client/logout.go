package client

import (
	"errors"
	"fmt"
	"time"
)

func Logout(home string) ([]string, error) {
	var status []string
	var errs []error
	if DaemonPID(home) != 0 {
		if err := StopDaemon(home, 30*time.Second); err != nil {
			return nil, err
		}
	}
	unlock, err := lockLogin(home)
	if err != nil {
		return nil, err
	}
	defer unlock()
	cfg, err := readConfig(home)
	switch {
	case errors.Is(err, ErrNotLoggedIn):
		status = append(status, "No local login. Remote device authorization was not checked.")
	case err != nil:
		return status, err
	default:
		revErr := revokeLogin(home, cfg)
		switch {
		case revErr == nil || IsDeviceRemoved(revErr):
			status = append(status, "Remote device "+cfg.DeviceID+": revoked.")
		default:
			status = append(status, "Remote revocation unconfirmed. From another signed-in device run: hearth device revoke "+cfg.DeviceID)
			errs = append(errs, revErr)
		}
	}
	removed, err := RemoveTempCredentials(home, true, nil)
	if err != nil {
		errs = append(errs, err)
	}
	status = append(status, fmt.Sprintf("Temporary credentials: %d removed, %d still tracked.", len(removed), len(loadTempCreds(home))))
	if err := removeLoginFile(home, "vault.key"); err != nil {
		errs = append(errs, err)
	}
	_ = removeLoginFile(home, identityVaultMarkerFile)
	if err := removeLoginFile(home, SetupStateFile); err != nil {
		errs = append(errs, err)
	}
	if cfg != nil {
		if err := forgetKeychain(cfg.KeychainID); err != nil {
			return status, errors.Join(append(errs, err)...)
		}
	}
	if err := removeLoginFile(home, "config.json"); err != nil {
		errs = append(errs, err)
	} else {
		status = append(status, "Local login cleared. Account backups are retained.")
	}
	return status, errors.Join(errs...)
}

func revokeLogin(home string, c *Config) error {
	if c.KeychainID != "" {
		s, err := keychainLogin(c)
		if err != nil {
			return err
		}
		c.Token = s.Token
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return err
	}
	return NewAPI(c.Server, c.Token, hc).RevokeDevice(c.DeviceID)
}
