package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/client"
)

// moveEnv: ~/.hearth logged in as alice, and a fresh workspace named name.
func moveEnv(t *testing.T, name string) (home, ws string) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	for _, v := range []string{"HEARTH_IDENTITY", "COMATE_USERNAME", "SYS_USER_NAME"} {
		t.Setenv(v, "")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	if err := client.SaveConfig(client.DefaultHome(), &client.Config{Email: "alice@example.com", Server: "https://x"}); err != nil {
		t.Fatal(err)
	}
	ws = filepath.Join(t.TempDir(), name)
	os.MkdirAll(ws, 0o700)
	t.Setenv("HEARTH_WORKSPACE", ws)
	home, err := client.InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	return home, ws
}

// The workspace's identity is ~/.hearth's account: move, do not log in again.
func TestMoveLoginStepSameUser(t *testing.T) {
	home, ws := moveEnv(t, "alice")
	t.Setenv("HEARTH_IDENTITY", "alice@example.com")
	n, ok := moveLoginStep(home, ws)
	if !ok || !n.mine || n.login != "alice@example.com" || !strings.HasPrefix(n.step.Command, "hearth init --move-login "+ws) {
		t.Fatalf("step %+v ok=%v", n, ok)
	}
}

// Another person's workspace on the shared account: never offer their login.
func TestMoveLoginStepOtherUser(t *testing.T) {
	home, ws := moveEnv(t, "bob")
	t.Setenv("HEARTH_IDENTITY", "bob@example.com")
	if n, ok := moveLoginStep(home, ws); ok {
		t.Fatalf("offered alice's login to bob: %+v", n)
	}
}

// Nothing says whose workspace it is: offer the move, but ask.
func TestMoveLoginStepUnknownUser(t *testing.T) {
	home, ws := moveEnv(t, "work")
	n, ok := moveLoginStep(home, ws)
	if !ok || n.mine || n.step.AskUser == "" {
		t.Fatalf("step %+v ok=%v", n, ok)
	}
}

// Several people known on a shared account: list them, pick by number or
// type an email.
func TestChooseIdentity(t *testing.T) {
	cs := []client.LocalIdentity{{Username: "alice", Email: "alice@example.com", Source: "token a"}, {Username: "bob", Source: "comate login bob"}}
	answers := func(as ...string) func(string) (string, bool) {
		return func(string) (string, bool) {
			if len(as) == 0 {
				return "", false
			}
			a := as[0]
			as = as[1:]
			return a, true
		}
	}
	var out strings.Builder
	if e, err := chooseIdentity(cs, answers("1"), &out); err != nil || e != "alice@example.com" {
		t.Fatalf("pick 1: %q %v", e, err)
	}
	if !strings.Contains(out.String(), "1) alice@example.com") || !strings.Contains(out.String(), "2) bob  (comate login bob)") {
		t.Fatalf("list:\n%s", out.String())
	}
	if e, _ := chooseIdentity(cs, answers("2", "bob@corp.example"), io.Discard); e != "bob@corp.example" {
		t.Fatalf("pick 2 without a domain: %q", e)
	}
	if e, _ := chooseIdentity(cs, answers("9", "carol@example.com"), io.Discard); e != "carol@example.com" {
		t.Fatalf("typed email: %q", e)
	}
	if _, err := chooseIdentity(cs, answers(), io.Discard); err == nil {
		t.Fatal("no answer accepted")
	}
}

func TestSameFileFollowsLinks(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "local", "hearth")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	os.WriteFile(bin, []byte("x"), 0o755)
	link := filepath.Join(dir, "usr-local-bin-hearth")
	if err := os.Symlink(bin, link); err != nil {
		t.Skip(err)
	}
	if !sameFile(link, bin) || sameFile(filepath.Join(dir, "other"), bin) {
		t.Fatal("sameFile")
	}
}

func TestCollectOnboardWorkspaceLoginHint(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_USER", "")

	ws := t.TempDir()
	wsHome, err := client.InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	cfg := &client.Config{DeviceID: "dev-1", DeviceName: host, Email: "alice@example.com", Server: "https://h.example.com"}
	if err := client.SaveConfig(wsHome, cfg); err != nil {
		t.Fatal(err)
	}
	client.RememberSetupWorkspace(wsHome, cfg)

	outside := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(outside); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	st := collectOnboard()
	if st.LoggedIn {
		t.Fatal("expected LoggedIn=false outside workspace")
	}
	if len(st.WorkspaceLogins) != 1 || !strings.Contains(st.WorkspaceLogins[0], ws) {
		t.Fatalf("expected workspace login hint for %s, got %+v", ws, st.WorkspaceLogins)
	}
	if len(st.Next) != 1 || st.Next[0].ID != "workspace-login" || !strings.Contains(st.Next[0].Command, ws) {
		t.Fatalf("unexpected next steps: %+v", st.Next)
	}
}
