package main

import (
	"bufio"
	"os"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/hearth-project/hearth-cli/internal/client"
)

// resolveIdentity maps a single answer (a list number or an email) to the
// account email, without needing a terminal or further prompts.
func TestResolveIdentity(t *testing.T) {
	cs := []client.LocalIdentity{
		{Username: "alice", Email: "alice@example.com", Source: "token a"},
		{Username: "bob", Source: "comate login bob"}, // no email known
	}
	cases := []struct {
		answer string
		want   string
		ok     bool
	}{
		{"1", "alice@example.com", true},
		{"me@example.com", "me@example.com", true},
		{"2", "", false},     // chosen, but email unknown
		{"9", "", false},     // out of range
		{"0", "", false},     // out of range
		{"alice", "", false}, // a username, not an email
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := resolveIdentity(tc.answer, cs)
		if got != tc.want || ok != tc.ok {
			t.Errorf("resolveIdentity(%q) = %q, %v; want %q, %v", tc.answer, got, ok, tc.want, tc.ok)
		}
	}
}

// readPipedIdentity consumes one line from stdin in agent/piped flows: a
// number or email is accepted, and a closed/empty/invalid stdin returns
// immediately (no hang) with ok=false so the caller keeps its explicit error.
func TestReadPipedIdentity(t *testing.T) {
	cs := []client.LocalIdentity{{Username: "alice", Email: "alice@example.com", Source: "token a"}}

	setStdin := func(data string) {
		f, err := os.CreateTemp(t.TempDir(), "stdin")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(data); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		oldStdin, oldReader := os.Stdin, stdinLines
		os.Stdin = f
		stdinLines = bufio.NewReader(f)
		t.Cleanup(func() { os.Stdin = oldStdin; stdinLines = oldReader })
	}

	setStdin("1\n")
	if email, ok := readPipedIdentity(cs); !ok || email != "alice@example.com" {
		t.Fatalf("number from stdin: %q %v", email, ok)
	}

	// Whitespace around the answer (e.g. "1\r\n" from a Windows pipe) is trimmed.
	setStdin("  1  \r\n")
	if email, ok := readPipedIdentity(cs); !ok || email != "alice@example.com" {
		t.Fatalf("padded number from stdin: %q %v", email, ok)
	}

	setStdin("bob@example.com\n")
	if email, ok := readPipedIdentity(cs); !ok || email != "bob@example.com" {
		t.Fatalf("email from stdin: %q %v", email, ok)
	}

	setStdin("")
	if email, ok := readPipedIdentity(cs); ok || email != "" {
		t.Fatalf("closed stdin should not select: %q %v", email, ok)
	}

	setStdin("not-an-email\n")
	if email, ok := readPipedIdentity(cs); ok || email != "" {
		t.Fatalf("invalid stdin should not select: %q %v", email, ok)
	}
}

// An open-but-empty stdin (a pipe whose writer is still attached but has sent
// nothing) must not block readPipedIdentity: it returns immediately so the
// caller can report its explicit --email error instead of hanging.
func TestReadPipedIdentityOpenPipe(t *testing.T) {
	cs := []client.LocalIdentity{{Username: "alice", Email: "alice@example.com", Source: "token a"}}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	oldStdin, oldReader := os.Stdin, stdinLines
	os.Stdin, stdinLines = r, bufio.NewReader(r)
	t.Cleanup(func() { os.Stdin = oldStdin; stdinLines = oldReader; r.Close() })

	done := make(chan struct{})
	var email string
	var ok bool
	go func() { email, ok = readPipedIdentity(cs); close(done) }()
	select {
	case <-done:
		if ok || email != "" {
			t.Fatalf("open empty pipe selected an identity: %q %v", email, ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readPipedIdentity blocked on an open-but-empty pipe")
	}
}

// A terminal stdin (an interactive session whose stdout is redirected) is not
// piped input: readPipedIdentity must not block on a prompt the user never
// saw, and instead returns immediately with ok=false.
func TestReadPipedIdentityTerminalStdin(t *testing.T) {
	cs := []client.LocalIdentity{{Username: "alice", Email: "alice@example.com", Source: "token a"}}
	master, slave, err := pty.Open()
	if err != nil {
		t.Skip("no pty: " + err.Error())
	}
	defer master.Close()
	oldStdin, oldReader := os.Stdin, stdinLines
	os.Stdin, stdinLines = slave, bufio.NewReader(slave)
	t.Cleanup(func() { os.Stdin = oldStdin; stdinLines = oldReader; slave.Close() })

	if email, ok := readPipedIdentity(cs); ok || email != "" {
		t.Fatalf("terminal stdin should not be read as piped: %q %v", email, ok)
	}
}
