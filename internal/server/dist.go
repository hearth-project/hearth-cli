package server

import (
	"github.com/hearth-project/hearth-cli/skills"

	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// Distribution lets the server hand out client binaries and a one-line
// installer, so a new machine needs nothing but curl.
type Distribution struct {
	BootstrapURL string // optional HTTP origin serving only verified offline bundles
	PublicURL    string // e.g. https://hearth.example.com:8787 (what clients use)
	BinaryPath   string // client binary for the server's own platform (usually os.Executable())
	// Dir optionally holds binaries for other platforms, named
	// hearth-<os>-<arch> (scripts/build-dist.sh); they override BinaryPath.
	Dir     string
	CertPEM []byte // set when the server uses a self-signed certificate
	// PinInstall adds --pinnedpubkey to the one-liner for a self-signed
	// server. Off by default: plain -k downloads the installer, which then
	// pins the embedded certificate for every later connection (trust on
	// first use), the usual trade-off inside a private network.
	PinInstall bool
	// NoAutoUpdate tells client daemons not to install new builds by
	// themselves (they still can with `hearth self-update`).
	NoAutoUpdate bool
	// Version of the served builds: <Dir>/VERSION (scripts/build-dist.sh),
	// else the server's own version.
	Version string
}

// distBinary is one downloadable client build.
type distBinary struct {
	path, sha256 string
}

type distState struct {
	Distribution
	bins map[string]distBinary // hearth-<os>-<arch>
	apps map[string]distBinary // desktop apps, e.g. hearth-menubar-darwin.zip (hearth app install)
	// appVersions: the version stamped in each app, when its archive has a
	// readable one; `hearth app update` compares the installed app with it.
	appVersions map[string]string
	bundles     map[string]offlineBundle
	pin         string
}

// distNameRE limits served names to the platforms the client supports.
var distNameRE = regexp.MustCompile(`^hearth-(linux|darwin)-(amd64|arm64)$`)

// distAppRE: desktop apps in the dist dir (the macOS menu bar app, built on
// macOS by CI: desktop/macos), served next to the binaries.
var distAppRE = regexp.MustCompile(`^hearth-menubar-darwin\.zip$`)

// appVersionRE finds the version in a macOS app's Info.plist.
var appVersionRE = regexp.MustCompile(`(?s)<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)

// zipAppVersion reads the version stamped in the app inside a desktop app
// archive (Hearth.app/Contents/Info.plist of hearth-menubar-darwin.zip). It
// need not be the release's VERSION: a CI build stamps 0.1.0-ci.<run>, and
// an app compared with the release version would be offered again after
// every update. "" when the archive has no readable version.
func zipAppVersion(p string) string {
	z, err := zip.OpenReader(p)
	if err != nil {
		return ""
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name != "Hearth.app/Contents/Info.plist" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return ""
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, 1<<20))
		if err != nil {
			return ""
		}
		if m := appVersionRE.FindSubmatch(b); m != nil {
			return strings.TrimSpace(string(m[1]))
		}
		return ""
	}
	return ""
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// names returns the available binaries, sorted.
func (d *distState) names() []string {
	out := make([]string, 0, len(d.bins))
	for n := range d.bins {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func newDist(d *Distribution) (*distState, error) {
	if d == nil || d.PublicURL == "" || d.BinaryPath == "" {
		return nil, nil
	}
	if strings.ContainsAny(d.PublicURL, "'\"`$\\ \n") {
		return nil, fmt.Errorf("invalid public URL %q", d.PublicURL)
	}
	ds := &distState{Distribution: *d, bins: map[string]distBinary{}, apps: map[string]distBinary{}, appVersions: map[string]string{}}
	own := fmt.Sprintf("hearth-%s-%s", runtime.GOOS, runtime.GOARCH)
	sum, err := fileSHA256(d.BinaryPath)
	if err != nil {
		return nil, err
	}
	ds.bins[own] = distBinary{d.BinaryPath, sum}
	if d.Dir != "" {
		entries, err := os.ReadDir(d.Dir)
		if err != nil {
			return nil, fmt.Errorf("dist dir: %w", err)
		}
		for _, e := range entries {
			isBin, isApp := distNameRE.MatchString(e.Name()), distAppRE.MatchString(e.Name())
			if !(isBin || isApp) || !e.Type().IsRegular() {
				continue
			}
			p := filepath.Join(d.Dir, e.Name())
			sum, err := fileSHA256(p)
			if err != nil {
				return nil, err
			}
			if isApp {
				ds.apps[e.Name()] = distBinary{p, sum}
				if v := zipAppVersion(p); v != "" {
					ds.appVersions[e.Name()] = v
				}
				continue
			}
			ds.bins[e.Name()] = distBinary{p, sum}
		}
	}
	if d.Dir != "" {
		if b, err := os.ReadFile(filepath.Join(d.Dir, "VERSION")); err == nil {
			ds.Version = strings.TrimSpace(string(b))
		}
	}
	ds.PublicURL = strings.TrimRight(ds.PublicURL, "/")
	if len(d.CertPEM) > 0 {
		if ds.pin, err = SPKIPin(d.CertPEM); err != nil {
			return nil, err
		}
	}
	if ds.BootstrapURL != "" {
		if err := ds.prepareBundles(); err != nil {
			return nil, err
		}
	}
	return ds, nil
}

// InstallCommand is the one-liner to run on a new machine.
func (s *Server) InstallCommand() string {
	return s.installCommand(false)
}

func (s *Server) installCommand(pin bool) string {
	d := s.dist
	if d == nil {
		return ""
	}
	flags := ""
	if d.pin != "" {
		flags = " -k"
		if pin || d.PinInstall {
			flags += " --pinnedpubkey '" + d.pin + "'"
		}
	}
	// The final sh supplies $0 so appended setup arguments reach "$@".
	return `setup=$(curl -fsSL --connect-timeout 10 -m 60` + flags + " " + d.PublicURL + `/install.sh) && sh -c "${setup:?empty Hearth installer}" sh`
}

const installTemplate = `#!/bin/sh
# hearth installer generated by @URL@
set -eu
URL='@URL@'

os=$(uname -s | tr 'A-Z' 'a-z')
arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac
BIN="hearth-$os-$arch"
case "$BIN" in
@CASES@
  *) echo "hearth: no build for $os-$arch on this server (available: @NAMES@)" >&2; exit 1 ;;
esac

# Minimum OS versions for the Go 1.26 CLI distributions.
case "$os" in
  linux) platform="Linux kernel"; minimum=3.2; release=$(uname -r) ;;
  darwin) platform=macOS; minimum=12; release=$(SYSTEM_VERSION_COMPAT=0 sw_vers -productVersion) ;;
esac
if ! LC_ALL=C awk -v release="$release" -v minimum="$minimum" 'BEGIN {
  if (release !~ /^[0-9]+[.][0-9]+([.-]|$)/ && release !~ /^[0-9]+$/) exit 1
  split(release, v, /[.]/); split(minimum, m, /[.]/)
  exit !(v[1]+0 > m[1]+0 || (v[1]+0 == m[1]+0 && v[2]+0 >= m[2]+0))
}'; then
  echo "Hearth cannot run on $platform $release. $platform $minimum or newer is required." >&2
  exit 1
fi

BIN_DIR="${HEARTH_BIN_DIR:-$HOME/.local/bin}"
AS_HOME="${HEARTH_HOME:-$HOME/.hearth}"
mkdir -p "$BIN_DIR" "$AS_HOME"
chmod 700 "$AS_HOME"
@CA_BLOCK@
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
if [ "${HEARTH_VERBOSE:-}" = "1" ]; then
  printf 'Downloading Hearth for %s-%s\n' "$os" "$arch"
elif [ -t 1 ]; then
  echo "Installing Hearth..."
fi
@FETCH@
if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum "$tmp" | cut -d' ' -f1); else got=$(shasum -a 256 "$tmp" | cut -d' ' -f1); fi
if [ "$got" != "$SHA256" ]; then
  echo "hearth: checksum mismatch for downloaded binary" >&2
  exit 1
fi
chmod 755 "$tmp"
mv "$tmp" "$BIN_DIR/hearth"
trap - EXIT
if [ "${1:-}" = "--install-only" ] || [ "${HEARTH_VERBOSE:-}" = "1" ]; then
  echo "Installed Hearth $("$BIN_DIR/hearth" --version 2>/dev/null | sed 's/^hearth version //') at $BIN_DIR/hearth"
fi

# Make "hearth" available in new terminals: a link in a directory already on
# PATH when possible (works at once, also for non-interactive shells), and
# a PATH line in the shell startup files. HEARTH_NO_PATH=1 skips both.
if [ "${HEARTH_NO_PATH:-}" != "1" ]; then
  linked=""
  case ":$PATH:" in
    *":$BIN_DIR:"*) linked="$BIN_DIR" ;;
    *)
      for d in ${HEARTH_LINK_DIRS:-/usr/local/bin /opt/homebrew/bin "$HOME/bin"}; do
        case ":$PATH:" in *":$d:"*) ;; *) continue ;; esac
        if [ -d "$d" ] && [ -w "$d" ] && { [ ! -e "$d/hearth" ] || [ -L "$d/hearth" ]; }; then
          ln -sf "$BIN_DIR/hearth" "$d/hearth" && linked="$d" && break
        fi
      done ;;
  esac
  # The PATH line is idempotent: macOS Terminal runs zsh as a login shell,
  # which sources ~/.zprofile then ~/.zshrc, so both files get the same guard
  # and only the first one prepends the bin dir.
  line="case \":\$PATH:\" in *\":$BIN_DIR:\"*) ;; *) export PATH=\"$BIN_DIR:\$PATH\" ;; esac  # added by the hearth installer"
  # Put hearth on PATH for new terminals: extend every shell startup file,
  # creating it when missing so a clean machine (no Homebrew, no pre-existing
  # rc files) still finds hearth. ~/.bash_profile is only extended, never
  # created: creating it would stop bash login shells from sourcing ~/.profile.
  for rc in "$HOME/.zprofile" "$HOME/.zshrc" "$HOME/.profile" "$HOME/.bash_profile" "$HOME/.bashrc"; do
    case "$rc" in
      */.bash_profile) [ -f "$rc" ] || continue ;;
    esac
    if ! grep -qsF "added by the hearth installer" "$rc"; then
      printf '\n%s\n' "$line" >> "$rc"
    fi
  done
fi

# The hearth skill for every coding agent on this
# machine, so the user can just ask their agent. HEARTH_NO_SKILLS=1 skips.
if [ "${HEARTH_NO_SKILLS:-}" != "1" ]; then
  if [ "${1:-}" = "--install-only" ]; then
    "$BIN_DIR/hearth" onboard install-skill --quiet || true
  else
    "$BIN_DIR/hearth" onboard install-skill --quiet >/dev/null 2>&1 || true  # setup says where it is
  fi
fi

# --install-only: just install (an agent running the hearth skill
# drives the rest and has the user log in from their own terminal).
if [ "${1:-}" = "--install-only" ]; then
  [ -n "${linked:-}" ] || echo "note: open a new terminal, or run now:  export PATH=\"$BIN_DIR:\$PATH\""
  echo "Next       hearth setup --server $URL"
  exit 0
fi

# stdin is this script when piped from curl; read the password from the tty.
if [ -z "${HEARTH_PASSWORD:-}" ] && ( : </dev/tty ) 2>/dev/null; then
  exec "$BIN_DIR/hearth" setup --server "$URL" "$@" </dev/tty
fi
exec "$BIN_DIR/hearth" setup --server "$URL" "$@"
`

func (s *Server) handleInstall(w http.ResponseWriter, _ *http.Request) {
	d := s.dist
	if d == nil {
		writeErr(w, http.StatusNotFound, "installer not enabled (start the server with --public-url)")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	io.WriteString(w, d.installer(onlineFetch))
}

const onlineFetch = `download_binary() {
  if [ -n "$install_ca" ]; then
    set -- --cacert "$install_ca"
  fi
  curl -fsSL --connect-timeout 10 --speed-limit 1 --speed-time 60 --retry 1 "$@" -o "$tmp" "$URL/download/$BIN"
}
download_binary || {
  rc=$?
  echo "Failed to download $BIN from $URL (curl $rc)." >&2
  case "$rc" in
    5|6) echo "Check DNS for the server or proxy on this machine." >&2 ;;
    7|28) echo "Check connectivity from this machine to the server and its proxy settings (https_proxy, no_proxy)." >&2 ;;
    35) echo "TLS handshake failed. Check the proxy tunnel and TLS configuration." >&2 ;;
    60) echo "Check the server certificate and the CA trusted on this machine." >&2 ;;
  esac
  exit "$rc"
}`

func (d *distState) installer(fetch string) string {
	caBlock := "install_ca="
	if len(d.CertPEM) > 0 {
		caBlock = "umask 077\ncat > \"$AS_HOME/ca.pem\" <<'HEARTH_CA'\n" + strings.TrimSpace(string(d.CertPEM)) +
			"\nHEARTH_CA\numask 022\ninstall_ca=\"$AS_HOME/ca.pem\""
	}
	var cases strings.Builder
	for _, n := range d.names() {
		fmt.Fprintf(&cases, "  %s) SHA256='%s' ;;\n", n, d.bins[n].sha256)
	}
	return strings.NewReplacer("@URL@", d.PublicURL, "@CASES@", strings.TrimRight(cases.String(), "\n"),
		"@NAMES@", strings.Join(d.names(), " "), "@CA_BLOCK@", caBlock, "@FETCH@", fetch).Replace(installTemplate)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	d := s.dist
	var b distBinary
	ok := false
	if d != nil {
		if b, ok = d.bins[r.PathValue("name")]; !ok {
			b, ok = d.apps[r.PathValue("name")]
		}
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no such binary")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Hearth-Sha256", b.sha256)
	http.ServeFile(w, r, b.path)
}

// handleDistManifest lists the binaries and their checksums, for
// `hearth self-update`. Public, like /install.sh.
// handleOnboardSkill serves the hearth agent skill, so an agent on a
// machine without Hearth can be pointed at <server>/onboard/SKILL.md.
func (s *Server) handleOnboardSkill(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	body := skills.Hearth
	if s.dist != nil {
		cmd := s.InstallCommand()
		note := "\n> This server: " + s.dist.PublicURL + ". Install command (step A):\n> `" +
			cmd + " --install-only`\n" +
			"> Already signed in on another machine? Copy a passwordless one-time command via Hearth app (`+ 复制接入命令`) or `hearth machine install-command`.\n"
		if s.aigateApiGoEnabled() {
			note += "> Ruliu / EAC QR login is enabled on this server: new and existing users simply run bare `install.sh` or `hearth setup` (no `--new`, email, or master password needed) to auto-register and sign in via QR scan.\n"
		}
		if i := strings.Index(body, "\n# Hearth\n"); i >= 0 {
			body = body[:i] + note + body[i:]
		}
	}
	io.WriteString(w, body)
}

func (s *Server) handleDistManifest(w http.ResponseWriter, _ *http.Request) {
	d := s.dist
	if d == nil {
		writeErr(w, http.StatusNotFound, "distribution not enabled (start the server with --public-url)")
		return
	}
	out := map[string]string{}
	for n, b := range d.bins {
		out[n] = b.sha256
	}
	apps := map[string]string{}
	for n, b := range d.apps {
		apps[n] = b.sha256
	}
	manifest := map[string]any{"binaries": out, "apps": apps, "version": d.Version, "auto_update": s.Settings().ClientAutoUpdate}
	if len(d.appVersions) != 0 {
		manifest["app_versions"] = d.appVersions
	}
	if len(d.bundles) != 0 {
		sums := make(map[string]string, len(d.bundles))
		for name, b := range d.bundles {
			sums[name] = b.digest
		}
		manifest["bundles"] = sums
	}
	writeJSON(w, http.StatusOK, manifest)
}

// DistPlatforms lists the client builds served by /install.sh.
func (s *Server) DistPlatforms() []string {
	if s.dist == nil {
		return nil
	}
	out := s.dist.names()
	for i, n := range out {
		out[i] = strings.TrimPrefix(n, "hearth-")
	}
	return out
}

// handleInfo tells clients (and the setup skill) how to sign up and which
// sign-in methods are enabled. Public.
func (s *Server) handleInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"registration":    s.registration(),
		"aigate":          s.aigateEnabled(),
		"aigate_oauth":    s.aigateApiGoEnabled(),
		"aigate_loopback": s.aigateLoopback,
	})
}
