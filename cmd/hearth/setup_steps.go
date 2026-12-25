package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
)

// joinMax joins up to n items and says how many more there are.
func joinMax(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
}

func printRecoveryKey(email, rk string) {
	fmt.Printf("  %-*s  %s created\n\n"+
		"Your recovery key, shown once. Store it offline (a password manager), never in a\n"+
		"chat or ticket; it resets the master password. Lost or leaked: hearth recovery-key rotate\n\n"+
		"    %s\n\n", labelWidth, "account", email, rk)
}

// libraryCounts are the skills and agents this machine has (own and linked).
func libraryCounts(home string) (skills, agents int) {
	if c, err := (library.Library{Root: client.LibraryDir(home)}).Load(); err == nil {
		skills, agents = len(c.Skills), len(c.Agents)
	}
	if ls, err := client.LoadLinks(home); err == nil {
		for _, l := range ls {
			if l.Type == "skill" {
				skills++
			} else {
				agents++
			}
		}
	}
	return
}

func printSetupSummary(out *setupOut, email, name, workspace, sshAddress string, noDaemon bool) {
	status := "ready"
	if len(out.warnings) > 0 {
		status = "setup finished with warnings"
	}
	fmt.Fprintf(out.real, "\nHearth %s %s\n\n", version, status)
	out.printLine("Account", email)
	out.printLine("Machine", name)
	if workspace != "" {
		out.printLine("Workspace", workspace)
	}
	if sshAddress != "" {
		out.printLine("SSH", sshAddress)
	}
	if noDaemon {
		out.printLine("Sync", "start with hearth daemon start")
	}
	if exe, err := os.Executable(); err == nil {
		if p, err := exec.LookPath("hearth"); err != nil || !sameFile(p, exe) {
			out.printLine("PATH", "export PATH="+shellWord(filepath.Dir(exe))+`:"$PATH"`)
		}
	}
}

// detectInContainer is overridden in unit tests.
var detectInContainer = inContainer

// inContainer guesses whether this runs in a container (Docker, Kubernetes).
func inContainer() bool {
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	b, _ := os.ReadFile("/proc/1/cgroup")
	return strings.Contains(string(b), "docker") || strings.Contains(string(b), "kubepods")
}

// sameFile reports whether two paths name the same file after links (the
// installer links hearth into a directory already on PATH, e.g.
// /usr/local/bin/hearth -> ~/.local/bin/hearth).
func sameFile(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
