package client

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupStateAtomicReadWriteAndPermissions(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".hearth")
	st := &SetupState{
		Server:   "https://hearth.example.com/",
		Email:    "alice@example.com",
		DeviceID: "dev-1",
		Home:     home,
	}

	if err := st.MarkDone(home, SetupStageLogin, "signed in"); err != nil {
		t.Fatalf("MarkDone(login): %v", err)
	}
	if err := st.MarkDone(home, SetupStageNamed, "gpu-1"); err != nil {
		t.Fatalf("MarkDone(named): %v", err)
	}
	if err := st.MarkDone(home, SetupStageWorkspace, ""); err != nil {
		t.Fatalf("MarkDone(workspace): %v", err)
	}
	if err := st.MarkFailed(home, SetupStageDaemon, errors.New("daemon port busy")); err != nil {
		t.Fatalf("MarkFailed(daemon): %v", err)
	}

	// Verify file permissions and absence of stray temp files.
	fi, err := os.Stat(SetupStatePath(home))
	if err != nil {
		t.Fatalf("stat setup.json: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("setup.json perm = %o, want 0600", got)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), ".tmp-") {
			t.Fatalf("stray temp file left behind: %s", en.Name())
		}
	}

	// Reload and verify persisted state.
	got := LoadSetupState(home)
	if got == nil {
		t.Fatal("LoadSetupState returned nil")
	}
	if got.Version != setupStateVersion {
		t.Fatalf("version = %d, want %d", got.Version, setupStateVersion)
	}
	if got.Server != "https://hearth.example.com" {
		t.Fatalf("server = %q, want trimmed URL", got.Server)
	}
	if !got.Incomplete() || got.IsComplete() || got.Ready || got.CompletedAt != 0 {
		t.Fatalf("expected incomplete state: %+v", got)
	}
	if got.StartedAt <= 0 || got.UpdatedAt <= 0 {
		t.Fatalf("expected timestamps: started=%d updated=%d", got.StartedAt, got.UpdatedAt)
	}
	if got.FailedStage != SetupStageDaemon || got.LastError != "daemon port busy" {
		t.Fatalf("failed fields = (%q, %q)", got.FailedStage, got.LastError)
	}
	if got.LastCompletedStage() != SetupStageWorkspace {
		t.Fatalf("LastCompletedStage = %q, want %q", got.LastCompletedStage(), SetupStageWorkspace)
	}
	if got.ResumeStage() != SetupStageDaemon {
		t.Fatalf("ResumeStage = %q, want %q", got.ResumeStage(), SetupStageDaemon)
	}
	if !got.Done(SetupStageLogin) || !got.Done(SetupStageNamed) || !got.Done(SetupStageWorkspace) || got.Done(SetupStageDaemon) {
		t.Fatalf("unexpected Done states: %+v", got.Stages)
	}
	if d, ok := got.Stage(SetupStageDaemon); !ok || d.Status != SetupStatusFailed || d.Error != "daemon port busy" || d.UpdatedAt <= 0 {
		t.Fatalf("daemon stage = %+v (ok=%v)", d, ok)
	}

	// Recover failed stage and complete setup; ensure no duplicate stage entries and canonical ordering.
	if err := got.MarkDone(home, SetupStageLibrary, "on demand"); err != nil {
		t.Fatalf("MarkDone(library): %v", err)
	}
	if err := got.MarkDone(home, SetupStageDaemon, "running"); err != nil {
		t.Fatalf("MarkDone(daemon): %v", err)
	}
	if got.FailedStage != "" || got.LastError != "" {
		t.Fatalf("expected cleared failure after daemon succeeded: %q %q", got.FailedStage, got.LastError)
	}
	if err := got.MarkReady(home, "ready"); err != nil {
		t.Fatalf("MarkReady: %v", err)
	}

	final := LoadSetupState(home)
	if final == nil || !final.IsComplete() || final.Incomplete() || !final.Ready || final.CompletedAt <= 0 {
		t.Fatalf("expected complete state: %+v", final)
	}
	if final.ResumeStage() != "" {
		t.Fatalf("ResumeStage after ready = %q, want empty", final.ResumeStage())
	}
	if final.LastCompletedStage() != SetupStageReady {
		t.Fatalf("LastCompletedStage = %q, want %q", final.LastCompletedStage(), SetupStageReady)
	}
	// Stages must stay ordered by SetupStageOrder (library before daemon) with no duplicates.
	wantOrder := []string{SetupStageLogin, SetupStageNamed, SetupStageWorkspace, SetupStageLibrary, SetupStageDaemon, SetupStageReady}
	if len(final.Stages) != len(wantOrder) {
		t.Fatalf("stages len = %d (%+v), want %d", len(final.Stages), final.Stages, len(wantOrder))
	}
	for i, w := range wantOrder {
		if final.Stages[i].Name != w || final.Stages[i].Status != SetupStatusDone {
			t.Fatalf("stage[%d] = %+v, want %q done", i, final.Stages[i], w)
		}
	}
}

func TestSetupStateToleratesMissingPartialAndCorrupt(t *testing.T) {
	if LoadSetupState("") != nil {
		t.Fatal("expected nil for empty home")
	}
	if LoadSetupState(filepath.Join(t.TempDir(), "missing")) != nil {
		t.Fatal("expected nil for missing directory")
	}

	cases := []struct {
		name string
		body string
	}{
		{"empty file", ""},
		{"empty object", "{}"},
		{"truncated json", `{"version":1,"stages":[{"name":"login"`},
		{"garbage", "not json at all"},
		{"wrong type", `["a","b"]`},
		{"future version", `{"version":99,"ready":false,"failed_stage":"daemon"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(SetupStatePath(home), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := LoadSetupState(home); got != nil {
				t.Fatalf("LoadSetupState(%s) = %+v, want nil", tc.name, got)
			}
		})
	}

	// Directory at setup.json path must not panic or crash.
	dirHome := t.TempDir()
	if err := os.MkdirAll(SetupStatePath(dirHome), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := LoadSetupState(dirHome); got != nil {
		t.Fatalf("directory at setup.json returned %+v, want nil", got)
	}

	// Unversioned partial setup.json with stages upgrades cleanly.
	unverHome := t.TempDir()
	if err := os.WriteFile(SetupStatePath(unverHome), []byte(`{"server":"https://h.example","stages":[{"name":"login","status":"done","updated_at":100}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := LoadSetupState(unverHome)
	if got == nil || got.Version != setupStateVersion || !got.Incomplete() || got.ResumeStage() != SetupStageNamed {
		t.Fatalf("unversioned receipt = %+v", got)
	}
}

func TestSetupStateMatches(t *testing.T) {
	st := &SetupState{Server: "https://h.example/", Email: "Alice@Example.com"}
	if !st.Matches("https://h.example", "alice@example.com") {
		t.Fatal("expected case-insensitive email and trailing-slash server match")
	}
	if st.Matches("https://other.example", "alice@example.com") {
		t.Fatal("matched different server")
	}
	if st.Matches("https://h.example", "bob@example.com") {
		t.Fatal("matched different email")
	}
	var nilState *SetupState
	if nilState.Matches("https://h.example", "alice@example.com") {
		t.Fatal("nil state matched")
	}
}

func TestSetupStateFollowsMoveHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	from := filepath.Join(root, "home", ".hearth")
	ws := filepath.Join(root, "work")
	if err := os.MkdirAll(from, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(from, &Config{Server: "https://s", Email: "alice@example.com", DeviceID: "dev-1"}); err != nil {
		t.Fatal(err)
	}
	st := &SetupState{Server: "https://s", Email: "alice@example.com", DeviceID: "dev-1", Home: from}
	if err := st.MarkDone(from, SetupStageLogin, "signed in"); err != nil {
		t.Fatal(err)
	}

	nh, err := MoveHome(from, ws)
	if err != nil {
		t.Fatalf("MoveHome: %v", err)
	}
	moved := LoadSetupState(nh)
	if moved == nil {
		t.Fatal("setup.json missing after MoveHome")
	}
	if moved.Home != nh || moved.Workspace != ws || !moved.Done(SetupStageLogin) {
		t.Fatalf("moved setup.json = %+v, want home=%q ws=%q", moved, nh, ws)
	}

	// MoveHome without setup.json must not synthesize one.
	from2 := filepath.Join(root, "home2", ".hearth")
	ws2 := filepath.Join(root, "work2")
	if err := os.MkdirAll(from2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(from2, &Config{Server: "https://s", Email: "bob@example.com", DeviceID: "dev-2"}); err != nil {
		t.Fatal(err)
	}
	nh2, err := MoveHome(from2, ws2)
	if err != nil {
		t.Fatalf("MoveHome (no setup.json): %v", err)
	}
	if LoadSetupState(nh2) != nil {
		t.Fatal("MoveHome created setup.json when none existed")
	}
}

func TestSetupStateFollowsMoveHomeOver(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	ws := filepath.Join(root, "work")
	target := filepath.Join(ws, ".hearth")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(target, &Config{Server: "https://s", Email: "a@b", DeviceID: "old1", DeviceName: hostKey()}); err != nil {
		t.Fatal(err)
	}
	// Old replaced device had a stale completed setup.json.
	oldState := &SetupState{Server: "https://s", Email: "a@b", DeviceID: "old1", Home: target, Workspace: ws}
	if err := oldState.MarkReady(target, "old ready"); err != nil {
		t.Fatal(err)
	}

	// New device is mid-setup in staging/default home.
	from := filepath.Join(root, "home", ".hearth")
	if err := os.MkdirAll(from, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(from, &Config{Server: "https://s", Email: "a@b", DeviceID: "new1", DeviceName: hostKey()}); err != nil {
		t.Fatal(err)
	}
	newState := &SetupState{Server: "https://s", Email: "a@b", DeviceID: "new1", Home: from}
	if err := newState.MarkDone(from, SetupStageLogin, "signed in"); err != nil {
		t.Fatal(err)
	}

	nh, kept, err := MoveHomeOver(from, ws, "old1")
	if err != nil || !kept || nh != target {
		t.Fatalf("MoveHomeOver: nh=%q kept=%v err=%v", nh, kept, err)
	}
	got := LoadSetupState(target)
	if got == nil {
		t.Fatal("setup.json missing after MoveHomeOver")
	}
	if got.DeviceID != "new1" || !got.Incomplete() || got.Home != target || got.Workspace != ws {
		t.Fatalf("expected active setup.json to win over stale replaced setup.json, got %+v", got)
	}
}

func TestSetupStateMarkFailedClearsReady(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".hearth")
	st := &SetupState{Server: "https://s", Email: "alice@example.com", DeviceID: "dev-1", Home: home}
	if err := st.MarkDone(home, SetupStageLogin, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkReady(home, "ready"); err != nil {
		t.Fatal(err)
	}
	if !st.IsComplete() || st.Incomplete() {
		t.Fatalf("expected complete after MarkReady: %+v", st)
	}

	if err := st.MarkFailed(home, SetupStageDaemon, errors.New("daemon crashed")); err != nil {
		t.Fatal(err)
	}
	reloaded := LoadSetupState(home)
	if reloaded == nil {
		t.Fatal("LoadSetupState returned nil")
	}
	if reloaded.IsComplete() || !reloaded.Incomplete() || reloaded.Ready || reloaded.CompletedAt != 0 {
		t.Fatalf("expected incomplete after MarkFailed on ready state, got %+v", reloaded)
	}
	if _, ok := reloaded.Stage(SetupStageReady); ok {
		t.Fatalf("expected ready stage removed from Stages, got %+v", reloaded.Stages)
	}
	if reloaded.FailedStage != SetupStageDaemon || reloaded.ResumeStage() != SetupStageDaemon {
		t.Fatalf("failed/resume = (%q, %q), want daemon", reloaded.FailedStage, reloaded.ResumeStage())
	}
}

func TestOwnStateIgnoresPreLoginSetupJSON(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	def := DefaultHome()
	if err := SaveConfig(def, &Config{Server: "https://s", Email: "alice@example.com", DeviceID: "dev-1"}); err != nil {
		t.Fatal(err)
	}

	ws := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	wsHome, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	// A failed pre-login setup attempt writes setup.json without config.json.
	preLogin := &SetupState{Server: "https://s", Email: "alice@example.com", Home: wsHome, Workspace: ws}
	if err := preLogin.MarkFailed(wsHome, SetupStageLogin, errors.New("wrong password")); err != nil {
		t.Fatal(err)
	}
	if got := OwnState(wsHome); got != "" {
		t.Fatalf("OwnState with pre-login setup.json = %q, want empty", got)
	}
	if _, ok := MovableLogin(wsHome); !ok {
		t.Fatal("MovableLogin blocked by pre-login setup.json")
	}
	if _, err := MoveHome(def, ws); err != nil {
		t.Fatalf("MoveHome blocked by pre-login setup.json: %v", err)
	}

	// A post-login setup.json (even if config.json is absent) still counts as own state.
	ws2 := filepath.Join(t.TempDir(), "work2")
	if err := os.MkdirAll(ws2, 0o700); err != nil {
		t.Fatal(err)
	}
	wsHome2, err := InitWorkspace(ws2)
	if err != nil {
		t.Fatal(err)
	}
	postLogin := &SetupState{Server: "https://s", Email: "alice@example.com", DeviceID: "dev-2", Home: wsHome2, Workspace: ws2}
	if err := postLogin.MarkDone(wsHome2, SetupStageLogin, "signed in"); err != nil {
		t.Fatal(err)
	}
	if got := OwnState(wsHome2); got != SetupStateFile {
		t.Fatalf("OwnState with post-login setup.json = %q, want %q", got, SetupStateFile)
	}
}
