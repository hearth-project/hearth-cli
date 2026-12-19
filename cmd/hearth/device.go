package main

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hearth-project/hearth-cli/internal/client"
)

func deviceCmd() *cobra.Command {
	c := &cobra.Command{Use: "device", Short: "Manage devices"}
	var revokeYes bool
	revoke := &cobra.Command{
		Use: "revoke <id>", Short: "Revoke a device's access (rotate any credentials it had)", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			// The prompt goes to stderr and the answer to stdin, so
			// interactivity is about stdin being a terminal — not the combined
			// isTTY(), which also demands a TTY stdout and would wrongly
			// refuse a terminal user whose stdout is redirected.
			proceed, err := confirmRevoke(args[0], revokeYes, askLine, term.IsTerminal(int(os.Stdin.Fd())))
			if err != nil {
				return err
			}
			if !proceed {
				fmt.Println("not revoked")
				return nil
			}
			if err := e.API.RevokeDevice(args[0]); err != nil {
				return err
			}
			fmt.Println("revoked", args[0])
			return nil
		},
	}
	revoke.Flags().BoolVar(&revokeYes, "yes", false, "revoke without asking")
	c.AddCommand(&cobra.Command{
		Use: "list", Short: "List devices",
		RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			ds, err := e.API.Devices()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tSTATUS\tLAST SEEN")
			for _, d := range ds {
				name := client.DeviceLabel(d)
				if d.ID == e.Cfg.DeviceID {
					name += " (this)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.ID, name, d.Status, humanize.Time(time.Unix(d.LastSeen, 0)))
			}
			return tw.Flush()
		},
	}, &cobra.Command{
		Use: "rename [<machine>] <name>", Short: "Name a machine (shown as name (host), its SSH host name); one argument: this machine; \"\" clears it",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			id, alias := e.Cfg.DeviceID, args[len(args)-1]
			label := e.Cfg.DeviceName
			if len(args) == 2 {
				ds, err := e.API.Devices()
				if err != nil {
					return err
				}
				d, err := client.FindDevice(ds, args[0])
				if err != nil {
					return err
				}
				id, label = d.ID, d.Name
			}
			old, err := e.NameMachine(id, alias)
			if err != nil {
				return err
			}
			switch {
			case alias == "":
				fmt.Printf("%s: name cleared\n", label)
			case old != nil:
				fmt.Printf("%s is now %s (replaces offline machine %s)\n", label, client.LabelOf(alias, label), old.Name)
			default:
				fmt.Printf("%s is now %s\n", label, client.LabelOf(alias, label))
			}
			_, _, _ = writeSSHConfig(e, false)
			return nil
		},
	}, revoke)
	return c
}

// confirmRevoke gates the destructive `device revoke`: --yes or a terminal
// "y"/"yes" proceeds; a non-terminal without --yes is refused with an
// actionable error; and a negative or empty answer cancels (proceed=false,
// no error) so the caller exits cleanly without revoking.
func confirmRevoke(id string, yes bool, ask func(string) (string, bool), tty bool) (bool, error) {
	if yes {
		return true, nil
	}
	if !tty {
		return false, fmt.Errorf("revoking device %s rotates its credentials and cannot be undone; re-run with --yes to confirm", id)
	}
	a, ok := ask(fmt.Sprintf("Revoke device %s? It rotates its credentials and cannot be undone. [y/N] ", id))
	if !ok || !strings.EqualFold(a, "y") && !strings.EqualFold(a, "yes") {
		return false, nil
	}
	return true, nil
}
