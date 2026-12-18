package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

// AIGateScan is local to one login attempt. Only the digest of verifier
// travels through the gateway. The server checks the attested email again.
type AIGateScan struct {
	Email    string
	verifier string
}

func ScanAIGate(ctx context.Context, expected string) (*AIGateScan, error) {
	path := os.Getenv("HEARTH_AIGATE_PATH")
	if !strings.HasPrefix(path, "/open-plat/") {
		return nil, errors.New("set HEARTH_AIGATE_PATH to the published personal Hearth login route (/open-plat/...)")
	}
	EnsureUserPath()
	bin, err := exec.LookPath("aigate-cli")
	if err != nil {
		return nil, fmt.Errorf("AIGate login requires aigate-cli: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	login := exec.CommandContext(ctx, bin, "login", "-f", "--qrcode")
	login.Stdin, login.Stdout, login.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = login.Run(); err != nil {
		return nil, fmt.Errorf("AIGate QR login: %w", err)
	}
	profile, err := exec.CommandContext(ctx, bin, "user", "-p", "email").Output()
	if err != nil {
		return nil, fmt.Errorf("read AIGate email: %w", err)
	}
	email := strings.TrimSpace(string(profile))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return nil, errors.New("AIGate did not return an email")
	}
	if expected != "" && !strings.EqualFold(email, expected) {
		return nil, errors.New("scanned account differs from requested Hearth account")
	}
	scan := &AIGateScan{Email: email, verifier: hex.EncodeToString(crypto.RandomBytes(32))}
	hash := sha256.Sum256([]byte(scan.verifier))
	body, _ := json.Marshal(map[string]string{"challenge": hex.EncodeToString(hash[:])})
	request := exec.CommandContext(ctx, bin, "request", "-m", "POST", "-p", path, "-H", "Content-Type=application/json", "-d", string(body))
	request.Stderr = os.Stderr
	if err = request.Run(); err != nil {
		return nil, fmt.Errorf("AIGate gateway request failed for %s: %w", path, err)
	}
	return scan, nil
}

func (s *AIGateScan) Login(home, server, device, install string, password func() ([]byte, error)) (*Config, error) {
	if err := adoptCA(home); err != nil {
		return nil, err
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return nil, err
	}
	a := NewAPI(server, "", hc)
	req := api.AIGateSessionRequest{Verifier: s.verifier, DeviceName: device, Email: s.Email}
	const path = "/v1/auth/aigate/session"
	var resp api.LoginResponse
	var unwrap func([]byte) ([]byte, error)
	bootstrap := crypto.RandomBytes(crypto.KeySize)
	req.BootstrapKey = bootstrap
	unwrapBootstrap := func(b []byte) ([]byte, error) { return crypto.UnwrapWithKEK(b, bootstrap) }
	if install != "" {
		id, secret, err := ParseInstallToken(install)
		if err != nil {
			return nil, err
		}
		req.InstallID, req.InstallAuth = id, crypto.InstallAuth(secret)
		unwrap = func(b []byte) ([]byte, error) { return crypto.UnwrapWithInstall(b, crypto.InstallKey(secret)) }
	}
	cfg, vault, loadErr := loadSession(home)
	if loadErr != nil && !errors.Is(loadErr, ErrNotLoggedIn) {
		return nil, loadErr
	}
	if loadErr == nil && vault != nil && strings.EqualFold(cfg.Email, s.Email) && strings.TrimRight(cfg.Server, "/") == a.Base {
		_, err = a.do("POST", path, req, nil, map[string]string{"Authorization": "Bearer " + cfg.Token}, &resp)
		if err == nil {
			if resp.Token == "" || resp.DeviceID != cfg.DeviceID {
				return nil, errors.New("AIGate renewal returned a different device")
			}
			unlock, err := lockLogin(home)
			if err != nil {
				return nil, err
			}
			defer unlock()
			current, err := LoadConfig(home)
			if err != nil {
				return nil, err
			}
			if current.Server != cfg.Server || current.DeviceID != cfg.DeviceID || current.Token != cfg.Token {
				return nil, errors.New("local login changed during scan")
			}
			current.ExpiresAt = max(current.ExpiresAt, resp.ExpiresAt)
			if current.Token == resp.Token {
				return current, SaveConfig(home, current)
			}
			current.Token = resp.Token
			return current, saveLoginLocked(home, current, vault.Key())
		}
		if StatusOf(err) != 412 {
			return nil, err
		}
	}
	if install != "" {
		_, err = a.do("POST", path, req, nil, nil, &resp)
		if err != nil {
			return nil, err
		}
	} else if unwrap == nil {
		_, err = a.do("POST", path, req, nil, nil, &resp)
		if err == nil {
			unwrap = unwrapBootstrap
		} else if StatusOf(err) != 428 {
			return nil, err
		}
	}
	if unwrap == nil {
		req.BootstrapKey = nil
		pre, err := a.Prelogin(s.Email)
		if err != nil {
			return nil, err
		}
		pw, err := password()
		if err != nil {
			return nil, err
		}
		keys, err := crypto.DeriveUserKeys(pw, pre.Salt, pre.KDF)
		if err != nil {
			return nil, err
		}
		req.AuthKey = keys.AuthKey
		unwrap = func(b []byte) ([]byte, error) { return crypto.UnwrapWithKEK(b, keys.KEK) }
		_, err = a.do("POST", path, req, nil, nil, &resp)
		if err != nil {
			return nil, err
		}
	}
	key, err := unwrap(resp.EncVaultKey)
	if err != nil {
		return nil, fmt.Errorf("AIGate vault response for device %s has %d bytes: %w", resp.DeviceID, len(resp.EncVaultKey), err)
	}
	cfg = &Config{Server: a.Base, Email: s.Email, DeviceName: device, DeviceID: resp.DeviceID, Token: resp.Token, ExpiresAt: resp.ExpiresAt}
	return cfg, saveLogin(home, cfg, key)
}
