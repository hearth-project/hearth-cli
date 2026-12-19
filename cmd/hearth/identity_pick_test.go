package main

import (
	"bufio"
	"os"
	"testing"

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
