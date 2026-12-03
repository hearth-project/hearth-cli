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

// setupHeader welcomes the user and names this machine.
func setupHeader() string {
	f := client.Facts()
	hw := f.OS + " " + f.Arch
	if f.GPU != "" {
		hw += fmt.Sprintf(", %d x %s", f.GPUCount, f.GPUName)
	}
	return fmt.Sprintf("\nWelcome to Hearth %s\n\nSetting up %s (%s).\n", version, shortHost(f.Hostname), hw)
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

// printSetupSummary ends setup with concise next steps.
func printSetupSummary(out *setupOut, e *client.Engine, withSkill []string, onDemand bool) {
	type step struct{ text, cmd string }
	var next []step
	if exe, err := os.Executable(); err == nil {
		if p, err := exec.LookPath("hearth"); err != nil || !sameFile(p, exe) {
			next = append(next, step{"Open a new terminal (this one does not find hearth yet), or run:", fmt.Sprintf("export PATH=\"%s:$PATH\"", filepath.Dir(exe))})
		}
	}
	name := thisAlias(e)
	fmt.Printf("\nHearth is ready on %s.\n", name)
	if len(next) > 0 {
		fmt.Println("\nNext steps:")
		for i, n := range next {
			fmt.Printf("\n  %d. %s\n", i+1, strings.ReplaceAll(n.text, "\n", "\n     "))
			if n.cmd != "" {
				fmt.Printf("\n       %s\n", n.cmd)
			}
		}
	}
	fmt.Println()
	if onDemand {
		fmt.Println("Skills, MCP integration and managed credentials are kept on demand:")
		fmt.Println("  hearth agents pull <codex|claude|agy>   # link skills for an agent")
		fmt.Println("  hearth setup --full                     # sync library and credentials now")
	}
	fmt.Printf("Rename this machine anytime: hearth device rename <new-name> (or in Hearth.app).\n")
	where := "your coding agent"
	if len(withSkill) > 0 {
		where = strings.Join(withSkill, " / ")
	}
	fmt.Printf("Anything else: ask %s \"用 hearth\", or run hearth status.\n", where)
	if out.logPath != "" {
		fmt.Println("Log: " + strings.TrimPrefix(out.logHint(), "details: "))
	}
}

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
