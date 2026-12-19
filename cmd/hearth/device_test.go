package main

import (
	"strings"
	"testing"
)

// `device revoke` is destructive: it must refuse a non-terminal without
// --yes, accept --yes, and ask once on a terminal, where a negative answer is
// a clean cancellation rather than an error.
func TestConfirmRevoke(t *testing.T) {
	ask := func(answers ...string) func(string) (string, bool) {
		return func(string) (string, bool) {
			if len(answers) == 0 {
				return "", false
			}
			a := answers[0]
			answers = answers[1:]
			return a, true
		}
	}

	if proceed, err := confirmRevoke("dev-1", true, ask(), false); err != nil || !proceed {
		t.Fatalf("--yes: proceed=%v err=%v", proceed, err)
	}
	// A non-terminal without --yes refuses with an actionable message.
	proceed, err := confirmRevoke("dev-1", false, ask(), false)
	if err == nil || proceed || !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "dev-1") {
		t.Fatalf("non-terminal refusal: proceed=%v err=%v", proceed, err)
	}
	// A terminal prompt accepting "y" proceeds.
	if proceed, err := confirmRevoke("dev-1", false, ask("y"), true); err != nil || !proceed {
		t.Fatalf("terminal yes: proceed=%v err=%v", proceed, err)
	}
	// "yes" (any case) also proceeds.
	if proceed, err := confirmRevoke("dev-1", false, ask("YES"), true); err != nil || !proceed {
		t.Fatalf("terminal YES: proceed=%v err=%v", proceed, err)
	}
	// A negative answer cancels cleanly (no error, no revoke).
	if proceed, err := confirmRevoke("dev-1", false, ask("n"), true); err != nil || proceed {
		t.Fatalf("terminal no: proceed=%v err=%v", proceed, err)
	}
	// A closed prompt is also a clean cancellation.
	if proceed, err := confirmRevoke("dev-1", false, ask(), true); err != nil || proceed {
		t.Fatalf("terminal EOF: proceed=%v err=%v", proceed, err)
	}
}
