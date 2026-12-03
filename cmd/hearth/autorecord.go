package main

import (
	"fmt"
	"log"

	"github.com/hearth-project/hearth-cli/internal/client"
)

// autoRecord imports skills and agents added directly inside coding-agent
// directories and pushes the library when anything changed.
func autoRecord(e *client.Engine, say func(string, ...any)) {
	r, err := e.AutoImport()
	if err != nil {
		say("import: %v", err)
	}
	for _, b := range r.Blocked {
		say("library: not added, looks like it contains a credential: %s (move the value into a file, then: hearth lib import <agent>)", b)
	}
	if len(r.Imported) > 0 {
		say("library: added %d item(s) found in the agents: %s", len(r.Imported), joinMax(r.Imported, 8))
		if _, err := e.Render(false); err != nil {
			say("render: %v", err)
		}
		if _, err := e.LibPush(false); err != nil {
			say("library push: %v", err)
		}
	}
}

// daemonRecord runs autoRecord from the daemon, logging each message once
// until it changes.
func daemonRecord(e *client.Engine, seen map[string]string) {
	autoRecord(e, func(f string, a ...any) {
		msg := fmt.Sprintf(f, a...)
		if seen["rec/"+msg] != "" { // the same error or block again
			return
		}
		seen["rec/"+msg] = "1"
		log.Print(msg)
	})
}
