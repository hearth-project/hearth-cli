package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hearth-project/hearth-cli/internal/client"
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
	executablePath func() (string, error)
	binDirEnv      func() string
	installedApps  func() []string
	removeApps     func() ([]string, error)
	stdinIsTTY     func() bool
	ask            func(string) (string, bool)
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
		executablePath: os.Executable,
		binDirEnv:      func() string { return os.Getenv("HEARTH_BIN_DIR") },
		installedApps:  installedAppDirs,
		removeApps:     func() ([]string, error) { return removeMenuBarApp() },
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
			"lines, unrenders skills/agents, removes Hearth MCP registrations, SSH config/keys and\n" +
			"temporary credentials, deletes Hearth state in HEARTH_HOME, removes the macOS menu bar\n" +
			"app, unlinks verified installer symlinks, and deletes the hearth binary.\n\n" +
			"Only files Hearth recorded as its own are touched; files you edited since rendering,\n" +
			"backups in HEARTH_HOME/backup, your account data on the server, other machines and\n" +
			"other accounts are left alone.\n\n" +
			"Use --dry-run to inspect every change without modifying anything, or --keep-data to\n" +
			"preserve HEARTH_HOME (local login, configuration, state and backups) while stopping\n" +
			"local services and removing the app, installer PATH entries, symlinks and binary.",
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

func runUninstall(cmd *cobra.Command, yes bool) error {
	return runUninstallWithEnv(cmd, uninstallOptions{Yes: yes}, defaultUninstallEnv())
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

	// Step 2: Remove installer PATH lines from shell rc files safely.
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

	// Step 3: On macOS, invoke the canonical menu bar app uninstall path.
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
	bins, expectedBinPaths, binWarns := discoverHearthBinaries(userHome, env.binDirEnv(), env.executablePath)
	for _, w := range binWarns {
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, nil)
	}
	links, _, linkWarns := findVerifiedInstallerSymlinks(env.symlinkDirs(userHome), bins, expectedBinPaths)
	for _, w := range linkWarns {
		fmt.Fprintln(out, "warning: "+w)
		addWarn(w, nil)
	}

	// Step 4: Remove verified installer symlinks.
	for _, ln := range links {
		if err := removeVerifiedSymlink(ln); err != nil {
			msg := fmt.Sprintf("could not remove symlink %s: %v (remove manually if needed)", ln.path, err)
			fmt.Fprintln(out, "warning: "+msg)
			addWarn(msg, fmt.Errorf("remove symlink %s: %w", ln.path, err))
			continue
		}
		fmt.Fprintf(out, "removed symlink %s -> %s\n", ln.path, ln.target)
	}

	// Step 5 (last step): Remove the installed hearth binary itself safely.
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

	bins, expectedBinPaths, binWarns := discoverHearthBinaries(userHome, env.binDirEnv(), env.executablePath)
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
			return false, errors.New("uninstalling removes the hearth app, PATH entries, symlinks, and binary; re-run with --yes to confirm")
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
	resolvedHome := filepath.Clean(userHome)
	if rh, err := filepath.EvalSymlinks(userHome); err == nil {
		resolvedHome = filepath.Clean(rh)
	}
	for _, name := range installerRCNames {
		rc := filepath.Join(userHome, name)
		target, perm, ok, warn, err := resolveSafeRCPath(rc, resolvedHome)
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

func resolveSafeRCPath(rc, resolvedHome string) (target string, perm os.FileMode, ok bool, warn string, err error) {
	fi, lerr := os.Lstat(rc)
	if errors.Is(lerr, os.ErrNotExist) {
		return "", 0, false, "", nil
	}
	if lerr != nil {
		return "", 0, false, fmt.Sprintf("could not inspect %s: %v", rc, lerr), lerr
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		if !fi.Mode().IsRegular() {
			return "", 0, false, fmt.Sprintf("skipped %s: not a regular file", rc), nil
		}
		return rc, fi.Mode().Perm(), true, "", nil
	}
	resolved, rerr := filepath.EvalSymlinks(rc)
	if rerr != nil {
		return "", 0, false, fmt.Sprintf("skipped %s: dangling or unreadable symlink (%v)", rc, rerr), nil
	}
	resolved = filepath.Clean(resolved)
	rel, relErr := filepath.Rel(resolvedHome, resolved)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", 0, false, fmt.Sprintf("skipped %s: symlink target %s is outside home directory", rc, resolved), nil
	}
	tfi, terr := os.Lstat(resolved)
	if terr != nil {
		return "", 0, false, fmt.Sprintf("could not inspect %s target: %v", rc, terr), terr
	}
	if !tfi.Mode().IsRegular() {
		return "", 0, false, fmt.Sprintf("skipped %s: symlink target is not a regular file", rc), nil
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
// to remove (~/.local/bin/hearth, validated $HEARTH_BIN_DIR/hearth, and the
// resolved os.Executable() when named "hearth"). Symlinks at candidate binary
// locations are never followed to delete arbitrary targets.
func discoverHearthBinaries(userHome, binDirEnv string, execFn func() (string, error)) (bins []binaryTarget, expected []string, warnings []string) {
	var candidates []string
	defaultBin := filepath.Join(userHome, ".local", "bin", "hearth")
	candidates = append(candidates, defaultBin)
	expected = append(expected, canonicalizePath(defaultBin))

	if strings.TrimSpace(binDirEnv) != "" {
		if !filepath.IsAbs(binDirEnv) || hasPathTraversal(binDirEnv) {
			warnings = append(warnings, fmt.Sprintf("ignored invalid HEARTH_BIN_DIR %q", binDirEnv))
		} else {
			p := filepath.Join(filepath.Clean(binDirEnv), "hearth")
			candidates = append(candidates, p)
			expected = append(expected, canonicalizePath(p))
		}
	}

	if execFn != nil {
		if exe, err := execFn(); err == nil && strings.TrimSpace(exe) != "" {
			if resolved, err := filepath.EvalSymlinks(exe); err == nil {
				resolved = filepath.Clean(resolved)
				if filepath.Base(resolved) == "hearth" {
					candidates = append(candidates, resolved)
				}
			} else if filepath.Base(exe) == "hearth" {
				candidates = append(candidates, filepath.Clean(exe))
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
	return bins, expected, warnings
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
