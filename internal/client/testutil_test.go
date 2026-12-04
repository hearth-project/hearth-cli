package client

import (
	"io"
	"log"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/crypto"
	"github.com/hearth-project/hearth-cli/internal/server"
	"github.com/hearth-project/hearth-cli/internal/server/servertest"
)

const pw = "correct horse battery"

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	url   string
	srv   *server.Server
	clock *clock
	data  string
	cfg   server.Config // storage of srv
}

var testDeviceTTL time.Duration = -1

func isolateAgentHomes(t *testing.T) {
	t.Helper()
	h := t.TempDir()
	for k, v := range map[string]string{
		"HOME":               h,
		"CODEX_HOME":         filepath.Join(h, ".codex"),
		"CLAUDE_CONFIG_DIR":  filepath.Join(h, ".claude"),
		"AGY_HOME":           filepath.Join(h, ".gemini", "antigravity"),
		"ANTIGRAVITY_HOME":   "",
		"HEARTH_COMATE_HOME": h,
		"HEARTH_WORKSPACE":   "",
		"HEARTH_AGENTS":      "",
		"HEARTH_HOME":        "",
	} {
		t.Setenv(k, v)
	}
}

func newEnv(t *testing.T) *env {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	isolateAgentHomes(t)
	KDF = crypto.KDFParams{Time: 1, MemoryKiB: 19 * 1024, Threads: 1}
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	data := t.TempDir()
	dbURL, blobs := servertest.Backends(t)
	srv, err := server.New(server.Config{
		DataDir: data, Database: dbURL, Blobs: blobs,
		Now: c.now, TokenTTL: 3650 * 24 * time.Hour, AuthPerMin: 1000,
		Logger: log.New(io.Discard, "", 0), DeviceTTL: testDeviceTTL,
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(func() { hs.Close(); srv.Close() })
	invite, err := srv.CreateInvite(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Register(t.TempDir(), hs.URL, "dev@example.com", []byte(pw), invite); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, url: hs.URL, srv: srv, clock: c, data: data, cfg: server.Config{DataDir: data, Database: dbURL, Blobs: blobs}}
}

// machine is one simulated host with its own hearth home and agent dirs.
type machine struct {
	*Engine
	codex string
}

func (en *env) machine(name string) *machine {
	home, codex := en.t.TempDir(), en.t.TempDir()
	if _, err := Login(home, en.url, "dev@example.com", []byte(pw), name); err != nil {
		en.t.Fatal(err)
	}
	e, err := NewEngine(home)
	if err != nil {
		en.t.Fatal(err)
	}
	e.Logf = en.t.Logf
	return &machine{Engine: e, codex: codex}
}
