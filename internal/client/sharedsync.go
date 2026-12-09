package client

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/library"
)

// adoptTeamPackage replaces this machine's copy with the team's newest
// version. Credential files the team package does not contain are kept:
// they belong to this user, not to the shared package.
func (e *Engine) adoptTeamPackage(team, typ, name, wantSum string) (int64, error) {
	data, version, sum, err := e.API.GetPackage(team, typ, name, 0)
	if err != nil {
		return 0, err
	}
	if wantSum != "" && sum != wantSum {
		return 0, fmt.Errorf("team %s %s %s changed while syncing (now v%d); it will be picked up next time", team, typ, name, version)
	}
	tmpBase, err := os.MkdirTemp("", "hearth-share-adopt-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmpBase)
	tmp := filepath.Join(tmpBase, "x")
	got, err := library.Extract(data, tmp)
	if err != nil {
		return 0, err
	}
	if got != sum {
		return 0, fmt.Errorf("team %s %s %s: content checksum mismatch", team, typ, name)
	}
	lib := library.Library{Root: LibraryDir(e.Home)}
	switch typ {
	case "skill":
		if err := syncSkillTree(tmp, filepath.Join(lib.SkillsDir(), name)); err != nil {
			return 0, err
		}
	case "agent":
		b, err := os.ReadFile(filepath.Join(tmp, "AGENT.md"))
		if err != nil {
			return 0, err
		}
		if err := os.MkdirAll(lib.AgentsDir(), 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(filepath.Join(lib.AgentsDir(), name+".md"), b, 0o644); err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("unknown package type %q", typ)
	}
	return version, nil
}

// syncSkillTree copies the team's files over the local skill and removes
// files that no longer exist in the team copy. Unchanged files are skipped
// (only syncing permissions when needed) to avoid rewriting large binaries on
// slow filesystems. Local credential files are kept: they are intentionally
// absent from the shared package.
func syncSkillTree(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	expected := map[string]bool{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		expected[filepath.ToSlash(rel)] = true
		info, err := d.Info()
		if err != nil {
			return err
		}
		wantMode := info.Mode().Perm() | 0o600
		srcBytes, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if dstInfo, lerr := os.Lstat(target); lerr == nil && dstInfo.Mode().IsRegular() && dstInfo.Size() == info.Size() {
			if dstBytes, rerr := os.ReadFile(target); rerr == nil && bytes.Equal(srcBytes, dstBytes) {
				if dstInfo.Mode().Perm() != wantMode {
					_ = os.Chmod(target, wantMode)
				}
				return nil
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := writeFileAtomic(target, srcBytes, wantMode); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	credentials := map[string]bool{}
	if fs, err := library.ScanSecrets(dst); err == nil {
		for _, f := range fs {
			credentials[filepath.ToSlash(f.File)] = true
		}
	}
	var dirs []string
	err = filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dst && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			if p != dst {
				dirs = append(dirs, p)
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil // editor and VCS state is not part of the shared skill
		}
		rel, _ := filepath.Rel(dst, p)
		rel = filepath.ToSlash(rel)
		if expected[rel] || credentials[rel] {
			return nil
		}
		return os.Remove(p)
	})
	if err != nil {
		return err
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(d) // removes only if empty
	}
	return nil
}
