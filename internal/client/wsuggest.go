package client

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	mach "github.com/hearth-project/hearth-cli/internal/machine"
)

// WorkspaceSuggestion is the working directory proposed for a new machine:
// the one the user's machines of the same kind use (same GPU model, else
// the same GPU family such as RTX series, else the same OS and CPU), or
// none (the user's home) when no machine is like this one.
type WorkspaceSuggestion struct {
	Path    string // "" = the user's home (no separate workspace)
	Machine string // the machine it comes from
	Kind    string // what makes it alike: "gpu rtx4090", "rtx family", "linux/x86_64"
	// Missing is the workspace of a more alike machine that cannot be used
	// here: neither it nor its parent directory exists (a disk this machine
	// does not mount). "" when none was skipped.
	Missing        string
	MissingMachine string
}

// WorkspaceUsable reports whether a workspace another machine uses can be
// used here: it exists, or its parent does (the directory is created). A
// path whose parent is missing usually lives on a disk this machine does not
// mount; creating it would put the workspace on the local disk instead.
func WorkspaceUsable(p string) bool {
	if fi, err := os.Stat(p); err == nil {
		return fi.IsDir()
	}
	fi, err := os.Stat(filepath.Dir(filepath.Clean(p)))
	return err == nil && fi.IsDir()
}

var (
	maskedGPU = regexp.MustCompile(`^cf-[a-z]+-([a-z]+?)z+\d*(?:-|$)`)
	modelRE   = regexp.MustCompile(`^([a-z]+)(\d+)`)
)

// gpuFamily turns a normalised GPU model into its accelerator family (rtx4090, rtx5090, ...).
func gpuFamily(gpu string) string {
	gpu = strings.ToLower(gpu)
	switch {
	case gpu == "" || gpu == "none" || gpu == "apple":
		return ""
	case maskedGPU.MatchString(gpu): // vendor-masked model names: cf-oem-rtxzz4-a -> rtx
		return maskedGPU.FindStringSubmatch(gpu)[1]
	}
	if m := modelRE.FindStringSubmatch(gpu); m != nil {
		switch m[1] {
		case "gb", "gh":
			return m[1]
		case "b":
			return "b"
		}
		return m[1] + m[2]
	}
	return nonAliasRE.ReplaceAllString(gpu, "-")
}

// SuggestWorkspace picks the workspace of the most alike, most recently
// seen active device other than self, among those usable here (usable nil
// = all).
func SuggestWorkspace(ds []api.Device, self string, f mach.Facts, usable func(string) bool) WorkspaceSuggestion {
	best, bestScore, bestSeen := WorkspaceSuggestion{}, 0, int64(0)
	missing, missScore, missSeen := WorkspaceSuggestion{}, 0, int64(0)
	for _, d := range ds {
		if d.ID == self || (d.Status != "" && d.Status != "active") {
			continue
		}
		ws, _ := d.Machine["workspace"].(string)
		facts, _ := d.Machine["facts"].(map[string]any)
		if ws == "" || facts == nil {
			continue
		}
		s := func(k string) string { v, _ := facts[k].(string); return v }
		score, kind := 0, ""
		switch {
		case f.GPU != "" && s("gpu") == f.GPU:
			score, kind = 3, "GPU "+f.GPU
		case f.GPU != "" && gpuFamily(s("gpu")) != "" && gpuFamily(s("gpu")) == gpuFamily(f.GPU):
			score, kind = 2, gpuFamily(f.GPU)+" series GPU"
		case f.GPU == "" && s("gpu") == "" && s("os") == f.OS && s("arch") == f.Arch:
			score, kind = 1, f.OS+"/"+f.Arch
		}
		if score == 0 {
			continue
		}
		if usable != nil && !usable(ws) {
			if score > missScore || (score == missScore && d.LastSeen > missSeen) {
				missing, missScore, missSeen = WorkspaceSuggestion{Missing: ws, MissingMachine: d.Name}, score, d.LastSeen
			}
			continue
		}
		if score > bestScore || (score == bestScore && d.LastSeen > bestSeen) {
			best, bestScore, bestSeen = WorkspaceSuggestion{Path: ws, Machine: d.Name, Kind: kind}, score, d.LastSeen
		}
	}
	if missScore > bestScore || (missScore == bestScore && missScore > 0 && missSeen > bestSeen) {
		best.Missing, best.MissingMachine = missing.Missing, missing.MissingMachine
	}
	return best
}

// MoveHome moves a Hearth home (login, keys, library, state) into
// <ws>/.hearth and marks ws as a workspace; across disks it copies and
// then removes the old one. The daemon of from must not be running.
func MoveHome(from, ws string) (string, error) {
	abs, err := filepath.Abs(ws)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	target := WorkspaceHomeHere(abs)
	if owner := homeOwner(from); owner != "" {
		target = WorkspaceHomeFor(abs, owner) // another person may use the directory too
	}
	if filepath.Clean(target) == filepath.Clean(from) {
		return target, nil
	}
	if name := OwnState(target); name != "" {
		return "", fmt.Errorf("%s already holds hearth state (%s)", target, name)
	}
	_ = os.RemoveAll(target)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	// Tools restore flows installed under the home (<home>/opt: Node, agent
	// CLIs) stay where their wrappers point (~/.local/bin/codex → ~/.hearth/opt/...).
	opt, keptOpt := filepath.Join(from, "opt"), ""
	if fi, err := os.Stat(opt); err == nil && fi.IsDir() {
		keptOpt = filepath.Join(filepath.Dir(from), ".hearth-opt-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		if err := os.Rename(opt, keptOpt); err != nil {
			keptOpt = ""
		}
	}
	defer func() {
		if keptOpt != "" {
			_ = os.MkdirAll(from, 0o700)
			_ = os.Rename(keptOpt, opt)
		}
	}()
	if err := os.Rename(from, target); err != nil {
		var le *os.LinkError
		if !errors.As(err, &le) || !errors.Is(le.Err, syscall.EXDEV) {
			return "", err
		}
		if err := copyTreeX(from, target); err != nil {
			_ = os.RemoveAll(target)
			return "", fmt.Errorf("copy %s to %s: %w", from, target, err)
		}
		if err := os.RemoveAll(from); err != nil {
			return "", err
		}
	}
	if _, err := InitWorkspaceHome(abs, target); err != nil {
		return "", err
	}
	rehomeSetupState(target, abs)
	rehomeRC(from, target)
	if cfg, err := readConfig(target); err == nil && !cfg.Ephemeral && !cfg.IsWorker() {
		RememberSetupWorkspace(target, cfg)
	}
	return target, nil
}

// rehomeRC points the rc-file blocks that sourced scripts of the old home
// (restored shell lines, the identity block) at the same scripts in the
// new one.
func rehomeRC(from, to string) {
	h, _ := os.UserHomeDir()
	var scripts []string
	for _, dir := range []string{"shell", "env"} { // restored shell lines, recipe env
		m, _ := filepath.Glob(filepath.Join(to, dir, "*.sh"))
		scripts = append(scripts, m...)
	}
	for _, rc := range []string{".bashrc", ".zshrc", ".profile", ".bash_profile"} {
		rc = filepath.Join(h, rc)
		if _, err := os.Stat(rc); err != nil {
			continue
		}
		for _, s := range scripts {
			rel, _ := filepath.Rel(to, s)
			old := filepath.Join(from, rel)
			if changed, err := uninstallRC(rc, old); err == nil && changed {
				_, _ = installRC(rc, s)
			}
		}
	}
}

// copyTreeX copies a directory with modes and symlinks (a whole home).
func copyTreeX(src, dst string) error {
	return filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(l, to)
		case fi.IsDir():
			return os.MkdirAll(to, fi.Mode().Perm()|0o700)
		case !fi.Mode().IsRegular():
			return nil // sockets, lock files of a stopped daemon
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// ExpandUserDir resolves ~ and $HOME in a directory typed by the user.
func ExpandUserDir(p string) string {
	p = strings.TrimSpace(p)
	h, _ := os.UserHomeDir()
	for _, pre := range []string{"${HOME}", "$HOME", "~"} {
		if rest, ok := strings.CutPrefix(p, pre); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			p = h + rest
			break
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}
