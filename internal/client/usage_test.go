package client

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestTeamUsageRanking(t *testing.T) {
	en := newEnv(t)
	alice := en.machine("alice")
	bob := en.user("bob@example.com", "bob")
	alice.API.CreateTeam("t1")
	alice.API.SetMember("t1", "bob@example.com", "member")
	for _, n := range []string{"bench", "profiler"} {
		libWrite(t, alice, "skills/"+n+"/SKILL.md", "---\nname: "+n+"\n---\nx\n")
		alice.Publish("t1", "skill", n, false)
	}
	nowUnix := itoa(time.Now().Unix())
	usage := `{"time":` + nowUnix + `,"event":"get_skill","skill":"bench"}` + "\n" +
		`{"time":` + nowUnix + `,"event":"get_skill","skill":"bench"}` + "\n" +
		`{"time":` + nowUnix + `,"event":"get_skill","skill":"profiler"}` + "\n" +
		`{"time":` + nowUnix + `,"event":"get_skill","skill":"private-thing"}` + "\n"
	os.WriteFile(filepath.Join(bob.Home, "usage.jsonl"), []byte(usage), 0o600)

	u, _ := bob.LocalUsage(time.Now().AddDate(0, 0, -1))
	day := time.Now().UTC().Format(time.DateOnly)
	if u[day]["bench"] != 2 || u[day]["profiler"] != 1 || u[day]["private-thing"] != 1 {
		t.Fatalf("local usage: %v", u)
	}
	en.clock.mu.Lock()
	en.clock.t = time.Now()
	en.clock.mu.Unlock()
	n, err := bob.ShareUsage("t1")
	if err != nil || n != 2 {
		t.Fatalf("share: %d %v", n, err)
	}
	if n, _ := bob.ShareUsage("t1"); n != 2 {
		t.Fatal("re-sharing must be idempotent")
	}
	rs, err := alice.API.TeamUsage("t1", 30)
	if err != nil || len(rs) != 2 || rs[0].Name != "bench" || rs[0].Count != 2 || rs[0].Users != 1 {
		t.Fatalf("ranking: %+v %v", rs, err)
	}
	for _, r := range rs {
		if r.Name == "private-thing" {
			t.Fatal("private skill name left the machine")
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
