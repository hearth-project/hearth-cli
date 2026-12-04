package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/server"
)

func TestSkillBoundExec(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	srv, err := server.New(server.Config{DataDir: t.TempDir(), AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	invite, err := srv.CreateInvite(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	pw := []byte("skill binding test password")
	owner := t.TempDir()
	if _, err := client.Register(owner, httpServer.URL, "owner@example.com", pw, invite); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(owner, httpServer.URL, "owner@example.com", pw, "owner"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_HOME", owner)
	e, err := client.NewEngine(owner)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file-auth")
	for _, s := range []client.Secret{
		{Name: "HEARTH_TEST_PR_TOKEN", Value: []byte("first")},
		{Name: "HEARTH_TEST_OTHER_TOKEN", Value: []byte("other")},
		{Name: "file-auth", Value: []byte("file"), RestoreTo: file},
	} {
		if err := e.SetSecret(s); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) error {
		c := secretCmd()
		c.SetArgs(args)
		return c.Execute()
	}
	must := func(args ...string) {
		t.Helper()
		if err := run(args...); err != nil {
			t.Fatal(err)
		}
	}
	must("bind", "pr-summary", "HEARTH_TEST_PR_TOKEN", "file-auth")
	must("bind", "other", "HEARTH_TEST_OTHER_TOKEN")
	device := t.TempDir()
	if _, err := client.Login(device, httpServer.URL, "owner@example.com", pw, "laptop"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_HOME", device)
	// The shell reports only success or failure and never prints the fixtures.
	check := func(skill, script string) {
		t.Helper()
		must("exec", "--for", skill, "--", "sh", "-c", script, "sh", file)
	}
	check("pr-summary", `test "$HEARTH_TEST_PR_TOKEN" = first && test -z "${HEARTH_TEST_OTHER_TOKEN+x}" && test -f "$1"`)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("temporary credential survived the command")
	}
	check("other", `test "$HEARTH_TEST_OTHER_TOKEN" = other && test -z "${HEARTH_TEST_PR_TOKEN+x}" && test ! -e "$1"`)
	if err := e.SetSecret(client.Secret{Name: "HEARTH_TEST_PR_TOKEN", Value: []byte("rotated")}); err != nil {
		t.Fatal(err)
	}
	check("pr-summary", `test "$HEARTH_TEST_PR_TOKEN" = rotated`)
	if err := run("bind", "pr-summary", "missing"); err == nil {
		t.Fatal("accepted missing credential")
	}
	check("pr-summary", `test "$HEARTH_TEST_PR_TOKEN" = rotated`)
	// An overlapping execution keeps its file even if another run finishes.
	reader, err := client.NewEngine(device)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.RunWithSkill("pr-summary", func([]string) error {
		check("pr-summary", `test -f "$1"`)
		_, err := os.Stat(file)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("shared file survived last run")
	}
	if err := os.WriteFile(file, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run("exec", "--for", "pr-summary", "--", "true"); err == nil {
		t.Fatal("executed with a different local credential")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "local" {
		t.Fatal("modified local credential")
	}
	must("unbind", "pr-summary")
	for _, skill := range []string{"pr-summary", "file-auth", ""} {
		marker := filepath.Join(t.TempDir(), "unexpected")
		if err := run("exec", "--for", skill, "--", "touch", marker); err == nil {
			t.Fatal("unbound skill ran")
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("unbound command executed")
		}
	}
	check("other", `test "$HEARTH_TEST_OTHER_TOKEN" = other`)
}
