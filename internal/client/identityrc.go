package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/paths"
)

func shellDir(home string) string     { return filepath.Join(home, "shell") }
func shellOffPath(home string) string { return filepath.Join(home, "shell-off-here") }

// IdentityRCEnabled reports whether Hearth manages the identity block in
// ~/.bashrc and ~/.zshrc for home (default true; HEARTH_NO_RC=1 or
// `hearth daemon rc off` disables it).
func IdentityRCEnabled(home string) bool {
	if os.Getenv("HEARTH_NO_RC") == "1" {
		return false
	}
	_, err := os.Stat(shellOffPath(home))
	return err != nil
}

// SetIdentityRC enables or disables managed shell RC updates for home.
// Disabling removes any existing managed block and identity script right away.
func SetIdentityRC(home string, on bool) ([]string, error) {
	if !on {
		if err := writeFileAtomic(shellOffPath(home), []byte("disabled\n"), 0o600); err != nil {
			return nil, err
		}
		return removeIdentityRC(home)
	}
	if err := os.Remove(shellOffPath(home)); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	cfg, err := LoadConfig(home)
	if err != nil || cfg.Email == "" {
		return nil, nil
	}
	return EnsureIdentityRC(home, cfg.Email)
}

func rcBegin(script string) string {
	return "# >>> hearth env " + script + " (managed by hearth; disable with `hearth daemon rc off`) >>>"
}
func rcBeginPrefix(script string) string { return "# >>> hearth env " + script + " " }
func rcEnd(script string) string         { return "# <<< hearth env " + script + " <<<" }

func rcBlock(script string) string {
	return rcBegin(script) + "\n[ -f " + shq(script) + " ] && . " + shq(script) + "\n" + rcEnd(script) + "\n"
}

// findRCBlock locates the first managed block for script, matching both the
// current header and legacy headers (such as the old `hearth env uninstall`
// comment).
func findRCBlock(s, script string) (int, int, bool) {
	prefix, endMark := rcBeginPrefix(script), rcEnd(script)
	offset := 0
	for {
		rel := strings.Index(s[offset:], prefix)
		if rel < 0 {
			return 0, 0, false
		}
		i := offset + rel
		if i > 0 && s[i-1] != '\n' {
			offset = i + len(prefix)
			continue
		}
		lineEnd := strings.IndexByte(s[i:], '\n')
		var header string
		if lineEnd < 0 {
			header = s[i:]
		} else {
			header = s[i : i+lineEnd]
		}
		if !strings.HasSuffix(header, ">>>") {
			offset = i + len(prefix)
			continue
		}
		j := strings.Index(s[i:], endMark)
		if j < 0 {
			return 0, 0, false
		}
		end := i + j + len(endMark)
		if end < len(s) && s[end] == '\n' {
			end++
		}
		return i, end, true
	}
}

func stripRCBlock(s, script string) string {
	for {
		start, end, ok := findRCBlock(s, script)
		if !ok {
			return s
		}
		s = s[:start] + s[end:]
	}
}

func installRC(rc, script string) (bool, error) {
	return installRCMode(rc, script, true)
}

// installRCMode writes the managed block into rc. When a block for script is
// already present it is updated in place so user lines appended after it keep
// their order (and unchanged blocks never rewrite the file). When missing, the
// block is appended only if appendIfMissing is true.
func installRCMode(rc, script string, appendIfMissing bool) (bool, error) {
	old, err := os.ReadFile(rc)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	cur := string(old)
	block := rcBlock(script)
	var next string
	if start, end, ok := findRCBlock(cur, script); ok {
		next = cur[:start] + block + stripRCBlock(cur[end:], script)
	} else {
		if !appendIfMissing {
			return false, nil
		}
		next = cur
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		next += block
	}
	if next == cur {
		return false, nil
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(rc); err == nil {
		mode = fi.Mode().Perm()
	}
	return true, writeFileAtomic(rc, []byte(next), mode)
}

func uninstallRC(rc, script string) (bool, error) {
	h, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(h) == "" {
		return false, errors.New("cannot determine home directory")
	}
	target, perm, ok, err := resolveSafeUserFile(rc, h)
	if err != nil || !ok {
		return false, err
	}
	old, err := readRegularNoFollow(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	next := stripRCBlock(string(old), script)
	if next == string(old) {
		return false, nil
	}
	cur, err := os.Lstat(target)
	if err != nil {
		return false, err
	}
	if !cur.Mode().IsRegular() {
		return false, fmt.Errorf("refusing to edit %s: file changed before write", rc)
	}
	return true, writeFileAtomic(target, []byte(next), perm)
}

// On an account several people share, everyone's lines end up in the same
// ~/.bashrc / ~/.zshrc, and a colleague's `export CODEX_HOME=...` decides
// which Codex config every session uses (and so whether it goes through
// this person's gateway). Sessions of this person's own sshd carry
// HEARTH_USER (SetEnv); a managed block kept at the very end of the rc
// files sets this person's agent homes again for those sessions only.
// Everyone else's sessions are left as they are.

func identityScript(home string) string { return filepath.Join(shellDir(home), "identity.sh") }

// replacedHomesPath lists agent homes an earlier identity block exported
// (what processes started before a switch may still use).
func replacedHomesPath(home string) string {
	return filepath.Join(shellDir(home), "identity-replaced.json")
}

// ReplacedAgentHomes returns, per variable (CODEX_HOME, ...), the dirs
// earlier identity blocks exported and the current one no longer does.
func ReplacedAgentHomes(home string) map[string][]string {
	out := map[string][]string{}
	loadJSON(replacedHomesPath(home), &out)
	return out
}

var exportRE = regexp.MustCompile(`(?m)^\s*export ([A-Z_]+)='((?:[^']|'"'"')*)'$`)

// noteReplacedHomes records the agent homes of the block oldBody that the
// block newBody changes.
func noteReplacedHomes(home, oldBody, newBody string) error {
	exports := func(b string) map[string]string {
		m := map[string]string{}
		for _, x := range exportRE.FindAllStringSubmatch(b, -1) {
			m[x[1]] = strings.ReplaceAll(x[2], `'"'"'`, "'")
		}
		return m
	}
	was, now := exports(oldBody), exports(newBody)
	rep := ReplacedAgentHomes(home)
	changed := false
	for _, v := range agentHomeEnv {
		old := was[v]
		if old == "" || old == now[v] {
			continue
		}
		list := []string{old}
		for _, p := range rep[v] {
			if p != old && p != now[v] && len(list) < 8 {
				list = append(list, p)
			}
		}
		rep[v], changed = list, true
	}
	if !changed {
		return nil
	}
	b, err := jsonIndent(rep)
	if err != nil {
		return err
	}
	return writeFileAtomic(replacedHomesPath(home), b, 0o600)
}

// agentHomeExports are the agent config dirs this person uses: the ones
// configured (hearth agents home) and the defaults of the enabled agents.
func agentHomeExports(home string) map[string]string {
	h, _ := os.UserHomeDir()
	defaults := map[string]string{
		"codex":  filepath.Join(h, ".codex"),
		"ducx":   filepath.Join(h, ".baidu-cx"),
		"claude": filepath.Join(h, ".claude"),
		"agy":    filepath.Join(h, ".gemini", "antigravity"),
	}
	homes := AgentHomes(home)
	out := map[string]string{}
	for _, a := range EnabledAgents(home) {
		v, ok := agentHomeEnv[a]
		if !ok {
			continue
		}
		dir := homes[a]
		if dir == "" {
			dir = defaults[a]
		}
		if dir == "" {
			continue
		}
		if ws := WorkspaceOf(home); ws != "" {
			dir = strings.ReplaceAll(dir, "${WORKSPACE}", ws)
		}
		out[v] = paths.Expand(dir)
	}
	return out
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

func rcFiles() []string {
	h, _ := os.UserHomeDir()
	rcs := []string{filepath.Join(h, ".bashrc")}
	if _, err := os.Stat(filepath.Join(h, ".zshrc")); err == nil {
		rcs = append(rcs, filepath.Join(h, ".zshrc"))
	}
	return rcs
}

// isExclusiveWorkspaceLogin reports whether home appears to be the sole Hearth
// login on this Unix account (no ~/.hearth login and no other active workspace
// login for this host). When true, identity.sh may safely fall back to home in
// non-Hearth shells where HEARTH_USER and HEARTH_HOME are unset; when false,
// it restricts exports strictly to HEARTH_USER == email so colleagues sharing
// an account do not collide.
func isExclusiveWorkspaceLogin(home, email string) bool {
	clean := filepath.Clean(home)
	if IsSharedWorkspace(clean) {
		return false
	}
	if _, err := LoadConfig(DefaultHome()); err == nil {
		return false
	}
	for _, l := range LocalWorkspaceLogins() {
		if filepath.Clean(l.Home) != clean || !strings.EqualFold(l.Config.Email, email) {
			return false
		}
	}
	for _, h := range rcIdentityHomes() {
		if filepath.Clean(h) == clean {
			continue
		}
		if cfg, err := LoadConfig(h); err == nil && cfg.DeviceID != "" {
			return false
		}
	}
	return true
}

// identityBody is the script the block sources.
func identityBody(home, email string) string {
	var b strings.Builder
	exclusive := isExclusiveWorkspaceLogin(home, email)
	if exclusive {
		ws := WorkspaceOf(home)
		b.WriteString("# Generated by hearth: sets workspace and agent homes for " + email + " (matched via\n")
		b.WriteString("# HEARTH_USER, or as the sole workspace login on this account when HEARTH_USER/HEARTH_HOME are unset).\n")
		b.WriteString("_hearth_other_ws=0\n")
		b.WriteString("if [ -z \"${HEARTH_USER:-}\" ] && [ -z \"${HEARTH_HOME:-}\" ]; then\n")
		b.WriteString("  _hearth_d=\"${PWD:-}\"\n")
		b.WriteString("  while [ -n \"$_hearth_d\" ]; do\n")
		b.WriteString("    if [ -f \"$_hearth_d/.hearth/workspace.json\" ]; then\n")
		fmt.Fprintf(&b, "      [ \"$_hearth_d\" = %s ] || _hearth_other_ws=1\n", shq(ws))
		b.WriteString("      break\n")
		b.WriteString("    fi\n")
		b.WriteString("    [ \"$_hearth_d\" = \"/\" ] && break\n")
		b.WriteString("    _hearth_d=\"${_hearth_d%/*}\"\n")
		b.WriteString("    [ -n \"$_hearth_d\" ] || _hearth_d=\"/\"\n")
		b.WriteString("  done\n")
		b.WriteString("fi\n")
		fmt.Fprintf(&b, "if [ \"${HEARTH_USER:-}\" = %s ] || { [ -z \"${HEARTH_USER:-}\" ] && [ -z \"${HEARTH_HOME:-}\" ] && [ \"$_hearth_other_ws\" = \"0\" ] && [ ! -f \"${HOME:-}/.hearth/config.json\" ]; }; then\n", shq(email))
	} else {
		b.WriteString("# Generated by hearth: on this shared account, sessions of " + email + "'s own sshd\n")
		b.WriteString("# (HEARTH_USER) use their agent homes, whatever lines before this exported.\n")
		fmt.Fprintf(&b, "if [ \"${HEARTH_USER:-}\" = %s ]; then\n", shq(email))
	}
	fmt.Fprintf(&b, "  export HEARTH_HOME=%s\n", shq(home))
	if ws := WorkspaceOf(home); ws != "" {
		fmt.Fprintf(&b, "  export HEARTH_WORKSPACE=%s\n", shq(ws))
	}
	ex := agentHomeExports(home)
	keys := make([]string, 0, len(ex))
	for k := range ex {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "  export %s=%s\n", k, shq(ex[k]))
	}
	b.WriteString("fi\n")
	if exclusive {
		b.WriteString("unset _hearth_other_ws _hearth_d\n")
	}
	return b.String()
}

func removeIdentityRC(home string) ([]string, error) {
	script := identityScript(home)
	var changed []string
	var errs []error
	for _, rc := range rcFiles() {
		c, err := uninstallRC(rc, script)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if c {
			changed = append(changed, rc)
		}
	}
	_ = os.Remove(script)
	return changed, errors.Join(errs...)
}

// EnsureIdentityRC installs or updates the identity script and rc block for a
// workspace login (unless disabled via `hearth daemon rc off` or HEARTH_NO_RC=1);
// when email is empty or home is not a workspace it removes them. An existing
// block is updated in place without reordering lines after it.
func EnsureIdentityRC(home, email string) ([]string, error) {
	return syncIdentityRC(home, email, true)
}

// RefreshIdentityRC keeps identity.sh up to date during daemon loops and
// upgrades legacy rc headers in place, without re-adding a block the user
// removed or moving an existing block past user-appended lines.
func RefreshIdentityRC(home, email string) ([]string, error) {
	return syncIdentityRC(home, email, false)
}

func syncIdentityRC(home, email string, appendIfMissing bool) ([]string, error) {
	if WorkspaceOf(home) == "" || email == "" {
		return removeIdentityRC(home)
	}
	if !IdentityRCEnabled(home) {
		return nil, nil
	}
	script := identityScript(home)
	if err := os.MkdirAll(filepath.Dir(script), 0o700); err != nil {
		return nil, err
	}
	body := identityBody(home, email)
	if cur, _ := os.ReadFile(script); string(cur) != body {
		if err := noteReplacedHomes(home, string(cur), body); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(script, []byte(body), 0o600); err != nil {
			return nil, err
		}
	}
	var changed []string
	for _, rc := range rcFiles() {
		c, err := installRCMode(rc, script, appendIfMissing)
		if err != nil {
			return changed, err
		}
		if c {
			changed = append(changed, rc)
		}
	}
	return changed, nil
}
