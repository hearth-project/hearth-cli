package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/library"
)

// The most used skills and agents are shared with teams where the user can
// publish, republished when changed, and never for built-in agent roles.
func TestShareTop(t *testing.T) {
	en := newEnv(t)
	en.clock.add(time.Until(en.clock.now())*-1 + time.Second) // rankings use the server's clock: today
	alice := en.machine("alice")
	alice.libTargets(t)
	if err := alice.API.CreateTeam("infer"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	var usage []string
	for i, n := range []int{9, 8, 7, 6, 5, 4} { // s0 most used ... s5 least
		name := "s" + string(rune('0'+i))
		libWrite(t, alice, "skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: skill "+name+"\n---\nsteps\n")
		for j := 0; j < n; j++ {
			b, _ := json.Marshal(map[string]any{"time": now, "event": "get_skill", "skill": name})
			usage = append(usage, string(b))
		}
	}
	libWrite(t, alice, "agents/rev.md", "---\nname: rev\ndescription: reviews\n---\nReview.\n")
	// Agent usage events: two for rev and one for a built-in role.
	for _, a := range []string{"rev", "rev", "explorer"} {
		b, _ := json.Marshal(map[string]any{"time": now, "event": "agent", "agent": a})
		usage = append(usage, string(b))
	}
	if err := os.WriteFile(filepath.Join(alice.Home, "usage.jsonl"), []byte(strings.Join(usage, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := alice.ShareTop(false)
	if err != nil {
		t.Fatal(err)
	}
	shared := map[string]string{}
	for _, r := range res {
		shared[r.Type+"/"+r.Name] = r.Op
	}
	for _, want := range []string{"skill/s0", "skill/s1", "skill/s2", "skill/s3", "skill/s4", "agent/rev"} {
		if shared[want] != "shared" {
			t.Fatalf("%s not shared: %+v", want, res)
		}
	}
	if _, ok := shared["skill/s5"]; ok {
		t.Fatalf("6th skill shared: %+v", res)
	}
	if _, ok := shared["agent/explorer"]; ok {
		t.Fatal("built-in role shared")
	}
	if ag, err := alice.API.UserUsageOf("agent", 30, 10); err != nil || len(ag) != 1 || ag[0].Name != "rev" || ag[0].Count != 2 {
		t.Fatalf("agent usage %+v %v", ag, err)
	}
	// Unchanged items are not uploaded again; a changed one gets a version.
	libWrite(t, alice, "skills/s1/SKILL.md", "---\nname: s1\ndescription: skill s1\n---\nnew steps\n")
	res, _ = alice.ShareTop(false)
	for _, r := range res {
		want := "unchanged"
		if r.Name == "s1" {
			want = "updated"
		}
		if r.Op != want {
			t.Fatalf("%s: %s, want %s", r.Name, r.Op, want)
		}
	}
	// Members cannot publish: nothing for them; share_top = 0 turns it off.
	bob := en.user("bob@example.com", "bob")
	if err := alice.API.SetMember("infer", "bob@example.com", "member"); err != nil {
		t.Fatal(err)
	}
	libWrite(t, bob, "skills/b/SKILL.md", "---\nname: b\ndescription: b\n---\nx\n")
	if res, err := bob.ShareTop(false); err != nil || len(res) != 0 {
		t.Fatalf("member shared: %+v %v", res, err)
	}
	cfg, _ := UserConfig(alice.Home)
	zero := 0
	cfg.Teams = &library.TeamsConfig{ShareTop: &zero}
	if err := SaveUserConfig(alice.Home, cfg); err != nil {
		t.Fatal(err)
	}
	if res, err := alice.ShareTop(false); err != nil || len(res) != 0 {
		t.Fatalf("share_top = 0 still shared: %+v %v", res, err)
	}
}

// Two machines keep one shared latest copy: an unchanged stale copy is
// replaced by the team's version, while a genuine new edit is published
// and becomes the newest version.
func TestShareTopAdoptsTeamVersion(t *testing.T) {
	en := newEnv(t)
	en.clock.add(time.Until(en.clock.now())*-1 + time.Second)
	alice := en.machine("alice")
	alice.libTargets(t)
	if err := alice.API.CreateTeam("infer"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	var usage []string
	for i := 0; i < 5; i++ {
		b, _ := json.Marshal(map[string]any{"time": now, "event": "get_skill", "skill": "s"})
		usage = append(usage, string(b))
	}
	if err := os.WriteFile(filepath.Join(alice.Home, "usage.jsonl"), []byte(strings.Join(usage, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	libWrite(t, alice, "skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\nfrom alice\n")
	if _, err := alice.LibPush(false); err != nil {
		t.Fatal(err)
	}
	alice2 := en.machine("alice2")
	alice2.libTargets(t)
	if _, err := alice2.LibPull(false); err != nil {
		t.Fatal(err)
	}
	res, err := alice.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "shared" {
		t.Fatalf("alice first share: %+v %v", res, err)
	}

	res, err = alice2.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "unchanged" {
		t.Fatalf("alice2 did not adopt the initial version: %+v %v", res, err)
	}
	skill := func(m *machine) string {
		b, _ := os.ReadFile(filepath.Join(LibraryDir(m.Home), "skills/s/SKILL.md"))
		return string(b)
	}
	if !strings.Contains(skill(alice2), "from alice\n") {
		t.Fatalf("alice2 kept the stale copy: %q", skill(alice2))
	}
	pkgs, err := alice.API.Packages("infer")
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 1 || pkgs[0].Version != 1 {
		t.Fatalf("refresh created a version: %+v", pkgs)
	}

	// A real edit on alice becomes v2; alice2's unchanged old copy is
	// replaced automatically.
	libWrite(t, alice, "skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\nfrom alice v2\n")
	res, err = alice.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "updated" {
		t.Fatalf("alice edit did not publish: %+v %v", res, err)
	}
	res, err = alice2.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "refreshed" || res[0].Version != 2 {
		t.Fatalf("alice2 did not adopt v2: %+v %v", res, err)
	}
	if !strings.Contains(skill(alice2), "from alice v2\n") {
		t.Fatalf("alice2 kept the old copy: %q", skill(alice2))
	}
	// A real edit on alice2 becomes v3, and alice adopts it.
	libWrite(t, alice2, "skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\nfrom alice2 v3\n")
	res, err = alice2.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "updated" {
		t.Fatalf("alice2 edit did not publish: %+v %v", res, err)
	}
	res, err = alice.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "refreshed" || res[0].Version != 3 {
		t.Fatalf("alice did not adopt v3: %+v %v", res, err)
	}
	if !strings.Contains(skill(alice), "from alice2 v3\n") {
		t.Fatalf("alice kept the old copy: %q", skill(alice))
	}
	// Removing the package from the team must not make the next auto-share
	// recreate it from this machine.
	if _, err := alice.API.Unpublish("infer", "skill", "s"); err != nil {
		t.Fatal(err)
	}
	res, err = alice.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "removed" {
		t.Fatalf("removed package was shared again: %+v %v", res, err)
	}
	if pkgs, err = alice.API.Packages("infer"); err != nil || len(pkgs) != 0 {
		t.Fatalf("removed package came back: %+v %v", pkgs, err)
	}
}

// The heartbeat tells a connected daemon when a team package changed, so
// it can sync immediately instead of waiting for the 20-minute library
// poll.
func TestHeartbeatTeamRevision(t *testing.T) {
	en := newEnv(t)
	alice := en.machine("alice")
	alice.libTargets(t)
	if err := alice.API.CreateTeam("infer"); err != nil {
		t.Fatal(err)
	}
	before, err := alice.API.HeartbeatState()
	if err != nil {
		t.Fatal(err)
	}
	libWrite(t, alice, "skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\nv1\n")
	if _, _, err := alice.Publish("infer", "skill", "s", false); err != nil {
		t.Fatal(err)
	}
	after, err := alice.API.HeartbeatState()
	if err != nil {
		t.Fatal(err)
	}
	if before.TeamRevision == "" || after.TeamRevision == "" || before.TeamRevision == after.TeamRevision {
		t.Fatalf("team revision did not change: %q -> %q", before.TeamRevision, after.TeamRevision)
	}
	again, err := alice.API.HeartbeatState()
	if err != nil {
		t.Fatal(err)
	}
	if again.TeamRevision != after.TeamRevision {
		t.Fatalf("unchanged team got a new revision: %q -> %q", after.TeamRevision, again.TeamRevision)
	}
}

// Two machines holding identical skill content with differing executable bits
// (0644 vs 0755) must converge instead of ping-ponging versions forever.
func TestShareTopModeOnlyDiffDoesNotPingPong(t *testing.T) {
	en := newEnv(t)
	en.clock.add(time.Until(en.clock.now())*-1 + time.Second)
	alice := en.machine("alice")
	alice.libTargets(t)
	if err := alice.API.CreateTeam("infer"); err != nil {
		t.Fatal(err)
	}
	bob := en.user("bob@example.com", "bob")
	bob.libTargets(t)
	if err := alice.API.SetMember("infer", "bob@example.com", "maintainer"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	writeUsage := func(m *machine, skill string) {
		var lines []string
		for i := 0; i < 5; i++ {
			b, _ := json.Marshal(map[string]any{"time": now, "event": "get_skill", "skill": skill})
			lines = append(lines, string(b))
		}
		if err := os.WriteFile(filepath.Join(m.Home, "usage.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeUsage(alice, "ku-doc-manage")
	writeUsage(bob, "ku-doc-manage")

	body := "---\nname: ku-doc-manage\ndescription: ku\n---\nsteps\n"
	libWrite(t, alice, "skills/ku-doc-manage/SKILL.md", body)
	if err := os.Chmod(filepath.Join(LibraryDir(alice.Home), "skills/ku-doc-manage/SKILL.md"), 0o644); err != nil {
		t.Fatal(err)
	}
	libWrite(t, bob, "skills/ku-doc-manage/SKILL.md", body)
	if err := os.Chmod(filepath.Join(LibraryDir(bob.Home), "skills/ku-doc-manage/SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Alice publishes v1 (0644). Bob adopts v1 and must update SKILL.md to 0644.
	res, err := alice.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "shared" || res[0].Version != 1 {
		t.Fatalf("alice initial share: %+v %v", res, err)
	}
	res, err = bob.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "refreshed" || res[0].Version != 1 {
		t.Fatalf("bob adopt v1: %+v %v", res, err)
	}
	if fi, err := os.Stat(filepath.Join(LibraryDir(bob.Home), "skills/ku-doc-manage/SKILL.md")); err != nil || fi.Mode().Perm()&0o111 != 0 {
		t.Fatalf("bob SKILL.md kept exec bit after adopt: mode=%o err=%v", fi.Mode().Perm(), err)
	}

	// Subsequent rounds must stay completely unchanged at v1.
	for round := 0; round < 4; round++ {
		for name, m := range map[string]*machine{"alice": alice, "bob": bob} {
			res, err := m.ShareTop(false)
			if err != nil || len(res) != 1 || res[0].Op != "unchanged" {
				t.Fatalf("round %d %s: got %+v %v, want unchanged", round, name, res, err)
			}
		}
	}
	pkgs, err := alice.API.Packages("infer")
	if err != nil || len(pkgs) != 1 || pkgs[0].Version != 1 {
		t.Fatalf("expected version to stay at 1, got %+v %v", pkgs, err)
	}

	// Reverse direction: alice chmods +x (genuine edit -> v2), bob must adopt
	// 0755 cleanly and stay at v2.
	if err := os.Chmod(filepath.Join(LibraryDir(alice.Home), "skills/ku-doc-manage/SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = alice.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "updated" || res[0].Version != 2 {
		t.Fatalf("alice chmod +x publish: %+v %v", res, err)
	}
	res, err = bob.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "refreshed" || res[0].Version != 2 {
		t.Fatalf("bob adopt v2: %+v %v", res, err)
	}
	if fi, err := os.Stat(filepath.Join(LibraryDir(bob.Home), "skills/ku-doc-manage/SKILL.md")); err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("bob SKILL.md missing exec bit after adopt v2: mode=%o err=%v", fi.Mode().Perm(), err)
	}
	for round := 0; round < 3; round++ {
		for name, m := range map[string]*machine{"alice": alice, "bob": bob} {
			res, err := m.ShareTop(false)
			if err != nil || len(res) != 1 || res[0].Op != "unchanged" {
				t.Fatalf("v2 round %d %s: got %+v %v, want unchanged", round, name, res, err)
			}
		}
	}
}

// Even if a filesystem cannot preserve a team bundle's exact hash after
// adopt (e.g. a mount that ignores chmod), AdoptedTeam prevents both
// ping-pong republishes and repeated re-adopts.
func TestShareTopAdoptedTeamPreventsLoopOnNoChmodFS(t *testing.T) {
	en := newEnv(t)
	en.clock.add(time.Until(en.clock.now())*-1 + time.Second)
	alice := en.machine("alice")
	alice.libTargets(t)
	if err := alice.API.CreateTeam("infer"); err != nil {
		t.Fatal(err)
	}
	bob := en.user("bob@example.com", "bob")
	bob.libTargets(t)
	if err := alice.API.SetMember("infer", "bob@example.com", "maintainer"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, m := range []*machine{alice, bob} {
		var lines []string
		for i := 0; i < 5; i++ {
			b, _ := json.Marshal(map[string]any{"time": now, "event": "get_skill", "skill": "s"})
			lines = append(lines, string(b))
		}
		if err := os.WriteFile(filepath.Join(m.Home, "usage.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body := "---\nname: s\ndescription: s\n---\nv1\n"
	libWrite(t, alice, "skills/s/SKILL.md", body)
	libWrite(t, bob, "skills/s/SKILL.md", body)
	if err := os.Chmod(filepath.Join(LibraryDir(bob.Home), "skills/s/SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := alice.ShareTop(false); err != nil {
		t.Fatal(err)
	}
	pkgs, err := alice.API.Packages("infer")
	if err != nil || len(pkgs) != 1 {
		t.Fatalf("packages: %+v %v", pkgs, err)
	}
	_, bobLocalSum, _, err := bob.bundleItem("skill", "s", false)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate bob having adopted alice's 0644 bundle on a mount that kept 0755.
	st := loadShareState(bob.Home)
	st.setAdopted("infer", "skill", "s", bobLocalSum, pkgs[0].SHA256)
	if err := st.save(bob.Home); err != nil {
		t.Fatal(err)
	}
	res, err := bob.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "unchanged" {
		t.Fatalf("expected unchanged for already-adopted team version, got %+v %v", res, err)
	}
	// A genuine team v2 still triggers a refresh.
	libWrite(t, alice, "skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\nv2\n")
	if _, err := alice.ShareTop(false); err != nil {
		t.Fatal(err)
	}
	res, err = bob.ShareTop(false)
	if err != nil || len(res) != 1 || res[0].Op != "refreshed" || res[0].Version != 2 {
		t.Fatalf("expected refresh on team v2, got %+v %v", res, err)
	}
}
