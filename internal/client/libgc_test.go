package client

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanStaleLibTemps(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
	oldTime := now.Add(-30 * time.Minute)
	freshTime := now.Add(-2 * time.Minute)

	mkDir := func(name string, mt time.Time) string {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Join(p, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "sub", "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		return p
	}

	oldMerge := mkDir("library-merge-111", oldTime)
	oldIncoming := mkDir("library.incoming-222", oldTime)
	oldMerged := mkDir("library.merged-333", oldTime)
	freshMerge := mkDir("library-merge-444", freshTime)
	keepLib := mkDir("library", oldTime)
	keepCache := mkDir("cache", oldTime)

	removed := cleanStaleLibTemps(home, now, staleLibTempAge)
	if removed != 3 {
		t.Fatalf("removed %d, want 3", removed)
	}
	for _, gone := range []string{oldMerge, oldIncoming, oldMerged} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected stale temp dir %s to be removed", gone)
		}
	}
	for _, kept := range []string{freshMerge, keepLib, keepCache} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be kept: %v", kept, err)
		}
	}
}

func TestPruneBackups(t *testing.T) {
	home := t.TempDir()
	bdir := BackupDir(home)
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, time.Local)

	mkSnap := func(stamp string, subdirs ...string) string {
		p := filepath.Join(bdir, stamp)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, s := range subdirs {
			if err := os.MkdirAll(filepath.Join(p, s), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}

	// 8 routine snapshots: only newest 5 should survive.
	var routine []string
	for i := 0; i < 8; i++ {
		ts := now.Add(-time.Duration(i+1) * time.Hour).Format("20060102-150405")
		if i == 2 {
			routine = append(routine, mkSnap(ts, "library", "skills-old"))
		} else {
			routine = append(routine, mkSnap(ts, "library"))
		}
	}

	// Empty timestamped dir should be pruned.
	emptyDir := mkSnap(now.Add(-2*time.Hour).Format("20060102-150405") + "-2")

	// Conflict backups: 6 recent (<30d) + 3 ancient (>30d) -> recent 6 kept, ancient 3 pruned (since >= keepRoutine=5).
	var recentConflicts, oldConflicts []string
	for i := 0; i < 6; i++ {
		ts := now.Add(-time.Duration(i+1) * 24 * time.Hour).Format("20060102-150405")
		recentConflicts = append(recentConflicts, mkSnap(ts, "merge-other-copies", "library"))
	}
	for i := 0; i < 3; i++ {
		ts := now.Add(-time.Duration(40+i) * 24 * time.Hour).Format("20060102-150405")
		oldConflicts = append(oldConflicts, mkSnap(ts, "merge-other-copies"))
	}

	// Non-timestamped file must never be touched.
	strayFile := filepath.Join(bdir, "learned.toml.before-tty")
	if err := os.WriteFile(strayFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed := pruneBackups(home, now, 5, 20, 30*24*time.Hour)
	if removed != 7 { // 3 routine + 1 empty + 3 ancient conflicts
		t.Fatalf("removed %d, want 7", removed)
	}
	for i, p := range routine {
		_, err := os.Stat(p)
		if i < 5 && err != nil {
			t.Fatalf("expected recent routine backup %d (%s) kept: %v", i, p, err)
		}
		if i >= 5 && !os.IsNotExist(err) {
			t.Fatalf("expected old routine backup %d (%s) pruned", i, p)
		}
	}
	if _, err := os.Stat(emptyDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty backup dir %s pruned", emptyDir)
	}
	for _, p := range recentConflicts {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected recent conflict backup %s kept: %v", p, err)
		}
	}
	for _, p := range oldConflicts {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected ancient conflict backup %s pruned", p)
		}
	}
	if _, err := os.Stat(strayFile); err != nil {
		t.Fatalf("non-timestamped file %s should be untouched: %v", strayFile, err)
	}
}
