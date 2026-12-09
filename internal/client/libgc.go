package client

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// staleLibTempAge guards against removing a temporary directory created by
	// an active sync if flock does not serialize two hosts on a shared filesystem.
	staleLibTempAge = 10 * time.Minute

	// keepRoutineBackups bounds routine library-pull snapshots (<ts>/library or
	// <ts>/skills-old) so backup/ does not grow without limit on shared storage.
	keepRoutineBackups = 5

	// keepConflictBackups and conflictBackupMaxAge keep merge conflicts and
	// adopted user originals longer before pruning.
	keepConflictBackups  = 20
	conflictBackupMaxAge = 30 * 24 * time.Hour
)

var (
	libTempPrefixes = []string{"library-merge-", "library.incoming-", "library.merged-"}
	backupStampRE   = regexp.MustCompile(`^(\d{8}-\d{6})(?:-\d+)?$`)
)

// CleanStaleLibTemps removes orphaned temporary directories left behind by
// interrupted library pulls or merges in home. Caller should hold library.lock;
// directories newer than maxAge are left alone.
func CleanStaleLibTemps(home string, maxAge time.Duration) int {
	return cleanStaleLibTemps(home, time.Now(), maxAge)
}

func cleanStaleLibTemps(home string, now time.Time, maxAge time.Duration) int {
	entries, err := os.ReadDir(home)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || !isLibTempName(entry.Name()) {
			continue
		}
		if maxAge > 0 {
			info, err := entry.Info()
			if err != nil || now.Sub(info.ModTime()) < maxAge {
				continue
			}
		}
		if err := os.RemoveAll(filepath.Join(home, entry.Name())); err == nil {
			removed++
		}
	}
	return removed
}

func isLibTempName(name string) bool {
	for _, p := range libTempPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// PruneBackups applies retention limits to timestamped snapshot directories
// inside BackupDir(home), leaving non-timestamped files untouched.
func PruneBackups(home string) int {
	return pruneBackups(home, time.Now(), keepRoutineBackups, keepConflictBackups, conflictBackupMaxAge)
}

type backupEntry struct {
	name string
	path string
	ts   time.Time
}

func pruneBackups(home string, now time.Time, keepRoutine, keepConflict int, conflictMaxAge time.Duration) int {
	dir := BackupDir(home)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var routine, conflict []backupEntry
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		m := backupStampRE.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		ts, err := time.ParseInLocation("20060102-150405", m[1], now.Location())
		if err != nil {
			if info, ierr := entry.Info(); ierr == nil {
				ts = info.ModTime()
			}
		}
		children, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		if len(children) == 0 {
			if err := os.RemoveAll(full); err == nil {
				removed++
			}
			continue
		}
		if isRoutineBackupChildren(children) {
			routine = append(routine, backupEntry{name: entry.Name(), path: full, ts: ts})
		} else {
			conflict = append(conflict, backupEntry{name: entry.Name(), path: full, ts: ts})
		}
	}
	sortNewestFirst := func(list []backupEntry) {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].ts.Equal(list[j].ts) {
				return list[i].ts.After(list[j].ts)
			}
			return list[i].name > list[j].name
		})
	}
	sortNewestFirst(routine)
	for i := keepRoutine; i < len(routine); i++ {
		if err := os.RemoveAll(routine[i].path); err == nil {
			removed++
		}
	}
	sortNewestFirst(conflict)
	for i, b := range conflict {
		if i < keepRoutine {
			continue
		}
		if i >= keepConflict || (conflictMaxAge > 0 && now.Sub(b.ts) > conflictMaxAge) {
			if err := os.RemoveAll(b.path); err == nil {
				removed++
			}
		}
	}
	return removed
}

func isRoutineBackupChildren(children []os.DirEntry) bool {
	for _, c := range children {
		switch c.Name() {
		case "library", "skills-old":
		default:
			return false
		}
	}
	return len(children) > 0
}

func (e *Engine) cleanLibraryArtifacts() {
	if n := CleanStaleLibTemps(e.Home, staleLibTempAge); n > 0 && e.Logf != nil {
		e.Logf("library: removed %d stale temporary dir(s)", n)
	}
	if n := PruneBackups(e.Home); n > 0 && e.Logf != nil {
		e.Logf("library: pruned %d old backup(s)", n)
	}
}
