package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/client"
)

// The macOS menu bar app (desktop/macos): built on macOS by CI and served by
// the server next to the client binaries (<dist>/hearth-menubar-darwin.zip).
const menubarZip = "hearth-menubar-darwin.zip"

// Overridable in tests so unit tests never touch /Applications or LaunchServices.
var (
	systemApplicationsDir = "/Applications"
	lsregisterPath        = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
)

func userAppDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Applications", "Hearth.app")
}

func systemAppDir() string {
	if systemApplicationsDir == "" {
		return ""
	}
	return filepath.Join(systemApplicationsDir, "Hearth.app")
}

// appDir returns the canonical Hearth.app target path:
//   - ~/Applications/Hearth.app when present (Hearth's default user-writable
//     location; any duplicate in /Applications is removed on install/update),
//   - /Applications/Hearth.app when only the system copy exists (update in place
//     instead of creating a second copy in ~/Applications),
//   - ~/Applications/Hearth.app when neither exists yet.
func appDir() string {
	user := userAppDir()
	if appPathExists(user) {
		return user
	}
	if sys := systemAppDir(); sys != "" && appPathExists(sys) {
		return sys
	}
	return user
}

func installedAppDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	for _, p := range []string{userAppDir(), systemAppDir()} {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seen[clean] || !appPathExists(clean) {
			continue
		}
		seen[clean] = true
		dirs = append(dirs, clean)
	}
	return dirs
}

func duplicateAppDirs(target string) []string {
	target = filepath.Clean(target)
	var dups []string
	for _, p := range installedAppDirs() {
		if p != target {
			dups = append(dups, p)
		}
	}
	return dups
}

func validAppParent(dir string) bool {
	clean := filepath.Clean(dir)
	for _, p := range []string{userAppDir(), systemAppDir()} {
		if p != "" && clean == filepath.Clean(filepath.Dir(p)) {
			return true
		}
	}
	return false
}

// markMetadataNeverIndex places Spotlight's opt-out marker in dir before any
// temporary .app bundle is extracted or staged there, preventing mds from
// indexing temporary staging bundles as duplicate Applications.
func markMetadataNeverIndex(dir string) error {
	return os.WriteFile(filepath.Join(dir, ".metadata_never_index"), nil, 0644)
}

// unregisterAppBundle removes bundle from macOS LaunchServices while it still
// exists on disk, so deleted or relocated copies do not leave stale entries.
func unregisterAppBundle(bundle string) {
	if runtime.GOOS != "darwin" || lsregisterPath == "" || bundle == "" {
		return
	}
	if _, err := os.Stat(lsregisterPath); err != nil {
		return
	}
	if !appPathExists(bundle) {
		return
	}
	_ = exec.Command(lsregisterPath, "-u", bundle).Run()
}

func removeAppStage(stage string) {
	if stage == "" {
		return
	}
	for _, name := range []string{"Hearth.app", "previous.app"} {
		unregisterAppBundle(filepath.Join(stage, name))
	}
	_ = os.RemoveAll(stage)
}

func removeDuplicateApps(keep string) {
	for _, dup := range duplicateAppDirs(keep) {
		unregisterAppBundle(dup)
		if err := os.RemoveAll(dup); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not remove duplicate %s: %v\n", dup, err)
		}
	}
}

func cleanStaleAppStages(parent, keepStage string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	keepStage = filepath.Clean(keepStage)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), ".hearth-app-") {
			continue
		}
		p := filepath.Clean(filepath.Join(parent, entry.Name()))
		if p == keepStage {
			continue
		}
		removeAppStage(p)
	}
}

func uninstallMenuBarApps() ([]string, error) {
	stopMenuBarApp()
	targets := installedAppDirs()
	if len(targets) == 0 {
		return []string{appDir()}, nil
	}
	var removed []string
	for _, p := range targets {
		unregisterAppBundle(p)
		if err := os.RemoveAll(p); err != nil {
			return removed, err
		}
		removed = append(removed, p)
	}
	return removed, nil
}

func appCmd() *cobra.Command {
	c := &cobra.Command{Use: "app", Short: "The macOS menu bar app: your machines at a glance, and the console in a window"}
	var dataJSON bool
	data := &cobra.Command{Use: "data", Short: "Print the account's overview, library and teams as JSON (the macOS app's own pages read it)", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		if !dataJSON {
			return errors.New("use --json")
		}
		e, err := engine()
		if err != nil {
			return err
		}
		docs, errs, err := e.Portal()
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"docs": docs, "errors": errs})
	}}
	data.Flags().BoolVar(&dataJSON, "json", false, "machine-readable")
	c.AddCommand(data)
	var adminJSON bool
	adminData := &cobra.Command{Use: "admin-data", Short: "Print the administration pages' documents as JSON (admin accounts only; the macOS app reads it)", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		if !adminJSON {
			return errors.New("use --json")
		}
		e, err := engine()
		if err != nil {
			return err
		}
		docs, errs, err := e.AdminPortal()
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"docs": docs, "errors": errs})
	}}
	adminData.Flags().BoolVar(&adminJSON, "json", false, "machine-readable")
	callRun := func(admin bool) func(*cobra.Command, []string) error {
		return func(_ *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			var body json.RawMessage
			if len(args) == 3 {
				if !json.Valid([]byte(args[2])) {
					return errors.New("the body is not valid JSON")
				}
				body = json.RawMessage(args[2])
			}
			var out json.RawMessage
			if admin {
				out, err = e.AdminCall(args[0], args[1], body)
			} else {
				out, err = e.ConsoleCall(args[0], args[1], body)
			}
			if err != nil {
				return err
			}
			if len(out) == 0 {
				out = json.RawMessage("{}")
			}
			fmt.Println(string(out))
			return nil
		}
	}
	adminCall := &cobra.Command{Use: "admin-call METHOD PATH [JSON-BODY]", Short: "Send one request to /v1/admin/... as the signed-in admin and print the JSON reply (the macOS app's admin actions use it)", Args: cobra.RangeArgs(2, 3), RunE: callRun(true)}
	call := &cobra.Command{Use: "call METHOD PATH [JSON-BODY]", Short: "Send one request to /v1/me... or /v1/admin/... as the signed-in user and print the JSON reply (the macOS app's actions use it)", Args: cobra.RangeArgs(2, 3), RunE: callRun(false)}
	c.AddCommand(adminData, adminCall, call)
	var check, jsonOut, yes, prepare bool
	var apply string
	var currentVersion string
	update := &cobra.Command{
		Use:   "update",
		Short: "Check for a newer macOS menu bar app and install it after confirmation",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if runtime.GOOS != "darwin" {
				return errors.New("the menu bar app runs on macOS")
			}
			e, err := engine()
			if err != nil {
				return err
			}
			if apply != "" {
				return applyPreparedMenuBar(e.Home, apply)
			}
			if currentVersion == "" {
				currentVersion = installedMenuBarVersion()
			}
			info, err := menuBarUpdate(e, currentVersion)
			if err != nil {
				return err
			}
			if prepare {
				if !info.Available || !info.Automatic {
					return printJSON("")
				}
				stage, err := prepareMenuBar(e, info.SHA256)
				if err != nil {
					return err
				}
				return printJSON(stage)
			}
			if jsonOut {
				if err := printJSON(info); err != nil {
					return err
				}
			} else if check || !info.Available {
				if info.Available {
					fmt.Printf("a newer Hearth app is available: %s (current %s)\n", info.LatestVersion, displayVersion(info.CurrentVersion))
				} else if info.LatestVersion == "" {
					fmt.Println("the server does not serve the macOS menu bar app")
				} else {
					fmt.Printf("Hearth app is up to date (%s)\n", displayVersion(info.CurrentVersion))
				}
			}
			if check || !info.Available {
				return nil
			}
			if !yes {
				return fmt.Errorf("Hearth app %s is available; run `hearth app update --yes` to install it", info.LatestVersion)
			}
			dst, err := installMenuBar(e)
			if err != nil {
				return err
			}
			if !jsonOut {
				fmt.Printf("updated %s to %s and started it: the flame in the menu bar\n", dst, info.LatestVersion)
			}
			return nil
		},
	}
	update.Flags().BoolVar(&prepare, "prepare-auto", false, "stage an eligible automatic update and print its path as JSON")
	update.Flags().StringVar(&apply, "apply-prepared", "", "activate a staged automatic update")
	update.Flags().BoolVar(&check, "check", false, "only check whether an update is available")
	update.Flags().BoolVar(&jsonOut, "json", false, "print the result as JSON")
	update.Flags().BoolVar(&yes, "yes", false, "download, replace and restart the app")
	update.Flags().StringVar(&currentVersion, "current-version", "", "version currently running in the app bundle")
	c.AddCommand(update)
	install := &cobra.Command{Use: "install", Short: "Install (or update) the menu bar app from your server into ~/Applications and start it", RunE: func(*cobra.Command, []string) error {
		e, err := engine()
		if err != nil {
			return err
		}
		dst, err := installMenuBar(e)
		if err != nil {
			return err
		}
		fmt.Printf("installed %s and started it: the flame in the menu bar\n", dst)
		return nil
	}}
	open := &cobra.Command{Use: "open", Short: "Start the menu bar app", RunE: func(*cobra.Command, []string) error {
		dst := appDir()
		if _, err := os.Stat(dst); err != nil {
			return errors.New("not installed: hearth app install")
		}
		return exec.Command("open", dst).Run()
	}}
	uninstall := &cobra.Command{Use: "uninstall", Short: "Quit and remove the menu bar app", RunE: func(*cobra.Command, []string) error {
		removed, err := uninstallMenuBarApps()
		for _, p := range removed {
			fmt.Println("removed", p)
		}
		return err
	}}
	c.AddCommand(install, open, uninstall)
	return c
}

func fileSHA256(p string) (string, error) { return client.FileSHA256(p) }

// errAppNotServed: the server has no menu bar app to hand out.
var errAppNotServed = errors.New("this server does not serve the menu bar app")

type menuBarManifest struct {
	Apps        map[string]string `json:"apps"`
	AppVersions map[string]string `json:"app_versions,omitempty"` // version stamped in each app (newer servers)
	Version     string            `json:"version"`
	AutoUpdate  *bool             `json:"auto_update,omitempty"`
}

// appVersion is the version of the served menu bar app: the one stamped in
// the app itself when the server reports it, else the release version
// (older servers). The two differ when the app was built with another
// version (CI stamps 0.1.0-ci.<run>); comparing with the release version
// would then offer the same app again after every update.
func (m menuBarManifest) appVersion() string {
	if v := strings.TrimSpace(m.AppVersions[menubarZip]); v != "" {
		return v
	}
	return m.Version
}

type menuBarUpdateInfo struct {
	Automatic      bool   `json:"automatic"`
	Installed      bool   `json:"installed"`
	CurrentVersion string `json:"current_version,omitempty"`
	LatestVersion  string `json:"latest_version,omitempty"`
	Available      bool   `json:"available"`
	SHA256         string `json:"sha256,omitempty"`
}

func displayVersion(v string) string {
	if strings.TrimSpace(v) == "" {
		return "未知版本"
	}
	return v
}

func installedMenuBarVersion() string {
	return menuBarVersionAt(appDir())
}

func menuBarVersionAt(app string) string {
	b, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	re := regexp.MustCompile(`(?s)<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)
	m := re.FindSubmatch(b)
	if len(m) != 2 {
		return ""
	}
	return strings.TrimSpace(string(m[1]))
}

func fetchMenuBarManifest(e *client.Engine) (menuBarManifest, *http.Client, string, error) {
	hc, err := client.HTTPClient(e.Home)
	if err != nil {
		return menuBarManifest{}, nil, "", err
	}
	hc.Timeout = 5 * time.Minute
	base := client.NewAPI(e.Cfg.Server, "", hc).Base
	resp, err := hc.Get(base + "/v1/dist")
	if err != nil {
		return menuBarManifest{}, nil, "", err
	}
	var m menuBarManifest
	decodeErr := json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if decodeErr != nil {
		return menuBarManifest{}, nil, "", decodeErr
	}
	if resp.StatusCode != http.StatusOK {
		return menuBarManifest{}, nil, "", fmt.Errorf("server distribution: status %d", resp.StatusCode)
	}
	return m, hc, base, nil
}

func menuBarUpdate(e *client.Engine, current string) (menuBarUpdateInfo, error) {
	m, _, _, err := fetchMenuBarManifest(e)
	if err != nil {
		return menuBarUpdateInfo{}, err
	}
	want := m.Apps[menubarZip]
	failed, _ := os.ReadFile(filepath.Join(e.Home, "failed-app-update"))
	info := menuBarUpdateInfo{
		Automatic:      client.AutoUpdateEnabled(e.Home) && (m.AutoUpdate == nil || *m.AutoUpdate) && string(failed) != want && !client.DevBuild(current) && !client.DevBuild(m.appVersion()),
		Installed:      installedMenuBarVersion() != "" || appPathExists(appDir()),
		CurrentVersion: current,
		LatestVersion:  m.appVersion(),
		SHA256:         want,
	}
	if want == "" {
		return info, nil
	}
	info.Available = client.VersionNewer(current, info.LatestVersion)
	return info, nil
}

func appPathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// installMenuBar downloads the menu bar app from the logged-in server into
// the resolved Applications directory (replacing an older copy in place and
// cleaning up any duplicate copy), removes the download quarantine and starts
// it. A running copy is stopped first and started again when the swap fails.
// It returns where the app is.
func installMenuBar(e *client.Engine) (string, error) {
	stage, err := prepareMenuBar(e, "")
	if err != nil {
		return "", err
	}
	dst := filepath.Join(filepath.Dir(stage), "Hearth.app")
	return dst, swapMenuBar(e.Home, stage, false)
}

func prepareMenuBar(e *client.Engine, expected string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("the menu bar app runs on macOS")
	}
	m, hc, base, err := fetchMenuBarManifest(e)
	if err != nil {
		return "", err
	}
	want := m.Apps[menubarZip]
	if want == "" {
		return "", fmt.Errorf("%w: %s (its admin puts %s into the dist directory)", errAppNotServed, e.Cfg.Server, menubarZip)
	}
	if expected != "" && (expected != want || !client.AutoUpdateEnabled(e.Home) || (m.AutoUpdate != nil && !*m.AutoUpdate)) {
		return "", nil
	}
	resp, err := hc.Get(base + "/download/" + menubarZip)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: status %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp("", "hearth-app-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		return "", err
	}
	tmp.Close()
	if got, err := fileSHA256(tmp.Name()); err != nil || got != want {
		return "", fmt.Errorf("checksum mismatch for the downloaded app")
	}
	return stageMenuBarArchive(filepath.Dir(appDir()), tmp.Name(), want)
}

func stageMenuBarArchive(parent, archivePath, want string) (string, error) {
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".hearth-app-")
	if err != nil {
		return "", err
	}
	if err := markMetadataNeverIndex(stage); err != nil {
		removeAppStage(stage)
		return "", err
	}
	if out, err := exec.Command("ditto", "-x", "-k", archivePath, stage).CombinedOutput(); err != nil {
		removeAppStage(stage)
		return "", fmt.Errorf("unzip: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(stage, "Hearth.app", "Contents", "MacOS", "Hearth")); err != nil {
		removeAppStage(stage)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "sha256"), []byte(want), 0600); err != nil {
		removeAppStage(stage)
		return "", err
	}
	return stage, nil
}

func applyPreparedMenuBar(home, stage string) error {
	stage = filepath.Clean(stage)
	if !validAppParent(filepath.Dir(stage)) || !strings.HasPrefix(filepath.Base(stage), ".hearth-app-") {
		return errors.New("invalid staged app directory")
	}
	return swapMenuBar(home, stage, true)
}

func swapMenuBar(home, stage string, automatic bool) error {
	stage = filepath.Clean(stage)
	dst := filepath.Join(filepath.Dir(stage), "Hearth.app")
	src := filepath.Join(stage, "Hearth.app")
	backup := filepath.Join(stage, "previous.app")
	defer func() {
		if !appPathExists(backup) {
			removeAppStage(stage)
		}
	}()
	digest, err := os.ReadFile(filepath.Join(stage, "sha256"))
	if err != nil {
		return err
	}
	if _, err := os.Stat(src); err != nil {
		return err
	}
	_ = markMetadataNeverIndex(stage)
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(dst), ".hearth-app.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if automatic && (!client.AutoUpdateEnabled(home) || !client.VersionNewer(menuBarVersionAt(dst), menuBarVersionAt(src))) {
		return nil
	}
	stopped := stopMenuBarApp()
	restart := func() { // put the stopped app back when the swap fails
		if stopped {
			_ = exec.Command("open", dst).Run()
		}
	}
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, backup); err != nil {
			restart()
			return fmt.Errorf("stage old app: %w", err)
		}
	}
	unregisterAppBundle(src)
	if err := os.Rename(src, dst); err != nil {
		if appPathExists(backup) {
			if e := os.Rename(backup, dst); e != nil {
				return e
			}
		}
		restart()
		return err
	}
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", dst).Run()
	args := []string{"-g", dst}
	ready := filepath.Join(stage, "ready")
	if automatic {
		args = append(args, "--args", "--update-ready", ready)
	}
	err = exec.Command("open", args...).Run()
	if automatic && err == nil {
		deadline := time.Now().Add(25 * time.Second)
		for !appPathExists(ready) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if !appPathExists(ready) {
			err = errors.New("new menu bar app did not finish starting")
		}
	}
	if err != nil {
		if appPathExists(backup) {
			stopMenuBarApp()
			if e := os.Rename(dst, src); e != nil {
				return e
			}
			if e := os.Rename(backup, dst); e != nil {
				return e
			}
			restart()
		}
		if automatic {
			_ = os.WriteFile(filepath.Join(home, "failed-app-update"), digest, 0600)
		}
	} else {
		removeDuplicateApps(dst)
		cleanStaleAppStages(filepath.Dir(dst), stage)
	}
	removeAppStage(stage)
	return err
}

// stopMenuBarApp quits this user's running menu bar app, if any, and waits
// until it has exited, so that `open` starts the new bundle instead of
// bringing the old process to the front. When the update was started from
// the app itself, the app is an ancestor of this process, which pkill and
// pgrep skip unless given -a. The app also reads our stdout and stderr:
// SIGPIPE is ignored so that writing there after it is gone does not stop
// the update half way, and this process leaves the app's session so that
// nothing cleaning up after the app takes it along. It reports whether an
// app was running.
func stopMenuBarApp() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	signal.Ignore(syscall.SIGPIPE)
	out, _ := exec.Command("pgrep", "-a", "-x", "-U", strconv.Itoa(os.Getuid()), "Hearth").Output()
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if p, err := strconv.Atoi(f); err == nil && p > 0 && p != os.Getpid() {
			pids = append(pids, p)
		}
	}
	if len(pids) == 0 {
		return false
	}
	for _, p := range pids {
		if p == os.Getppid() {
			_, _ = syscall.Setsid()
		}
	}
	for _, p := range pids {
		_ = syscall.Kill(p, syscall.SIGTERM)
	}
	if !waitExited(pids, 10*time.Second) {
		for _, p := range pids {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		waitExited(pids, 3*time.Second)
	}
	return true
}

// waitExited polls until none of pids is running or d has passed.
func waitExited(pids []int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		running := false
		for _, p := range pids {
			if syscall.Kill(p, 0) == nil {
				running = true
				break
			}
		}
		if !running {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// wantMenuBarApp: `hearth setup` on a Mac that has no menu bar app yet
// installs it (HEARTH_NO_APP=1 or --no-app skips). An installed app is
// updated with `hearth app install`.
func wantMenuBarApp(goos string, noApp bool, envNoApp string, installed bool) bool {
	return goos == "darwin" && !noApp && envNoApp != "1" && !installed
}
