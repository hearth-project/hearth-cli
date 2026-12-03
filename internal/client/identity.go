package client

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/paths"
)

// LocalIdentity is who this machine says the current user is, derived from
// $HEARTH_IDENTITY, an existing Hearth config, or global git user.email.
// It only picks the account to log in to; the server still asks for proof.
type LocalIdentity struct {
	Username string
	Email    string
	Source   string
}

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// DetectIdentity looks for local identity information.
func DetectIdentity(home string) (LocalIdentity, bool) {
	return detectIdentity(home, true)
}

// DetectLocalIdentity is DetectIdentity without the existing hearth login:
// used when the caller explicitly wants to switch accounts.
func DetectLocalIdentity(home string) (LocalIdentity, bool) {
	return detectIdentity(home, false)
}

func detectIdentity(home string, useConfig bool) (LocalIdentity, bool) {
	if v := strings.TrimSpace(os.Getenv("HEARTH_IDENTITY")); v != "" {
		if strings.Contains(v, "@") {
			u := v[:strings.Index(v, "@")]
			return LocalIdentity{Username: u, Email: v, Source: "$HEARTH_IDENTITY"}, usernameRE.MatchString(u)
		}
		if usernameRE.MatchString(v) {
			return LocalIdentity{Username: v, Email: withDomain(home, v), Source: "$HEARTH_IDENTITY"}, true
		}
	}
	if cfg, err := LoadConfig(home); useConfig && err == nil && cfg.Email != "" {
		u, _, _ := strings.Cut(cfg.Email, "@")
		return LocalIdentity{Username: u, Email: cfg.Email, Source: "hearth config"}, true
	}
	if e := gitEmail(); strings.Contains(e, "@") {
		u, _, _ := strings.Cut(e, "@")
		if usernameRE.MatchString(u) {
			return LocalIdentity{Username: u, Email: e, Source: "git user.email"}, true
		}
	}
	return LocalIdentity{}, false
}

// IdentityChoices lists distinct local identities known on this machine.
func IdentityChoices(home string) []LocalIdentity {
	if id, ok := DetectLocalIdentity(home); ok {
		return []LocalIdentity{id}
	}
	return nil
}

// withDomain builds the account email using an existing hearth config's domain
// or global git user.email.
func withDomain(home, username string) string {
	for _, h := range []string{home, DefaultHome()} {
		if cfg, err := LoadConfig(h); err == nil && strings.Contains(cfg.Email, "@") {
			return username + "@" + domainOf(cfg.Email)
		}
	}
	if e := gitEmail(); strings.Contains(e, "@") {
		return username + "@" + domainOf(e)
	}
	return ""
}

func domainOf(email string) string {
	_, d, _ := strings.Cut(email, "@")
	return d
}

func gitEmail() string {
	// --global: a repository's own user.email often belongs to another
	// identity (e.g. an open-source fork under the same workspace).
	out, err := exec.Command("git", "config", "--global", "--get", "user.email").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// workspaceName is the directory name of the workspace holding home
// (<workspace>/.hearth).
func workspaceName(home string) string {
	if ws := paths.Workspace(); ws != "" {
		return filepath.Base(ws)
	}
	if filepath.Base(home) == ".hearth" {
		return filepath.Base(filepath.Dir(home))
	}
	return ""
}
