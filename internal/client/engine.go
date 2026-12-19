package client

import (
	"log"
	"os"
	"sync"
	"time"

	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpcfg"
)

func hostname() string { h, _ := os.Hostname(); return h }

// Engine syncs skills, libraries, secrets, and multi-machine connectivity with
// the Hearth server.
type Engine struct {
	Home  string
	Cfg   *Config
	API   *API
	Vault *crypto.Vault
	// LibTargets are the agent directories the library is rendered into.
	LibTargets []library.Target
	// MCPTargets override where MCP servers are registered (nil = defaults).
	MCPTargets []mcpcfg.Target
	// Refresh forces git sources to be fetched even if recently fetched.
	Refresh bool
	Logf    func(format string, args ...any)

	relaySessions sync.RWMutex // held for the lifetime of every admitted relay stream

	identityVaultMu         sync.Mutex
	identityVaultDone       bool
	identityVaultRetryAfter time.Time

	autoTargets []library.Target // LibTargets as derived from agents config (not set by a caller)
}

// NewEngine loads login state from home.
func NewEngine(home string) (*Engine, error) {
	cfg, v, err := loadSession(home)
	if err != nil {
		return nil, err
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return nil, err
	}
	var targets []library.Target
	if !cfg.IsWorker() {
		targets = EnabledLibTargets(home)
	}
	apiClient := NewAPI(cfg.Server, cfg.Token, hc)
	var expMu sync.Mutex
	apiClient.OnTokenExpires = func(exp int64) {
		expMu.Lock()
		defer expMu.Unlock()
		now := time.Now().Unix()
		if exp <= cfg.ExpiresAt {
			return
		}
		// Persist when previously expired or advanced by at least an hour,
		// avoiding unnecessary config.json writes on every request.
		if cfg.ExpiresAt > now && exp-cfg.ExpiresAt < 3600 {
			return
		}
		unlock, err := lockLogin(home)
		if err != nil {
			return
		}
		defer unlock()
		current, err := readConfig(home)
		if err != nil || current.DeviceID != cfg.DeviceID || current.KeychainID != cfg.KeychainID || (current.KeychainID == "" && current.Token != cfg.Token) {
			return
		}
		cfg.ExpiresAt = exp
		current.ExpiresAt = exp
		_ = SaveConfig(home, current)
	}
	return &Engine{
		Home: home, Cfg: cfg, API: apiClient, Vault: v,
		LibTargets: targets, autoTargets: targets, Logf: log.Printf,
	}, nil
}

// QuotaBackoff is kept for compatibility with callers referencing quota backoff.
var QuotaBackoff = 10 * time.Minute
