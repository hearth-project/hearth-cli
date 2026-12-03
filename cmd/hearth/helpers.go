package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/client"
)

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// askLine prints a prompt on stderr and reads one line from stdin.
func askLine(prompt string) (string, bool) {
	fmt.Fprint(os.Stderr, prompt)
	line, err := stdinLines.ReadString('\n')
	if err != nil && line == "" {
		return "", false
	}
	return strings.TrimSpace(line), true
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var safeShellWordRE = regexp.MustCompile(`^[A-Za-z0-9._@:/=,+-]+$`)

// shellWord quotes s for a shell only when it needs it.
func shellWord(s string) string {
	if safeShellWordRE.MatchString(s) {
		return s
	}
	return shellQuote(s)
}

// isThisMachine reports whether on names the machine this command runs on.
func isThisMachine(e *client.Engine, on string) bool {
	if on == "" {
		return true
	}
	if e.Cfg != nil && (on == e.Cfg.DeviceName || on == e.Cfg.DeviceID) {
		return true
	}
	if e.API == nil {
		return false
	}
	ds, err := e.API.Devices()
	if err != nil {
		return false
	}
	d, err := client.FindDevice(ds, on)
	return err == nil && d.ID == e.Cfg.DeviceID
}
