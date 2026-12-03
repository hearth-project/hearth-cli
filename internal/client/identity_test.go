package client

import (
	"os"
	"path/filepath"
	"testing"
)

func identityEnv(t *testing.T, wsName string) (home, ws string) {
	t.Helper()
	t.Setenv("HEARTH_IDENTITY", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	homeRoot := t.TempDir()
	home = filepath.Join(homeRoot, wsName, ".hearth")
	ws = filepath.Join(homeRoot, wsName)
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_WORKSPACE", ws)
	t.Setenv("HOME", t.TempDir())
	return home, ws
}

func TestDetectIdentityPrefersExistingLogin(t *testing.T) {
	home, _ := identityEnv(t, "alice")
	if err := saveJSON(filepath.Join(home, "config.json"), Config{Email: "carol@example.com", Server: "https://x"}); err != nil {
		t.Fatal(err)
	}

	id, ok := DetectIdentity(home)
	if !ok || id.Email != "carol@example.com" || id.Source != "hearth config" {
		t.Fatalf("detected %+v ok=%v", id, ok)
	}
}

func TestDetectIdentityEnvOverride(t *testing.T) {
	home, _ := identityEnv(t, "alice")
	t.Setenv("HEARTH_IDENTITY", "dave@other.example")

	id, ok := DetectIdentity(home)
	if !ok || id.Email != "dave@other.example" || id.Username != "dave" || id.Source != "$HEARTH_IDENTITY" {
		t.Fatalf("detected %+v ok=%v", id, ok)
	}
}

func TestDetectIdentityEnvUsernameUsesExistingDomain(t *testing.T) {
	home, _ := identityEnv(t, "alice")
	if err := saveJSON(filepath.Join(DefaultHome(), "config.json"), Config{Email: "bob@corp.example.com", Server: "https://x"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_IDENTITY", "alice")

	id, ok := DetectIdentity(home)
	if !ok || id.Email != "alice@corp.example.com" {
		t.Fatalf("detected %+v ok=%v", id, ok)
	}
}

func TestDetectIdentityFromGitEmail(t *testing.T) {
	home, _ := identityEnv(t, "alice")
	gitCfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitCfg, []byte("[user]\n\temail = alice@example.org\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitCfg)

	id, ok := DetectIdentity(home)
	if !ok || id.Username != "alice" || id.Email != "alice@example.org" || id.Source != "git user.email" {
		t.Fatalf("detected %+v ok=%v", id, ok)
	}
	choices := IdentityChoices(home)
	if len(choices) != 1 || choices[0].Email != "alice@example.org" {
		t.Fatalf("choices %+v", choices)
	}
}

func TestMovableLogin(t *testing.T) {
	_, ws := identityEnv(t, "alice")
	home, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := MovableLogin(home); ok {
		t.Fatal("movable without a login in ~/.hearth")
	}
	if err := saveJSON(filepath.Join(DefaultHome(), "config.json"), Config{Email: "alice@example.com", Server: "https://x"}); err != nil {
		t.Fatal(err)
	}
	// Empty directories (hearth mcp makes library/) are no state.
	os.MkdirAll(filepath.Join(home, "library", "skills"), 0o700)
	if cfg, ok := MovableLogin(home); !ok || cfg.Email != "alice@example.com" {
		t.Fatalf("not movable: %+v %v", cfg, ok)
	}
	if _, ok := MovableLogin(DefaultHome()); ok {
		t.Fatal("~/.hearth is movable into itself")
	}
	os.WriteFile(filepath.Join(home, "library", "config.toml"), []byte("x"), 0o600)
	if name := OwnState(home); name != "library" {
		t.Fatalf("own state %q", name)
	}
	if _, ok := MovableLogin(home); ok {
		t.Fatal("movable over existing state")
	}
}
