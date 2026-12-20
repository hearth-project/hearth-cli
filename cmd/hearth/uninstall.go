package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/skills"
)

const installerPathMarker = "# added by the hearth installer"

// installerRCNames are the shell startup files extended by install.sh.
var installerRCNames = []string{
	".zshrc",
	".zprofile",
	".bashrc",
	".profile",
	".bash_profile",
}

// removeMenuBarApp is the canonical macOS menu bar app uninstall hook.
var removeMenuBarApp = uninstallMenuBarApps

type uninstallOptions struct {
	Yes      bool
	DryRun   bool
	KeepData bool
}

type uninstallEnv struct {
	userHome       func() (string, error)
	hearthHome     func() string
	goos           string
	symlinkDirs    func(userHome string) []string
	installDirs    func(userHome, binDir string) []string
	executablePath func() (string, error)
	binDirEnv      func() string
	installedApps  func() []string
	removeApps     func() ([]string, error)
	lookAgentCLI   func(string) (string, error)
	agyRoot        func() string
	skillTargets   func() map[string]string
	stdinIsTTY     func() bool
	ask            func(string) (string, bool)
}

func defaultApprovedInstallDirs(userHome, binDir string) []string {
	dirs := []string{
		filepath.Join(userHome, ".local", "bin"),
		filepath.Join(userHome, "bin"),
		"/usr/local/bin",
		"/opt/homebrew/bin",
	}
	if binDir != "" {
		dirs = append(dirs, binDir)
	}
	return dirs
}

func defaultUninstallEnv() uninstallEnv {
	return uninstallEnv{
		userHome:   os.UserHomeDir,
		hearthHome: client.Home,
		goos:       runtime.GOOS,
		symlinkDirs: func(userHome string) []string {
			return []string{
				"/opt/homebrew/bin",
				"/usr/local/bin",
				filepath.Join(userHome, "bin"),
			}
		},
		installDirs:    defaultApprovedInstallDirs,
		executablePath: os.Executable,
		binDirEnv:      func() string { return os.Getenv("HEARTH_BIN_DIR") },
		installedApps:  installedAppDirs,
		removeApps:     func() ([]string, error) { return removeMenuBarApp() },
		lookAgentCLI:   client.LookAgentCLI,
		agyRoot:        library.AGYRoot,
		skillTargets:   skillTargets,
		stdinIsTTY:     func() bool { return term.IsTerminal(int(os.Stdin.Fd())) },
		ask:            askLine,
	}
}

func uninstallCmd() *cobra.Command {
	var opts uninstallOptions
	c := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove Hearth from this machine (stop daemon, revoke device, clean rc/skills/MCP, remove app and binary)",
		Long: "Removes what Hearth set up on this machine: stops the background daemon and sshd,\n" +
			"revokes this device on the server, removes managed shell rc blocks and installer PATH\n" +
			"lines, unrenders synced skills/agents and removes unmodified bundled hearth skills,\n" +
			"removes synced MCP servers and the \"hearth\" MCP registration (Codex, DuCX, Claude Code,\n" +
			"AGY), cleans SSH config/keys and temporary credentials, deletes Hearth state in\n" +
			"HEARTH_HOME, removes the macOS menu bar app, unlinks verified installer symlinks, and\n" +
			"deletes the installed hearth binary (non-install dev/temp/Cellar builds are left alone).\n\n" +
			"Only files Hearth recorded as its own are touched; files you edited since rendering,\n" +
			"modified or symlinked skills, unrelated MCP servers, backups in HEARTH_HOME/backup,\n" +
			"your account data on the server, other machines and other accounts are left alone.\n\n" +
			"Use --dry-run to inspect every change without modifying anything, or --keep-data to\n" +
			"preserve HEARTH_HOME (local login, configuration, state, synced skills/MCP and backups)\n" +
			"while stopping local services (daemon and active sshd) and removing the \"hearth\" MCP\n" +
			"registration, unmodified bundled hearth skills, installer PATH entries, macOS menu bar\n" +
			"app, verified installer symlinks and installed binary.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runUninstallWithEnv(cmd, opts, defaultUninstallEnv())
		},
	}
	c.Flags().BoolVarP(&opts.Yes, "yes", "y", false, "uninstall without asking")
	c.Flags().BoolVar(&opts.DryRun, "dry-run", false, "show what would be removed without making any changes")
	c.Flags().BoolVar(&opts.KeepData, "keep-data", false, "keep local Hearth data and configuration in HEARTH_HOME")
	return c
}

func runUninstallWithEnv(cmd *cobra.Command, opts uninstallOptions, env uninstallEnv) error {
	out := cmd.OutOrStdout()

	userHome, err := validateUserHome(env.userHome)
	if err != nil {
		return err
	}
	home := env.hearthHome()
	if err := client.ValidateUninstallHome(home); err != nil {
		return err
	}
	home = filepath.Clean(home)

	cfg, cfgErr := client.LoadConfig(home)

	if opts.DryRun {
		return runUninstallDryRun(out, home, userHome, cfg, cfgErr, opts, env)
	}

	// Gate non-TTY refusal before printing any destructive-action banner.
	if !opts.Yes && !env.stdinIsTTY() {
		_, err := confirmUninstallWithOptions(false, opts.KeepData, home, env.ask, false)
		return err
	}

	if opts.KeepData {
		fmt.Fprintf(out, "Uninstalling Hearth from this machine (keeping local data in %s).\n", home)
	} else {
		fmt.Fprintf(out, "Removing Hearth from this machine (home %s).\n", home)
		switch {
		case cfgErr == nil && cfg != nil:
			fmt.Fprintf(out, "Signed in as %s on %s (device %s). This device will be revoked on the server.\n", cfg.Email, cfg.Server, cfg.DeviceID)
		case errors.Is(cfgErr, client.ErrNotLoggedIn):
			fmt.Fprintln(out, "Not signed in; no server device to revoke.")
		default:
			fmt.Fprintf(out, "Could not read the login (%v); continuing with local cleanup.\n", cfgErr)
		}
	}

	proceed, err := confirmUninstallWithOptions(opts.Yes, opts.KeepData, home, env.ask, env.stdinIsTTY())
	if err != nil {
		return err
	}
	if !proceed {
		fmt.Fprintln(out, "not uninstalled")
		return nil
	}

	var warnings []string
	var errs []error
	addWarn := func(msg string, err error) {
		warnings = append(warnings, msg)
		if err != nil {
			errs = append(errs, err)
		}
	}

	// Step 1: Stop daemon, revoke device (unless --keep-data), and run canonical Decommission.
	status, uerr := client.UninstallWithOptions(home, client.UninstallOptions{KeepData: opts.KeepData})
	for _, line := range status {
		fmt.Fprintln(out, line)
	}
	if uerr != nil {
		addWarn("local/remote cleanup: "+uerr.Error(), uerr)
	}

	// Step 2: Remove the "hearth" MCP server registration (Codex, DuCX, Claude, AGY).
	mcpActions, mcpWarns, mcpErrs := cleanHearthMCPRegistrations(userHome, env.agyRoot(), env.lookAgentCLI, false)
	for _, line := range mcpActions {
		fmt.Fprintln(out, line)
	}
	for i, w := range mcpWarns {
		var e error
		if i < len(mcpErrs) {
			e = mcpErrs[i]
		}
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, e)
	}

	// Step 3: Remove unmodified bundled hearth skills from installed agents.
	skillActions, skillNotes, skillWarns, skillErrs := cleanBundledHearthSkills(env.skillTargets(), false)
	for _, line := range skillActions {
		fmt.Fprintln(out, line)
	}
	for _, note := range skillNotes {
		fmt.Fprintln(out, note)
	}
	for i, w := range skillWarns {
		var e error
		if i < len(skillErrs) {
			e = skillErrs[i]
		}
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, e)
	}

	// Step 4: Remove installer PATH lines from shell rc files safely.
	rcCleaned, rcWarns, rcErrs := cleanInstallerPathLines(userHome, false)
	for _, p := range rcCleaned {
		fmt.Fprintln(out, "removed installer PATH line from "+p)
	}
	for i, w := range rcWarns {
		var e error
		if i < len(rcErrs) {
			e = rcErrs[i]
		}
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, e)
	}

	// Step 5: On macOS, invoke the canonical menu bar app uninstall path.
	if env.goos == "darwin" {
		apps := env.installedApps()
		if len(apps) > 0 {
			removedApps, aerr := env.removeApps()
			for _, p := range removedApps {
				fmt.Fprintln(out, "removed "+p)
			}
			if aerr != nil {
				msg := "menu bar app: " + aerr.Error()
				fmt.Fprintln(out, "warning: "+msg)
				addWarn(msg, aerr)
			}
		}
	}

	// Resolve binary targets and verified installer symlinks before unlinking.
	installDirsFn := env.installDirs
	if installDirsFn == nil {
		installDirsFn = defaultApprovedInstallDirs
	}
	bins, expectedBinPaths, binNotes, binWarns := discoverHearthBinaries(userHome, env.binDirEnv(), env.executablePath, installDirsFn)
	for _, note := range binNotes {
		fmt.Fprintln(out, note)
	}
	for _, w := range binWarns {
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, nil)
	}
	links, _, linkWarns := findVerifiedInstallerSymlinks(env.symlinkDirs(userHome), bins, expectedBinPaths)
	for _, w := range linkWarns {
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, nil)
	}

	// Step 6: Remove verified installer symlinks.
	for _, ln := range links {
		if err := removeVerifiedSymlink(ln); err != nil {
			msg := fmt.Sprintf("could not remove symlink %s: %v (remove manually if needed)", ln.path, err)
			fmt.Fprintln(out, "warning: "+msg)
			addWarn(msg, fmt.Errorf("remove symlink %s: %w", ln.path, err))
			continue
		}
		fmt.Fprintf(out, "removed symlink %s -> %s\n", ln.path, ln.target)
	}

	// Step 7 (last step): Remove the installed hearth binary itself safely.
	for _, b := range bins {
		if err := removeVerifiedBinary(b); err != nil {
			msg := fmt.Sprintf("could not remove binary %s: %v (remove manually if needed)", b.path, err)
			fmt.Fprintln(out, "warning: "+msg)
			addWarn(msg, fmt.Errorf("remove binary %s: %w", b.path, err))
			continue
		}
		fmt.Fprintln(out, "removed "+b.path)
	}

	if len(warnings) > 0 {
		fmt.Fprintln(out, "Warnings (manual attention may be required):")
		for _, w := range warnings {
			fmt.Fprintln(out, "  - "+w)
		}
	}

	if len(errs) > 0 {
		fmt.Fprintln(out, "Hearth uninstall completed with warnings (see above).")
		return errors.Join(errs...)
	}
	if opts.KeepData {
		fmt.Fprintf(out, "Hearth removed (local data kept in %s). Your account and data on the server are kept.\n", home)
		return nil
	}
	fmt.Fprintln(out, "Hearth removed. Your account and data on the server (and any backups) are kept.")
	return nil
}

func runUninstallDryRun(out io.Writer, home, userHome string, cfg *client.Config, cfgErr error, opts uninstallOptions, env uninstallEnv) error {
	fmt.Fprintln(out, "Dry run: showing what hearth uninstall would remove (no changes will be made).")
	fmt.Fprintf(out, "Hearth home: %s\n", home)

	if pid := client.DaemonPID(home); pid != 0 {
		fmt.Fprintf(out, "would stop background daemon (pid %d)\n", pid)
	} else {
		fmt.Fprintln(out, "background daemon: not running")
	}

	if opts.KeepData {
		if client.SSHDActive(home) {
			fmt.Fprintln(out, "would stop hearth sshd and remove its authorized_keys block")
		}
		fmt.Fprintf(out, "would keep local Hearth data and configuration in %s\n", home)
	} else {
		switch {
		case cfgErr == nil && cfg != nil:
			fmt.Fprintf(out, "would revoke remote device %s (%s on %s)\n", cfg.DeviceID, cfg.Email, cfg.Server)
		case errors.Is(cfgErr, client.ErrNotLoggedIn):
			fmt.Fprintln(out, "not signed in; no remote device to revoke")
		default:
			fmt.Fprintf(out, "could not read login (%v); would continue with local cleanup\n", cfgErr)
		}
		plan, err := client.PlanDecommission(home)
		if err != nil {
			return err
		}
		for _, line := range plan {
			fmt.Fprintln(out, line)
		}
	}

	mcpActions, mcpWarns, _ := cleanHearthMCPRegistrations(userHome, env.agyRoot(), env.lookAgentCLI, true)
	for _, line := range mcpActions {
		fmt.Fprintln(out, line)
	}
	for _, w := range mcpWarns {
		fmt.Fprintln(out, "warning: "+w)
	}

	skillActions, skillNotes, skillWarns, _ := cleanBundledHearthSkills(env.skillTargets(), true)
	for _, line := range skillActions {
		fmt.Fprintln(out, line)
	}
	for _, note := range skillNotes {
		fmt.Fprintln(out, note)
	}
	for _, w := range skillWarns {
		fmt.Fprintln(out, "warning: "+w)
	}

	rcCleaned, rcWarns, _ := cleanInstallerPathLines(userHome, true)
	for _, p := range rcCleaned {
		fmt.Fprintln(out, "would remove installer PATH line from "+p)
	}
	for _, w := range rcWarns {
		fmt.Fprintln(out, "warning: "+w)
	}

	if env.goos == "darwin" {
		for _, app := range env.installedApps() {
			fmt.Fprintln(out, "would remove menu bar app "+app)
		}
	}

	installDirsFn := env.installDirs
	if installDirsFn == nil {
		installDirsFn = defaultApprovedInstallDirs
	}
	bins, expectedBinPaths, binNotes, binWarns := discoverHearthBinaries(userHome, env.binDirEnv(), env.executablePath, installDirsFn)
	for _, note := range binNotes {
		fmt.Fprintln(out, note)
	}
	for _, w := range binWarns {
		fmt.Fprintln(out, "warning: "+w)
	}
	links, skippedLinks, linkWarns := findVerifiedInstallerSymlinks(env.symlinkDirs(userHome), bins, expectedBinPaths)
	for _, w := range linkWarns {
		fmt.Fprintln(out, "warning: "+w)
	}
	for _, ln := range links {
		fmt.Fprintf(out, "would remove symlink %s -> %s\n", ln.path, ln.target)
	}
	for _, s := range skippedLinks {
		fmt.Fprintln(out, "would keep "+s)
	}
	for _, b := range bins {
		fmt.Fprintln(out, "would remove binary "+b.path)
	}

	fmt.Fprintln(out, "Dry run complete; no files were modified.")
	return nil
}

// confirmUninstall gates the destructive `hearth uninstall`: --yes or a
// terminal "y"/"yes" proceeds; a non-terminal without --yes is refused with an
// actionable error; and a negative or empty answer cancels (proceed=false, no
// error) so the caller exits cleanly without removing anything.
func confirmUninstall(yes bool, ask func(string) (string, bool), tty bool) (bool, error) {
	return confirmUninstallWithOptions(yes, false, "", ask, tty)
}

func confirmUninstallWithOptions(yes, keepData bool, home string, ask func(string) (string, bool), tty bool) (bool, error) {
	if yes {
		return true, nil
	}
	if !tty {
		if keepData {
			return false, errors.New("uninstalling removes the hearth MCP server, bundled skills, app, PATH entries, symlinks, and binary; re-run with --yes to confirm")
		}
		return false, errors.New("uninstalling removes hearth's files and revokes this device; re-run with --yes to confirm")
	}
	prompt := "Uninstall Hearth from this machine? [y/N] "
	if keepData && home != "" {
		prompt = fmt.Sprintf("Uninstall Hearth from this machine (keeping local data in %s)? [y/N] ", home)
	}
	a, ok := ask(prompt)
	a = strings.TrimSpace(a)
	if !ok || (!strings.EqualFold(a, "y") && !strings.EqualFold(a, "yes")) {
		return false, nil
	}
	return true, nil
}

func validateUserHome(fn func() (string, error)) (string, error) {
	h, err := fn()
	if err != nil || strings.TrimSpace(h) == "" || !filepath.IsAbs(h) {
		return "", errors.New("cannot determine home directory: $HOME is empty or invalid")
	}
	if hasPathTraversal(h) {
		return "", fmt.Errorf("invalid home directory %q: path traversal is not allowed", h)
	}
	clean := filepath.Clean(h)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("invalid home directory %q: cannot target filesystem root", h)
	}
	return clean, nil
}

func hasPathTraversal(p string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// cleanHearthMCPRegistrations removes the "hearth" MCP server registration
// created by installSkillMCP (Codex, DuCX, Claude Code, and AGY's mcp_config.json)
// without touching unrelated MCP servers.
func cleanHearthMCPRegistrations(userHome, agyRoot string, lookAgentCLI func(string) (string, error), dryRun bool) (actions []string, warnings []string, errs []error) {
	if lookAgentCLI != nil {
		cliAgents := []struct {
			name   string
			remove []string
		}{
			{"codex", []string{"mcp", "remove", "hearth"}},
			{"ducx", []string{"mcp", "remove", "hearth"}},
			{"claude", []string{"mcp", "remove", "hearth", "--scope", "user"}},
		}
		for _, a := range cliAgents {
			bin, err := lookAgentCLI(a.name)
			if err != nil {
				continue
			}
			if !agentHasHearthMCP(bin) {
				continue
			}
			if dryRun {
				actions = append(actions, fmt.Sprintf("would remove MCP server \"hearth\" from %s", a.name))
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out, rerr := exec.CommandContext(ctx, bin, a.remove...).CombinedOutput()
			cancel()
			if rerr != nil {
				detail := strings.TrimSpace(string(out))
				msg := fmt.Sprintf("could not remove MCP server \"hearth\" from %s: %v", a.name, rerr)
				if detail != "" {
					msg += " (" + detail + ")"
				}
				warnings = append(warnings, msg)
				errs = append(errs, fmt.Errorf("remove %s MCP server hearth: %w", a.name, rerr))
				continue
			}
			actions = append(actions, fmt.Sprintf("removed MCP server \"hearth\" from %s", a.name))
		}
	}

	if strings.TrimSpace(agyRoot) != "" {
		path := filepath.Join(agyRoot, "mcp_config.json")
		act, warn, err := cleanAGYHearthMCP(path, userHome, agyRoot, dryRun)
		if act != "" {
			actions = append(actions, act)
		}
		if warn != "" {
			warnings = append(warnings, warn)
			errs = append(errs, err)
		}
	}
	return actions, warnings, errs
}

func agentHasHearthMCP(bin string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, bin, "mcp", "get", "hearth").Run() == nil
}

func cleanAGYHearthMCP(path, userHome, agyRoot string, dryRun bool) (action, warn string, err error) {
	allowedRoots := []string{userHome, agyRoot}
	target, perm, ok, warn, err := resolveSafePathInRoots(path, allowedRoots)
	if warn != "" || !ok {
		return "", warn, err
	}
	raw, rerr := readRegularNoFollow(target)
	if errors.Is(rerr, os.ErrNotExist) {
		return "", "", nil
	}
	if rerr != nil {
		return "", fmt.Sprintf("could not read %s: %v", path, rerr), fmt.Errorf("read %s: %w", path, rerr)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", "", nil
	}
	var doc map[string]any
	if jerr := json.Unmarshal(raw, &doc); jerr != nil {
		return "", fmt.Sprintf("skipped %s: invalid JSON (%v)", path, jerr), nil
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return "", "", nil
	}
	if _, exists := servers["hearth"]; !exists {
		return "", "", nil
	}
	if dryRun {
		return fmt.Sprintf("would remove MCP server \"hearth\" from agy (%s)", path), "", nil
	}
	delete(servers, "hearth")
	doc["mcpServers"] = servers
	b, merr := json.MarshalIndent(doc, "", "  ")
	if merr != nil {
		return "", fmt.Sprintf("could not encode %s: %v", path, merr), merr
	}
	if werr := atomicWriteRegularFile(target, append(b, '\n'), perm); werr != nil {
		return "", fmt.Sprintf("could not update %s: %v", path, werr), fmt.Errorf("update %s: %w", path, werr)
	}
	return fmt.Sprintf("removed MCP server \"hearth\" from agy (%s)", path), "", nil
}

// cleanBundledHearthSkills removes unmodified bundled hearth skills (and
// retired bundled skills like hearth-setup) from installed coding agents.
// Symlinked directories, symlinked SKILL.md files, and user-modified copies
// are never deleted.
func cleanBundledHearthSkills(targets map[string]string, dryRun bool) (actions, notes, warnings []string, errs []error) {
	if len(targets) == 0 {
		return nil, nil, nil, nil
	}
	agents := make([]string, 0, len(targets))
	for a := range targets {
		agents = append(agents, a)
	}
	sort.Strings(agents)

	type skillSpec struct {
		name         string
		exactContent string // non-empty for current bundled skills
	}
	var specs []skillSpec
	for _, sk := range skills.All() {
		specs = append(specs, skillSpec{
			name:         sk.Name,
			exactContent: sk.Content + "\n" + skills.Marker + "\n",
		})
	}
	for _, name := range skills.Retired {
		specs = append(specs, skillSpec{name: name})
	}

	for _, agent := range agents {
		skillsRoot := targets[agent]
		if strings.TrimSpace(skillsRoot) == "" {
			continue
		}
		for _, sp := range specs {
			dir := filepath.Join(skillsRoot, sp.name)
			fiDir, err := os.Lstat(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				w := fmt.Sprintf("could not inspect skill directory %s: %v", dir, err)
				warnings = append(warnings, w)
				errs = append(errs, err)
				continue
			}
			if fiDir.Mode()&os.ModeSymlink != 0 || !fiDir.IsDir() {
				notes = append(notes, fmt.Sprintf("kept skill %s (symlink or non-directory, left alone)", dir))
				continue
			}
			p := filepath.Join(dir, "SKILL.md")
			fiFile, err := os.Lstat(p)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				w := fmt.Sprintf("could not inspect skill file %s: %v", p, err)
				warnings = append(warnings, w)
				errs = append(errs, err)
				continue
			}
			if fiFile.Mode()&os.ModeSymlink != 0 || !fiFile.Mode().IsRegular() {
				notes = append(notes, fmt.Sprintf("kept skill %s (symlink or non-regular file, left alone)", p))
				continue
			}
			cur, err := readRegularNoFollow(p)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				w := fmt.Sprintf("could not read skill %s: %v", p, err)
				warnings = append(warnings, w)
				errs = append(errs, err)
				continue
			}
			if !skills.Bundled(cur) || (sp.exactContent != "" && string(cur) != sp.exactContent) {
				notes = append(notes, fmt.Sprintf("kept skill %s (modified or not installed by hearth)", p))
				continue
			}
			if dryRun {
				actions = append(actions, "would remove bundled skill "+p)
				continue
			}
			// Re-verify non-symlink regular file before unlinking.
			curInfo, lerr := os.Lstat(p)
			if errors.Is(lerr, os.ErrNotExist) {
				continue
			}
			if lerr != nil || curInfo.Mode()&os.ModeSymlink != 0 || !curInfo.Mode().IsRegular() {
				w := fmt.Sprintf("refusing to remove skill %s: file changed before removal", p)
				warnings = append(warnings, w)
				errs = append(errs, errors.New(w))
				continue
			}
			if rerr := os.Remove(p); rerr != nil {
				w := fmt.Sprintf("could not remove bundled skill %s: %v", p, rerr)
				warnings = append(warnings, w)
				errs = append(errs, fmt.Errorf("remove skill %s: %w", p, rerr))
				continue
			}
			_ = os.Remove(dir) // only removes dir if now empty
			actions = append(actions, "removed bundled skill "+p)
		}
	}
	return actions, notes, warnings, errs
}

// isInstallerPathLine reports whether line is a PATH line written by install.sh.
func isInstallerPathLine(line string) bool {
	return strings.HasSuffix(strings.TrimSpace(line), installerPathMarker)
}

// stripInstallerPathLines removes installer PATH lines (marked with
// "# added by the hearth installer") along with at most one immediately
// preceding empty line added by the installer, leaving surrounding lines intact.
func stripInstallerPathLines(content string) (string, bool) {
	if !strings.Contains(content, installerPathMarker) {
		return content, false
	}
	var lines []string
	rest := content
	for len(rest) > 0 {
		if idx := strings.IndexByte(rest, '\n'); idx >= 0 {
			lines = append(lines, rest[:idx+1])
			rest = rest[idx+1:]
		} else {
			lines = append(lines, rest)
			rest = ""
		}
	}
	out := make([]string, 0, len(lines))
	removed := false
	for _, l := range lines {
		trimmed := strings.TrimRight(l, "\r\n")
		if isInstallerPathLine(trimmed) {
			removed = true
			if len(out) > 0 && strings.TrimRight(out[len(out)-1], "\r\n") == "" {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, l)
	}
	if !removed {
		return content, false
	}
	return strings.Join(out, ""), true
}

// cleanInstallerPathLines removes the installer PATH line from the user's shell
// rc files without corrupting surrounding lines, permissions, or symlinks.
// Symlinks pointing outside userHome are refused to prevent symlink-swap attacks.
func cleanInstallerPathLines(userHome string, dryRun bool) (cleaned []string, warnings []string, errs []error) {
	for _, name := range installerRCNames {
		rc := filepath.Join(userHome, name)
		target, perm, ok, warn, err := resolveSafePathInRoots(rc, []string{userHome})
		if warn != "" {
			warnings = append(warnings, warn)
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		data, err := readRegularNoFollow(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			w := fmt.Sprintf("could not read %s: %v", rc, err)
			warnings = append(warnings, w)
			errs = append(errs, fmt.Errorf("read %s: %w", rc, err))
			continue
		}
		next, changed := stripInstallerPathLines(string(data))
		if !changed {
			continue
		}
		if dryRun {
			cleaned = append(cleaned, rc)
			continue
		}
		if err := atomicWriteRegularFile(target, []byte(next), perm); err != nil {
			w := fmt.Sprintf("could not update %s: %v", rc, err)
			warnings = append(warnings, w)
			errs = append(errs, fmt.Errorf("update %s: %w", rc, err))
			continue
		}
		cleaned = append(cleaned, rc)
	}
	return cleaned, warnings, errs
}

func resolveSafePathInRoots(path string, roots []string) (target string, perm os.FileMode, ok bool, warn string, err error) {
	fi, lerr := os.Lstat(path)
	if errors.Is(lerr, os.ErrNotExist) {
		return "", 0, false, "", nil
	}
	if lerr != nil {
		return "", 0, false, fmt.Sprintf("could not inspect %s: %v", path, lerr), lerr
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		if !fi.Mode().IsRegular() {
			return "", 0, false, fmt.Sprintf("skipped %s: not a regular file", path), nil
		}
		return path, fi.Mode().Perm(), true, "", nil
	}
	resolved, rerr := filepath.EvalSymlinks(path)
	if rerr != nil {
		return "", 0, false, fmt.Sprintf("skipped %s: dangling or unreadable symlink (%v)", path, rerr), nil
	}
	resolved = filepath.Clean(resolved)
	insideAllowed := false
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		resolvedRoot := canonicalizePath(root)
		rel, relErr := filepath.Rel(resolvedRoot, resolved)
		if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			insideAllowed = true
			break
		}
	}
	if !insideAllowed {
		return "", 0, false, fmt.Sprintf("skipped %s: symlink target %s is outside home directory", path, resolved), nil
	}
	tfi, terr := os.Lstat(resolved)
	if terr != nil {
		return "", 0, false, fmt.Sprintf("could not inspect %s target: %v", path, terr), terr
	}
	if !tfi.Mode().IsRegular() {
		return "", 0, false, fmt.Sprintf("skipped %s: symlink target is not a regular file", path), nil
	}
	return resolved, tfi.Mode().Perm(), true, "", nil
}

func readRegularNoFollow(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return io.ReadAll(f)
}

func atomicWriteRegularFile(path string, data []byte, perm os.FileMode) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite %s: not a regular file", path)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".hearth-rc-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Re-check before rename to guard against symlink swap between read and rename.
	cur, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !cur.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite %s: file type changed", path)
	}
	return os.Rename(tmp, path)
}

type binaryTarget struct {
	path      string
	canonical string
	info      os.FileInfo
}

type verifiedSymlink struct {
	path   string
	target string
}

// discoverHearthBinaries identifies the installed hearth regular binary files
// to remove (~/.local/bin/hearth, validated non-root $HEARTH_BIN_DIR/hearth,
// and os.Executable() only when it resides in an approved install directory).
// Dev builds (./hearth), go-build cache binaries, os.TempDir() binaries,
// Homebrew Cellar paths, and other non-install paths are skipped with an
// informational note. Symlinks at candidate binary locations are never
// followed to delete arbitrary targets.
func discoverHearthBinaries(userHome, binDirEnv string, execFn func() (string, error), installDirsFn func(userHome, binDir string) []string) (bins []binaryTarget, expected, notes, warnings []string) {
	var candidates []string
	defaultBin := filepath.Join(userHome, ".local", "bin", "hearth")
	candidates = append(candidates, defaultBin)
	expected = append(expected, canonicalizePath(defaultBin))

	validatedBinDir := ""
	if strings.TrimSpace(binDirEnv) != "" {
		cleanBinDir := filepath.Clean(binDirEnv)
		if !filepath.IsAbs(binDirEnv) || hasPathTraversal(binDirEnv) || filepath.Dir(cleanBinDir) == cleanBinDir {
			warnings = append(warnings, fmt.Sprintf("ignored invalid HEARTH_BIN_DIR %q", binDirEnv))
		} else {
			validatedBinDir = cleanBinDir
			p := filepath.Join(validatedBinDir, "hearth")
			candidates = append(candidates, p)
			expected = append(expected, canonicalizePath(p))
		}
	}

	if installDirsFn == nil {
		installDirsFn = defaultApprovedInstallDirs
	}
	approvedDirs := map[string]bool{}
	for _, d := range installDirsFn(userHome, validatedBinDir) {
		if strings.TrimSpace(d) == "" {
			continue
		}
		cleanDir := filepath.Clean(d)
		if !filepath.IsAbs(cleanDir) || filepath.Dir(cleanDir) == cleanDir {
			continue
		}
		approvedDirs[canonicalizePath(cleanDir)] = true
	}

	if execFn != nil {
		if exe, err := execFn(); err == nil && strings.TrimSpace(exe) != "" {
			resolved := filepath.Clean(exe)
			if r, rerr := filepath.EvalSymlinks(exe); rerr == nil {
				resolved = filepath.Clean(r)
			}
			if filepath.Base(resolved) == "hearth" {
				dir := canonicalizePath(filepath.Dir(resolved))
				if approvedDirs[dir] {
					candidates = append(candidates, resolved)
				} else {
					notes = append(notes, fmt.Sprintf("skipped binary %s (outside standard Hearth install directories; remove manually if desired)", resolved))
				}
			}
		}
	}

	seen := map[string]bool{}
	for _, p := range candidates {
		clean := filepath.Clean(p)
		if filepath.Base(clean) != "hearth" {
			continue
		}
		fi, err := os.Lstat(clean)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("could not inspect binary %s: %v", clean, err))
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			warnings = append(warnings, fmt.Sprintf("skipped %s: expected regular binary, found symlink", clean))
			continue
		}
		if !fi.Mode().IsRegular() {
			warnings = append(warnings, fmt.Sprintf("skipped %s: not a regular file", clean))
			continue
		}
		canon := canonicalizePath(clean)
		if seen[canon] {
			continue
		}
		duplicate := false
		for _, existing := range bins {
			if os.SameFile(existing.info, fi) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		seen[canon] = true
		bins = append(bins, binaryTarget{path: clean, canonical: canon, info: fi})
	}
	return bins, expected, notes, warnings
}

// findVerifiedInstallerSymlinks checks common PATH dirs for a "hearth" symlink
// whose resolved target matches one of the hearth binaries being removed (or,
// for a dangling symlink left by a partial uninstall, an expected hearth binary
// path). Regular files and symlinks pointing elsewhere are never unlinked.
func findVerifiedInstallerSymlinks(dirs []string, bins []binaryTarget, expected []string) (verified []verifiedSymlink, skipped []string, warnings []string) {
	seen := map[string]bool{}
	expectedSet := map[string]bool{}
	for _, p := range expected {
		expectedSet[filepath.Clean(p)] = true
	}

	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" || !filepath.IsAbs(dir) || hasPathTraversal(dir) {
			continue
		}
		linkPath := filepath.Clean(filepath.Join(dir, "hearth"))
		if seen[linkPath] {
			continue
		}
		seen[linkPath] = true

		fi, err := os.Lstat(linkPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("could not inspect %s: %v", linkPath, err))
			continue
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			// Regular file (or non-symlink): never unlink as a symlink.
			if !matchesBinaryTarget(linkPath, fi, bins) {
				skipped = append(skipped, linkPath+" (not a symlink)")
			}
			continue
		}

		resolved, err := filepath.EvalSymlinks(linkPath)
		if err == nil {
			resolved = filepath.Clean(resolved)
			tfi, statErr := os.Stat(resolved)
			if statErr == nil && tfi.Mode().IsRegular() && matchesBinaryTarget(resolved, tfi, bins) {
				verified = append(verified, verifiedSymlink{path: linkPath, target: resolved})
			} else {
				skipped = append(skipped, fmt.Sprintf("%s -> %s (does not point to this hearth binary)", linkPath, resolved))
			}
			continue
		}

		if errors.Is(err, os.ErrNotExist) {
			raw, rerr := os.Readlink(linkPath)
			if rerr != nil {
				warnings = append(warnings, fmt.Sprintf("could not read symlink %s: %v", linkPath, rerr))
				continue
			}
			target := raw
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(linkPath), raw)
			}
			canonTarget := canonicalizePath(target)
			if expectedSet[canonTarget] {
				verified = append(verified, verifiedSymlink{path: linkPath, target: canonTarget})
			} else {
				skipped = append(skipped, fmt.Sprintf("%s -> %s (dangling symlink not pointing to hearth)", linkPath, raw))
			}
			continue
		}

		warnings = append(warnings, fmt.Sprintf("could not resolve symlink %s: %v", linkPath, err))
	}
	return verified, skipped, warnings
}

func matchesBinaryTarget(path string, fi os.FileInfo, bins []binaryTarget) bool {
	canon := canonicalizePath(path)
	for _, b := range bins {
		if fi != nil && b.info != nil && os.SameFile(fi, b.info) {
			return true
		}
		if canon == b.canonical {
			return true
		}
	}
	return false
}

func removeVerifiedSymlink(ln verifiedSymlink) error {
	fi, err := os.Lstat(ln.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("refusing to unlink %s: no longer a symlink", ln.path)
	}
	// Re-verify the symlink still resolves to the verified target before unlinking.
	if resolved, rerr := filepath.EvalSymlinks(ln.path); rerr == nil {
		if canonicalizePath(resolved) != canonicalizePath(ln.target) {
			return fmt.Errorf("refusing to unlink %s: symlink target changed during uninstall", ln.path)
		}
	} else if errors.Is(rerr, os.ErrNotExist) {
		raw, lerr := os.Readlink(ln.path)
		if lerr != nil {
			return lerr
		}
		target := raw
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(ln.path), raw)
		}
		if canonicalizePath(target) != canonicalizePath(ln.target) {
			return fmt.Errorf("refusing to unlink %s: symlink target changed during uninstall", ln.path)
		}
	} else {
		return rerr
	}
	return os.Remove(ln.path)
}

func removeVerifiedBinary(b binaryTarget) error {
	fi, err := os.Lstat(b.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove %s: no longer a regular file", b.path)
	}
	if b.info != nil && !os.SameFile(fi, b.info) {
		return fmt.Errorf("refusing to remove %s: file changed during uninstall", b.path)
	}
	return os.Remove(b.path)
}

// canonicalizePath resolves symlinks on path or, if path does not exist yet,
// resolves symlinks on its nearest existing ancestor so /var and /private/var
// compare identically on macOS.
func canonicalizePath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if dir != clean {
		return filepath.Join(canonicalizePath(dir), base)
	}
	return clean
}
