package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/mcpcfg"
)

func TestMCPImportSyncsAcrossMachines(t *testing.T) {
	en := newEnv(t)
	a, b := en.machine("a"), en.machine("b")
	src := filepath.Join(t.TempDir(), "mcp.json")
	os.WriteFile(src, []byte(`{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"],
		"env":{"GITHUB_PERSONAL_ACCESS_TOKEN":"ghp_REALTOKEN1234567890","npm_config_registry":"http://registry.npm.example.com"}}}}`), 0o600)
	if _, _, err := a.ImportMCP(src, false); err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(filepath.Join(LibraryDir(a.Home), "config.toml"))
	if strings.Contains(string(cfg), "ghp_REALTOKEN") || !strings.Contains(string(cfg), "${secret:mcp-") {
		t.Fatalf("token left in config.toml:\n%s", cfg)
	}
	if _, err := a.LibPush(false); err != nil {
		t.Fatalf("library with mcp in config.toml must pass the secret scan: %v", err)
	}
	b.libTargets(t)
	dst := filepath.Join(t.TempDir(), ".comate/mcp.json")
	b.MCPTargets = []mcpcfg.Target{{Agent: "comate", JSONPath: dst}}
	if _, err := b.LibPull(false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Render(false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !strings.Contains(string(got), "ghp_REALTOKEN1234567890") || !strings.Contains(string(got), "server-github") {
		t.Fatalf("rendered mcp.json:\n%s", got)
	}
}

func TestSkippedMCPImportPreservesTokens(t *testing.T) {
	m := newEnv(t).machine("mcp")
	src := filepath.Join(t.TempDir(), "mcp.json")
	write := func(doc string) {
		t.Helper()
		if err := os.WriteFile(src, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"mcpServers":{"a":{"command":"a","env":{"API_TOKEN":"first"}}}}`)
	if _, _, err := m.ImportMCP(src, false); err != nil {
		t.Fatal(err)
	}
	write(`{"mcpServers":{"a":{"command":"a","env":{"API_TOKEN":"changed","EXTRA_TOKEN":"skip"}},"b":{"command":"b","env":{"API_TOKEN":"second"}}}}`)
	added, skipped, err := m.ImportMCP(src, false)
	if err != nil || strings.Join(added, "") != "b" || strings.Join(skipped, "") != "a" {
		t.Fatal(added, skipped, err)
	}
	cfg, _, err := LoadMCPConfig(m.Home)
	if err != nil {
		t.Fatal(err)
	}
	ref := func(n string) string {
		return strings.TrimSuffix(strings.TrimPrefix(cfg.Servers[n].Env["API_TOKEN"], "${secret:"), "}")
	}
	if ref("a") == ref("b") {
		t.Fatal("shared token name")
	}
	for service, value := range map[string]string{"a": "first", "b": "second"} {
		s, err := m.Secret(ref(service))
		if err != nil || string(s.Value) != value {
			t.Fatalf("wrong credential for %s", service)
		}
	}
	if all, err := m.ListSecretMetadata(); err != nil || len(all) != 2 {
		t.Fatal("import wrote skipped credentials", err)
	}
	if _, _, err := m.ImportMCP(src, true); err != nil {
		t.Fatal(err)
	}
	if s, err := m.Secret(ref("a")); err != nil || string(s.Value) != "changed" {
		t.Fatal("overwritten service lost stable reference")
	}
}
