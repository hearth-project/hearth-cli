package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/client"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// pickIdentity asks which account to use when the local identity is
// ambiguous: every user name this machine knows is listed (as the
// company's dev-machine tools do), or the user types an email. Without a
// terminal it reads one deterministic number or email from stdin when one is
// supplied (agent/piped setup flows), and otherwise fails with the choices in
// the message.
func pickIdentity(home string) (string, error) {
	choices := client.IdentityChoices(home)
	if !isTTY() {
		if email, ok := readPipedIdentity(choices); ok {
			return email, nil
		}
		if len(choices) == 0 {
			return "", errors.New("no local identity found on this machine; pass --email <you@example.com>")
		}
		return "", fmt.Errorf("several people are known on this machine (%s); pass --email <you@example.com>", choiceList(choices))
	}
	return chooseIdentity(choices, askLine, os.Stderr)
}

// readPipedIdentity reads one line from stdin and resolves it as a list
// number or an account email. A closed stdin (EOF), an invalid line, or a
// stdin that has no input ready yet returns ok=false without blocking, so the
// caller can report its explicit ambiguity error instead of hanging.
func readPipedIdentity(choices []client.LocalIdentity) (string, bool) {
	if stdinLines.Buffered() == 0 && !stdinReady() {
		return "", false
	}
	line, err := stdinLines.ReadString('\n')
	if err != nil && line == "" {
		return "", false
	}
	if answer := strings.TrimSpace(line); answer != "" {
		return resolveIdentity(answer, choices)
	}
	return "", false
}

// stdinReady reports whether a line can be read from stdin without blocking.
// It is false for a terminal: piped identity is only for non-interactive
// stdin, and reading a terminal whose stdout is redirected would hang waiting
// for input the user never saw a prompt for. For a pipe or file it uses
// poll(2) with a zero timeout, so an open-but-empty pipe returns false (the
// caller reports its explicit error instead of blocking) while a pipe with
// data, or a closed pipe (which reads as EOF), returns true.
func stdinReady() bool {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		return false
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, 0)
	return err == nil && n > 0 && fds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0
}

// resolveIdentity maps one user answer to an account email: a list number
// picks the listed identity's email (when it has one), and anything
// containing "@" is the account email itself. ok is false when the answer is
// not a selection, or when a chosen identity has no email yet (needs a
// follow-up).
func resolveIdentity(answer string, choices []client.LocalIdentity) (string, bool) {
	if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(choices) {
		email := choices[n-1].Email
		return email, email != ""
	}
	if strings.Contains(answer, "@") {
		return answer, true
	}
	return "", false
}

func chooseIdentity(choices []client.LocalIdentity, ask func(string) (string, bool), w io.Writer) (string, error) {
	fmt.Fprintln(w, "\nWhich Hearth account is yours?")
	if len(choices) > 0 {
		fmt.Fprintln(w, "These people are known on this machine:")
		fmt.Fprintln(w)
		for i, c := range choices {
			fmt.Fprintf(w, "  %d) %s  (%s)\n", i+1, choiceName(c), c.Source)
		}
	}
	prompt := "\nYour account email, new or existing\n\n[email] >>> "
	if len(choices) > 0 {
		prompt = "\n  - Type a number from the list\n  - Or your account email\n\n[number or email] >>> "
	}
	for tries := 0; tries < 3; tries++ {
		a, ok := ask(prompt)
		if !ok {
			break
		}
		if email, chosen := resolveIdentity(a, choices); chosen {
			return email, nil
		}
		if n, err := strconv.Atoi(a); err == nil && n >= 1 && n <= len(choices) {
			// A chosen identity without a known email: ask for it.
			c := choices[n-1]
			if a, ok = ask("\nThe email of " + c.Username + "\n\n[email] >>> "); ok && strings.Contains(a, "@") {
				return a, nil
			}
			continue
		}
	}
	return "", errors.New("no account chosen; run again with --email <you@example.com>")
}

// A saved login identifies the workspace, not the person running setup.
// An empty choice without an error hands control back to the shell for a
// personal install command. Do not read or execute shell commands here.
func chooseSetupAccount(saved, workspace string, ask func(string) (string, bool)) (string, error) {
	prompt := fmt.Sprintf("\nHearth is already set up in %s.\n\n  1) Continue as %s\n  2) Use another account’s one-time install command (return to shell)\n  3) Cancel\n\n[1/2/3, Enter to cancel] >>> ", workspace, saved)
	answer, ok := ask(prompt)
	if ok {
		switch answer {
		case "1":
			return saved, nil
		case "2":
			return "", nil
		}
	}
	return "", errors.New("setup cancelled; no account selected")
}

func choiceName(c client.LocalIdentity) string {
	if c.Email != "" {
		return c.Email
	}
	return c.Username
}

func choiceList(cs []client.LocalIdentity) string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = choiceName(c)
	}
	return strings.Join(names, ", ")
}
