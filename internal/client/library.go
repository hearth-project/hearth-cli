package client

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/paths"
)

// Library sync: the user's library is uploaded to their private space on
// the server as one versioned bundle (design doc 8.2: plaintext, owner-only).

// LibraryDir is the user's canonical library.
func LibraryDir(home string) string { return filepath.Join(home, "library") }

// RenderManifest records what `lib sync` rendered.
func RenderManifest(home string) string { return filepath.Join(home, "render.json") }

// BackupDir receives anything hearth replaces.
func BackupDir(home string) string { return filepath.Join(home, "backup") }

type libState struct {
	Version    int64  `json:"version"`
	SHA256     string `json:"sha256"`
	SecretsSHA string `json:"secrets_sha256,omitempty"` // credential files of skills (encrypted secrets)
	// SecretFiles are the credential files this library had at the last
	// sync: only those, when gone, delete their secret (a machine that never
	// got a file must not delete another machine's upload), and only those
	// still unchanged here are updated from the server.
	SecretFiles map[string]string `json:"secret_files,omitempty"` // bundle path -> sha256
}

func libStatePath(home string) string { return filepath.Join(home, "library-state.json") }

func loadLibState(home string) (libState, error) {
	var s libState
	err := loadJSON(libStatePath(home), &s)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	return s, err
}

// ErrLibraryConflict means both the local library and the server changed.
var ErrLibraryConflict = errors.New("library changed both locally and on the server")

// SecretsError lists likely credentials that blocked an upload.
type SecretsError struct{ Findings []library.Finding }

func (e *SecretsError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "refusing to upload: %d likely secret(s) in the library:", len(e.Findings))
	for _, f := range e.Findings {
		b.WriteString("\n  " + f.String())
	}
	b.WriteString("\nmove them to an environment variable, mark a documented example with `hearth:allow-secret`, or pass --allow-secrets")
	return b.String()
}

func (a *API) GetLibrary(known int64) (data []byte, version int64, sum string, err error) {
	hdr, err := a.do("GET", "/v1/library", nil, nil, map[string]string{api.HeaderLibraryVersion: strconv.FormatInt(known, 10)}, &data)
	if hdr != nil {
		version, _ = strconv.ParseInt(hdr.Get(api.HeaderLibraryVersion), 10, 64)
		sum = hdr.Get(api.HeaderLibrarySHA256)
	}
	return data, version, sum, err
}

func (a *API) PutLibrary(base int64, sum string, data []byte) (int64, error) {
	var r struct {
		Version int64 `json:"version"`
	}
	_, err := a.do("PUT", "/v1/library", nil, data, map[string]string{
		api.HeaderLibraryVersion: strconv.FormatInt(base, 10), api.HeaderLibrarySHA256: sum}, &r)
	return r.Version, err
}

// LibResult describes a library sync step.
type LibResult struct {
	Op      string // up-to-date, pushed, pulled, empty
	Version int64
}

// LibPush uploads the local library if it changed since the last sync.
// Credential files inside skills go up as encrypted secrets instead of in
// the bundle. When the server changed too, the two are merged.
func (e *Engine) LibPush(allowSecrets bool) (LibResult, error) {
	defer lockLibrary(e.Home)()
	return e.libPush(allowSecrets)
}

func (e *Engine) libPush(allowSecrets bool) (LibResult, error) {
	if _, err := EnsureUserConfig(e.Home); err != nil {
		return LibResult{}, err
	}
	data, sum, secSum, secrets, err := e.libBundle()
	if err != nil {
		return LibResult{}, err
	}
	return e.libPushWith(allowSecrets, data, sum, secSum, secrets)
}

func (e *Engine) libPushWith(allowSecrets bool, data []byte, sum, secSum string, secrets map[string]string) (LibResult, error) {
	if _, err := EnsureUserConfig(e.Home); err != nil {
		return LibResult{}, err
	}
	st, err := loadLibState(e.Home)
	if err != nil {
		return LibResult{}, err
	}
	lib := library.Library{Root: LibraryDir(e.Home)}
	if sum == st.SHA256 && secSum == st.SecretsSHA {
		return LibResult{Op: "up-to-date", Version: st.Version}, nil
	}
	if !allowSecrets {
		// Outside the skills (config, recipes, files) a credential is a
		// mistake to fix, not a file to keep encrypted.
		fs, err := library.ScanSecrets(lib.Root)
		if err != nil {
			return LibResult{}, err
		}
		var bad []library.Finding
		for _, f := range fs {
			if !strings.HasPrefix(filepath.ToSlash(f.File), "skills/") {
				bad = append(bad, f)
			}
		}
		if len(bad) > 0 {
			return LibResult{}, &SecretsError{Findings: bad}
		}
	}
	if secSum != st.SecretsSHA {
		if _, err := e.pushLibSecrets(secrets, st.SecretFiles); err != nil {
			return LibResult{}, fmt.Errorf("credential files of skills: %w", err)
		}
	}
	if sum == st.SHA256 {
		st.SecretsSHA, st.SecretFiles = secSum, fileSums(secrets)
		return LibResult{Op: "pushed", Version: st.Version}, saveJSON(libStatePath(e.Home), st)
	}
	v, err := e.API.PutLibrary(st.Version, sum, data)
	if StatusOf(err) == 409 {
		return e.libMerge()
	}
	if err != nil {
		return LibResult{}, err
	}
	e.saveLibBase(data)
	return LibResult{Op: "pushed", Version: v}, saveJSON(libStatePath(e.Home), libState{Version: v, SHA256: sum, SecretsSHA: secSum, SecretFiles: fileSums(secrets)})
}

// LibPull brings the server's latest library here. Local changes that
// were not pushed yet are merged with it (force: replaced); replaced or
// removed files are backed up in BackupDir first.
func (e *Engine) LibPull(force bool) (LibResult, error) {
	defer lockLibrary(e.Home)()
	return e.libPull(force)
}

func (e *Engine) libPull(force bool) (LibResult, error) {
	_, localSum, secSum, _, err := e.libBundle()
	if err != nil {
		return LibResult{}, err
	}
	return e.libPullWith(force, localSum, secSum)
}

func (e *Engine) libPullWith(force bool, localSum, secSum string) (LibResult, error) {
	e.cleanLibraryArtifacts()
	st, err := loadLibState(e.Home)
	if err != nil {
		return LibResult{}, err
	}
	lib := library.Library{Root: LibraryDir(e.Home)}
	localChanged := localSum != st.SHA256 || secSum != st.SecretsSHA
	known := st.Version
	if localChanged {
		known = -1 // always fetch when local differs, to report precisely
	}
	data, v, sum, err := e.API.GetLibrary(known)
	switch StatusOf(err) {
	case 304:
		return LibResult{Op: "up-to-date", Version: st.Version}, nil
	case 404:
		return LibResult{Op: "empty"}, nil
	}
	if err != nil {
		return LibResult{}, err
	}
	if sum == localSum && !localChanged {
		return LibResult{Op: "up-to-date", Version: v}, nil
	}
	_, statErr := os.Stat(lib.Root)
	if localChanged && !force && !os.IsNotExist(statErr) {
		return e.libMerge()
	}
	tmpBase, err := os.MkdirTemp("", "hearth-lib-incoming-")
	if err != nil {
		return LibResult{}, fmt.Errorf("extract library: %w", err)
	}
	defer os.RemoveAll(tmpBase)
	tmp := filepath.Join(tmpBase, "x")
	got, err := library.Extract(data, tmp)
	if err != nil {
		return LibResult{}, fmt.Errorf("extract library: %w", err)
	}
	if got != sum {
		return LibResult{}, fmt.Errorf("library bundle hash mismatch")
	}
	if err := e.installLibrary(tmp); err != nil {
		return LibResult{}, err
	}
	e.saveLibBase(data)
	_, _ = e.restoreLibSecrets()
	secSum, secrets := e.libSecretsOnly()
	return LibResult{Op: "pulled", Version: v}, saveJSON(libStatePath(e.Home), libState{Version: v, SHA256: sum, SecretsSHA: secSum, SecretFiles: fileSums(secrets)})
}

// installLibrary makes the extracted tree tmp the local library. The
// bundle always carries skills/; config.toml decides whether they live in
// the library or in the user's own directory. When the library already
// exists and skills.dir did not move, files are updated incrementally in
// place so unchanged files are not rewritten on slow shared filesystems.
func (e *Engine) installLibrary(tmp string) error {
	lib := library.Library{Root: LibraryDir(e.Home)}
	newLib := library.Library{Root: tmp}
	newSkills := newLib.SkillsDir()
	extracted := filepath.Join(tmp, "skills")
	externalSkills := filepath.Clean(newSkills) != filepath.Clean(extracted)
	targetSkills := filepath.Join(lib.Root, "skills")
	if externalSkills {
		targetSkills = newSkills
	}
	oldSkills := lib.SkillsDir()
	_, rootErr := os.Stat(lib.Root)

	if rootErr == nil && filepath.Clean(oldSkills) == filepath.Clean(targetSkills) {
		preserve := e.localOnlyLibPreserve(tmp)
		bak := e.nextLibraryBackupDir()
		if !externalSkills {
			if err := syncLibraryDir(tmp, lib.Root, "", bak, preserve); err != nil {
				return err
			}
		} else {
			skillsPreserve := map[string]bool{}
			for bp := range preserve {
				if rest, ok := strings.CutPrefix(bp, "skills/"); ok {
					skillsPreserve[rest] = true
				}
			}
			if err := syncLibraryDir(tmp, lib.Root, "skills", bak, nil); err != nil {
				return err
			}
			if err := syncLibraryDir(extracted, targetSkills, "", filepath.Join(bak, "skills"), skillsPreserve); err != nil {
				return err
			}
		}
		if n := PruneBackups(e.Home); n > 0 && e.Logf != nil {
			e.Logf("library: pruned %d old backup(s)", n)
		}
		return nil
	}

	// Fresh install or skills.dir relocation: carry local-only files into tmp
	// and replace the directory cleanly.
	if rootErr == nil {
		if err := e.keepLocalOnlyLibFiles(tmp); err != nil {
			return fmt.Errorf("keep local-only skill files: %w", err)
		}
	}
	if externalSkills {
		if _, err := os.Stat(extracted); err == nil {
			if err := moveSkills(extracted, newSkills, filepath.Join(BackupDir(e.Home), time.Now().Format("20060102-150405"))); err != nil {
				return err
			}
		}
		if filepath.Clean(oldSkills) != filepath.Clean(newSkills) {
			if _, err := os.Stat(oldSkills); err == nil {
				bak := filepath.Join(BackupDir(e.Home), time.Now().Format("20060102-150405"), "skills-old")
				os.MkdirAll(filepath.Dir(bak), 0o700)
				os.Rename(oldSkills, bak)
			}
		}
	}
	stage := lib.Root + ".incoming-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.Rename(tmp, stage); err != nil {
		// tmp is typically in local OS temp (another filesystem): stage into e.Home.
		if err := copyTree(tmp, stage); err != nil {
			os.RemoveAll(stage)
			return err
		}
	}
	if rootErr == nil {
		bak := e.nextLibraryBackupDir()
		if err := os.MkdirAll(filepath.Dir(bak), 0o700); err != nil {
			os.RemoveAll(stage)
			return err
		}
		if err := os.Rename(lib.Root, bak); err != nil {
			os.RemoveAll(stage)
			return err
		}
	}
	if err := os.Rename(stage, lib.Root); err != nil {
		os.RemoveAll(stage)
		return err
	}
	if n := PruneBackups(e.Home); n > 0 && e.Logf != nil {
		e.Logf("library: pruned %d old backup(s)", n)
	}
	return nil
}

func (e *Engine) nextLibraryBackupDir() string {
	stamp := time.Now().Format("20060102-150405")
	bak := filepath.Join(BackupDir(e.Home), stamp, "library")
	for i := 2; fileExists(bak); i++ { // two syncs within a second
		bak = filepath.Join(BackupDir(e.Home), stamp+"-"+strconv.Itoa(i), "library")
	}
	return bak
}

// syncLibraryDir updates dst in place to match src, writing only files whose
// content or mode changed and removing files absent from src (except dotfiles
// and paths in preserve). Replaced or removed files are backed up under
// backupRoot lazily.
func syncLibraryDir(src, dst, skipTop, backupRoot string, preserve map[string]bool) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	expected := map[string]bool{}
	if _, err := os.Stat(src); err == nil {
		err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(src, p)
			if rel == "." {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if skipTop != "" && (relSlash == skipTop || strings.HasPrefix(relSlash, skipTop+"/")) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			target := filepath.Join(dst, rel)
			if d.IsDir() {
				if fi, lerr := os.Lstat(target); lerr == nil && !fi.IsDir() {
					if backupRoot != "" {
						_ = backupRemovedPath(target, filepath.Join(backupRoot, rel))
					} else {
						_ = os.Remove(target)
					}
				}
				return os.MkdirAll(target, 0o755)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			expected[relSlash] = true
			info, err := d.Info()
			if err != nil {
				return err
			}
			wantMode := info.Mode().Perm()
			if wantMode == 0 {
				wantMode = 0o644
			}
			srcBytes, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			dstInfo, lerr := os.Lstat(target)
			if lerr == nil && dstInfo.Mode().IsRegular() && dstInfo.Size() == info.Size() {
				if dstBytes, rerr := os.ReadFile(target); rerr == nil && bytes.Equal(srcBytes, dstBytes) {
					if dstInfo.Mode().Perm() != wantMode {
						_ = os.Chmod(target, wantMode)
					}
					return nil
				}
			}
			if lerr == nil {
				if backupRoot != "" {
					if dstInfo.IsDir() {
						_ = backupRemovedPath(target, filepath.Join(backupRoot, rel))
					} else if dstInfo.Mode().IsRegular() {
						if oldBytes, rerr := os.ReadFile(target); rerr == nil {
							bakPath := filepath.Join(backupRoot, rel)
							_ = os.MkdirAll(filepath.Dir(bakPath), 0o700)
							_ = os.WriteFile(bakPath, oldBytes, dstInfo.Mode().Perm()|0o600)
						}
					} else {
						_ = os.Remove(target)
					}
				} else if !dstInfo.Mode().IsRegular() {
					_ = os.RemoveAll(target)
				}
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return writeFileAtomic(target, srcBytes, wantMode)
		})
		if err != nil {
			return err
		}
	}

	var dirs []string
	err := filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dst, p)
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if skipTop != "" && (relSlash == skipTop || strings.HasPrefix(relSlash, skipTop+"/")) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			dirs = append(dirs, p)
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if expected[relSlash] || preserve[relSlash] {
			return nil
		}
		if backupRoot != "" {
			return backupRemovedPath(p, filepath.Join(backupRoot, rel))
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

func backupRemovedPath(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return os.RemoveAll(src)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if fi, err := os.Lstat(src); err == nil && fi.Mode().IsRegular() {
		if b, err := os.ReadFile(src); err == nil {
			_ = os.WriteFile(dst, b, fi.Mode().Perm()|0o600)
		}
	}
	return os.RemoveAll(src)
}

// SetSkillsDir moves the single skills copy to dir (portable path) and
// records it in <library>/config.toml, so the choice travels to the
// user's other machines. An empty dir shows the current setting.
func SetSkillsDir(home, dir string) (string, error) {
	lib := library.Library{Root: LibraryDir(home)}
	oldSkills := lib.SkillsDir()
	if dir == "" {
		return oldSkills, nil
	}
	if !paths.Portable(dir) {
		return "", fmt.Errorf("skills dir %q must be absolute or start with ~/, ${HOME}/ or ${WORKSPACE}/", dir)
	}
	target := filepath.Clean(paths.Expand(dir))
	root := filepath.Clean(lib.Root)
	if target == root || strings.HasPrefix(target, root+string(filepath.Separator)) {
		return "", fmt.Errorf("skills dir must be outside the library itself (%s); use the default layout instead", root)
	}
	cfg, err := lib.LoadConfig()
	if err != nil {
		return "", err
	}
	if cfg.Skills == nil {
		cfg.Skills = &library.SkillsConfig{}
	}
	cfg.Skills.Dir = dir
	if err := moveSkills(oldSkills, target, filepath.Join(BackupDir(home), time.Now().Format("20060102-150405"))); err != nil {
		return "", err
	}
	if err := lib.SaveConfig(cfg); err != nil {
		return "", err
	}
	return target, nil
}

// moveSkills merges src into dst: missing entries move over, entries dst
// already has are backed up first (a pull replaces local content).
func moveSkills(src, dst, backup string) error {
	if filepath.Clean(src) == filepath.Clean(dst) {
		return os.MkdirAll(dst, 0o755)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if _, err := os.Lstat(to); err == nil {
			if err := os.MkdirAll(backup, 0o700); err != nil {
				return err
			}
			bak := filepath.Join(backup, e.Name())
			os.RemoveAll(bak)
			if err := os.Rename(to, bak); err != nil {
				return err
			}
		}
		if err := os.Rename(from, to); err != nil {
			// Different filesystems: copy, then drop the source.
			if err := copyTree(from, to); err != nil {
				return err
			}
			os.RemoveAll(from)
		}
	}
	os.Remove(src) // only if now empty
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, info.Mode().Perm())
	})
}

// LibAuto is run periodically by the daemon: push local edits, pull and
// render remote edits; when both changed, merge them.
func (e *Engine) LibAuto() (LibResult, error) {
	r, err := e.libAuto()
	e.recordLibError(err)
	return r, err
}

func (e *Engine) libAuto() (LibResult, error) {
	defer lockLibrary(e.Home)()
	// Credential files uploaded by another machine after this one pulled.
	if _, err := os.Stat(LibraryDir(e.Home)); err == nil {
		if n, err := e.restoreLibSecrets(); err == nil && n > 0 && e.Logf != nil {
			e.Logf("library: %d credential file(s) of skills restored", n)
		}
	}
	st, err := loadLibState(e.Home)
	if err != nil {
		return LibResult{}, err
	}
	data, localSum, secSum, secrets, err := e.libBundle()
	if err != nil {
		return LibResult{}, err
	}
	_, statErr := os.Stat(LibraryDir(e.Home))
	neverSynced := st.SHA256 == "" && os.IsNotExist(statErr)
	var r LibResult
	if (localSum != st.SHA256 || secSum != st.SecretsSHA) && !neverSynced {
		r, err = e.libPushWith(false, data, localSum, secSum, secrets) // a conflict is merged
	} else {
		r, err = e.libPullWith(false, localSum, secSum)
	}
	if err != nil {
		return r, err
	}
	// Every pass: agent homes may have moved (hearth agents isolate) and
	// residents changed; rendering an unchanged library changes nothing.
	_, err = e.Render(false)
	return r, err
}

// libErrorPath remembers the last automatic library sync failure. The
// daemon logs a conflict once and then stays quiet, so `doctor` reads this
// to keep telling the user why their recipes and secrets stopped syncing.
func libErrorPath(home string) string { return filepath.Join(home, "library-error.json") }

type libError struct {
	Error string `json:"error"`
	Time  int64  `json:"time"`
}

func (e *Engine) recordLibError(err error) {
	if err == nil {
		os.Remove(libErrorPath(e.Home))
		return
	}
	_ = saveJSON(libErrorPath(e.Home), libError{Error: err.Error(), Time: time.Now().Unix()})
}

// LibraryError returns the last automatic library sync failure, if any.
func LibraryError(home string) (msg string, when time.Time, ok bool) {
	var le libError
	if err := loadJSON(libErrorPath(home), &le); err != nil || le.Error == "" {
		return "", time.Time{}, false
	}
	return le.Error, time.Unix(le.Time, 0), true
}

// Render renders the library plus linked shared items into every agent.
func (e *Engine) Render(adopt bool) ([]library.Action, error) {
	return e.RenderOpts(library.Options{Adopt: adopt})
}

// RenderOpts is Render with explicit options (Manifest/BackupDir/Extra are filled in).
func (e *Engine) RenderOpts(opt library.Options) ([]library.Action, error) {
	ex, problems := e.Linked()
	opt.Manifest, opt.BackupDir, opt.Extra = RenderManifest(e.Home), BackupDir(e.Home), ex
	if opt.Present == nil {
		opt.Present = AgentSkillDirs(e.Home).Has
	}
	// The enabled agents are a library setting: a pull may just have
	// changed them (a new machine starts with the defaults). Targets set
	// explicitly by the caller are kept.
	if sameTargets(e.LibTargets, e.autoTargets) {
		e.LibTargets = EnabledLibTargets(e.Home)
		e.autoTargets = e.LibTargets
	}
	lib := library.Library{Root: LibraryDir(e.Home)}
	acts, err := library.Render(lib, e.LibTargets, opt)
	if _, cerr := lib.LoadConfig(); cerr != nil {
		acts = append(acts, library.Action{Op: "warn", Item: "config", Detail: cerr.Error()})
	}
	for _, p := range problems {
		acts = append(acts, library.Action{Op: "warn", Detail: p})
	}
	if err != nil || opt.DryRun {
		return acts, err
	}
	// MCP registrations are part of the library too.
	macts, merr := e.RenderMCP(opt.Adopt)
	for _, m := range macts {
		if m.Op != "unchanged" {
			acts = append(acts, library.Action{Path: m.Detail, Item: "mcp:" + m.Agent + "/" + m.Server, Op: m.Op})
		}
	}
	if merr != nil {
		acts = append(acts, library.Action{Item: "mcp", Op: "warn", Detail: merr.Error()})
	}
	return acts, nil
}

func sameTargets(a, b []library.Target) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Root != b[i].Root {
			return false
		}
	}
	return true
}
