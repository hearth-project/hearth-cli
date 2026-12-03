package client

import (
	"log"
	"os"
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

	autoTargets []library.Target // LibTargets as derived from agents config (not set by a caller)
}

// NewEngine loads login state from home.
func NewEngine(home string) (*Engine, error) {
	cfg, err := LoadConfig(home)
	if err != nil {
		return nil, err
	}
	v, err := LoadVault(home)
	if err != nil {
		return nil, err
	}
	hc, err := HTTPClient(home)
	if err != nil {
		return nil, err
	}
	targets := EnabledLibTargets(home)
	return &Engine{
		Home: home, Cfg: cfg, API: NewAPI(cfg.Server, cfg.Token, hc), Vault: v,
		LibTargets: targets, autoTargets: targets, Logf: log.Printf,
	}, nil
}

// QuotaBackoff is kept for compatibility with callers referencing quota backoff.
var QuotaBackoff = 10 * time.Minute
