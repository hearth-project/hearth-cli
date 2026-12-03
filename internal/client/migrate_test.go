package client

import (
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/server"
	"github.com/hearth-project/hearth-cli/internal/server/servertest"
)

// Data survives server migrate (to the configured test backends) and a
// backup into a plain SQLite directory; accounts, tokens, libraries and
// secrets all keep working against the new server.
func TestServerMigrateAndBackup(t *testing.T) {
	en := newEnv(t)
	a := en.machine("a")
	libWrite(t, a, "skills/hello/SKILL.md", "---\nname: hello\ndescription: d\n---\nmigrate body\n")
	if _, err := a.LibPush(false); err != nil {
		t.Fatal(err)
	}
	if err := a.SetSecret(Secret{Name: "TOKEN", Value: []byte("s3cr3t")}); err != nil {
		t.Fatal(err)
	}

	dbURL, blobs := servertest.Backends(t)
	mid := server.Config{DataDir: t.TempDir(), Database: dbURL, Blobs: blobs}
	st, err := server.Migrate(en.cfg, mid, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	if st.Blobs == 0 || st.Rows == 0 || st.MissingBlobs != 0 {
		t.Fatalf("stats %+v", st)
	}
	if _, err := server.Migrate(en.cfg, mid, nil); err == nil {
		t.Fatal("migrated into a non-empty destination")
	}
	backup := server.Config{DataDir: t.TempDir()}
	if _, err := server.Migrate(mid, backup, nil); err != nil {
		t.Fatal(err)
	}

	// The usual upgrade path: SQLite + directory -> PostgreSQL + S3 (when
	// configured for tests; otherwise another SQLite copy).
	upgraded := server.Config{DataDir: t.TempDir(), Database: servertest.Postgres(t), Blobs: servertest.S3(t)}
	if _, err := server.Migrate(backup, upgraded, nil); err != nil {
		t.Fatal(err)
	}

	for name, cfg := range map[string]server.Config{"migrated": mid, "backup": backup, "upgraded": upgraded} {
		cfg.Now, cfg.Logger, cfg.AuthPerMin, cfg.TokenTTL = en.clock.now, log.New(io.Discard, "", 0), 1000, 3650*24*time.Hour
		srv, err := server.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		hs := httptest.NewServer(srv)
		en2 := &env{t: t, url: hs.URL, srv: srv, clock: en.clock}
		b := en2.machine("b-" + name)
		if _, err := b.LibPull(false); err != nil {
			t.Fatalf("%s: lib pull: %v", name, err)
		}
		got, err := os.ReadFile(filepath.Join(LibraryDir(b.Home), "skills/hello/SKILL.md"))
		if err != nil || !strings.Contains(string(got), "migrate body") {
			t.Fatalf("%s: library content %q %v", name, got, err)
		}
		if s, err := b.Secret("TOKEN"); err != nil || string(s.Value) != "s3cr3t" {
			t.Fatalf("%s: secret %q %v", name, s.Value, err)
		}
		// New rows get fresh ids after explicit-id copies.
		if inv, err := srv.CreateInvite(time.Hour); err != nil {
			t.Fatal(err)
		} else if _, err := Register(t.TempDir(), hs.URL, "new-"+name+"@example.com", []byte(pw), inv); err != nil {
			t.Fatalf("%s: register after migrate: %v", name, err)
		}
		hs.Close()
		srv.Close()
	}
}
