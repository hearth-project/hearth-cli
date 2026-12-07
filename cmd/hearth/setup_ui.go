package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// setupOut logs step details and keeps prompts and warnings visible.
// HEARTH_VERBOSE=1 sends the details to the terminal.
type setupOut struct {
	real     *os.File
	log      *os.File
	warnings [][2]string
}

// activeSetup is the running setup's output, for questions asked deep
// inside its steps (askSetup).
var activeSetup *setupOut

// askSetup asks like setupOut.ask, also outside setup.
func askSetup(question string, about, choices []string, def string) (string, bool) {
	o := activeSetup
	if o == nil {
		o = &setupOut{real: os.Stdout}
	}
	return o.ask(question, about, choices, def)
}

func newSetupOut() *setupOut {
	o := &setupOut{real: os.Stdout}
	activeSetup = o
	if os.Getenv("HEARTH_VERBOSE") == "1" {
		return o
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "hearth")
	if os.MkdirAll(dir, 0o700) == nil {
		o.log, _ = os.CreateTemp(dir, "setup-"+time.Now().Format("20060102-150405")+"-*.log")
	}
	return o
}

// quiet runs fn with its output in the log.
func (o *setupOut) quiet(fn func()) {
	if o.log == nil {
		fn()
		return
	}
	wasTTY := isTTY()
	os.Stdout = o.log
	quietOnTTY = wasTTY
	defer func() { os.Stdout, quietOnTTY = o.real, false }()
	fn()
}

const labelWidth = 10

func (o *setupOut) printLine(label, text string) {
	text = strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", labelWidth+4))
	fmt.Fprintf(o.real, "  %-*s  %s\n", labelWidth, label, text)
}

// fact shows a decision the user needs to know before setup continues.
func (o *setupOut) fact(label, text string) {
	o.printLine(label, text)
	if o.log != nil {
		o.line(label, text)
	}
}

// line records a step in the log or prints it in verbose mode.
func (o *setupOut) line(label, text string) {
	if o.log != nil {
		fmt.Fprintf(o.log, "== %s: %s\n", label, text)
	} else {
		o.printLine(label, text)
	}
}

// warn reports something that went wrong but does not stop setup.
func (o *setupOut) warn(label string, err error) {
	message := "⚠ " + err.Error()
	o.warnings = append(o.warnings, [2]string{label, message})
	if o.log != nil {
		o.line(label, message)
	}
}

// ask asks one question the way installers do: the question, a line or
// two on what it is for, the choices, then the default in brackets:
//
//	[/root/work] >>>
//
// It returns the answer ("" = Enter) and false without a terminal answer.
func (o *setupOut) ask(question string, about []string, choices []string, def string) (string, bool) {
	var b strings.Builder
	b.WriteString("\n" + question + "\n")
	for _, l := range about {
		b.WriteString(l + "\n")
	}
	if len(choices) > 0 {
		b.WriteString("\n")
		for _, c := range choices {
			b.WriteString("  - " + c + "\n")
		}
	}
	fmt.Fprintf(&b, "\n[%s] >>> ", def)
	if o.log != nil {
		fmt.Fprintln(o.log, "?? "+question)
	}
	return askLine(b.String())
}

func (o *setupOut) close(setupErr error) {
	activeSetup = nil
	for _, warning := range o.warnings {
		o.printLine(warning[0], warning[1])
	}
	if o.log == nil {
		return
	}
	if setupErr != nil {
		o.line("setup", setupErr.Error())
	}
	p := o.log.Name()
	o.log.Close()
	if setupErr == nil && len(o.warnings) == 0 {
		return
	}
	h, _ := os.UserHomeDir()
	if rest, ok := strings.CutPrefix(p, h+string(filepath.Separator)); ok {
		p = "~/" + rest
	}
	o.printLine("Log", p)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
