package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hearth-project/hearth-cli/internal/client"
)

func secretCmd() *cobra.Command {
	c := &cobra.Command{Use: "secret", Short: "End-to-end encrypted credentials (tokens, config files, keys)"}
	var file, restoreTo string
	set := &cobra.Command{
		Use:   "set <NAME>",
		Short: "Store a secret (value from --file, stdin, or a hidden prompt)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, a []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			var val []byte
			switch {
			case file != "":
				if val, err = os.ReadFile(file); err != nil {
					return err
				}
				if restoreTo == "" {
					abs, _ := filepath.Abs(file)
					restoreTo = tildePath(abs)
				}
			case term.IsTerminal(int(os.Stdin.Fd())):
				fmt.Fprint(os.Stderr, "Value: ")
				val, err = term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(os.Stderr)
			default:
				val, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
				val = bytes.TrimSuffix(val, []byte("\n"))
			}
			if err != nil {
				return err
			}
			if bytes.Contains(val, []byte("PRIVATE KEY-----")) {
				fmt.Fprintln(os.Stderr, "warning: this is a private key. Prefer SSH agent forwarding (ssh -A) where possible; if this key leaks, rotate it everywhere.")
			}
			if err := e.SetSecret(client.Secret{Name: a[0], Value: val, RestoreTo: restoreTo}); err != nil {
				return err
			}
			fmt.Printf("stored %s (%d bytes)", a[0], len(val))
			if restoreTo != "" {
				fmt.Printf(", restored to %s on other machines", restoreTo)
			} else if client.IsEnvName(a[0]) {
				fmt.Printf(", available to `hearth secret exec` as $%s", a[0])
			}
			fmt.Println()
			return nil
		},
	}
	set.Flags().StringVar(&file, "file", "", "read the value from a file (e.g. ~/.config/gh/hosts.yml); restored to the same path by default")
	set.Flags().StringVar(&restoreTo, "restore-to", "", "path to write the secret to on restore (~/... or absolute)")

	var force bool
	restore := &cobra.Command{
		Use:   "restore [NAME...]",
		Short: "Write file secrets back to their paths (mode 0600); names: only those",
		RunE: func(_ *cobra.Command, names []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if len(names) > 0 {
				rs, err := e.RestoreSecretFilesNamed(force, names)
				for _, r := range rs {
					fmt.Printf("secret %-24s %s %s\n", r.Name, r.Action, r.Path)
				}
				if err == nil && len(rs) == 0 {
					return fmt.Errorf("no file secret named %s (hearth secret list)", strings.Join(names, ", "))
				}
				return err
			}
			return restoreSecrets(e, force)
		},
	}
	restore.Flags().BoolVar(&force, "force", false, "overwrite existing files that differ")

	c.AddCommand(set, restore,
		&cobra.Command{Use: "bind <skill> <NAME>...", Short: "Replace a skill's credential binding with these stored names", Args: cobra.MinimumNArgs(2),
			RunE: func(_ *cobra.Command, a []string) error {
				e, err := engine()
				if err != nil {
					return err
				}
				return report(e.BindSkill(a[0], a[1:]), "bound credentials to "+a[0])
			}},
		&cobra.Command{Use: "unbind <skill>", Short: "Remove a skill's credential binding", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, a []string) error {
				e, err := engine()
				if err != nil {
					return err
				}
				return report(e.BindSkill(a[0], nil), "removed binding for "+a[0])
			}},
		&cobra.Command{Use: "get <NAME>", Short: "Print a secret's value", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, a []string) error {
				e, err := engine()
				if err != nil {
					return err
				}
				s, err := e.Secret(a[0])
				if err != nil {
					return err
				}
				os.Stdout.Write(s.Value)
				if term.IsTerminal(int(os.Stdout.Fd())) && !bytes.HasSuffix(s.Value, []byte("\n")) {
					fmt.Println()
				}
				return nil
			}},
		&cobra.Command{Use: "list", Short: "List secret names (not values)",
			RunE: func(*cobra.Command, []string) error {
				e, err := engine()
				if err != nil {
					return err
				}
				all, err := e.ListSecretMetadata()
				if err != nil {
					return err
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tSIZE\tUSE\tUPDATED")
				for _, s := range all {
					use := "-"
					if strings.HasPrefix(s.Name, "hearth.ssh-") {
						use = "hearth ssh (keys and machines: hearth ssh keys)"
					} else if strings.HasPrefix(s.Name, "hearth.") {
						use = "hearth internal"
					} else if s.RestoreTo != "" {
						use = "file " + s.RestoreTo
					} else if client.IsEnvName(s.Name) {
						use = "env $" + s.Name
					}
					fmt.Fprintf(tw, "%s\t%d B\t%s\t%s\n", s.Name, s.Size, use, humanize.Time(time.Unix(s.UpdatedAt, 0)))
				}
				return tw.Flush()
			}},
		&cobra.Command{Use: "rm <NAME>", Short: "Delete a secret", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, a []string) error {
				e, err := engine()
				if err != nil {
					return err
				}
				return report(e.DeleteSecret(a[0]), "deleted "+a[0]+" (rotate it if it may have leaked)")
			}},
		secretExecCmd(), secretUseCmd(),
		&cobra.Command{Use: "clean", Short: "Remove the credential files written on demand (hearth secret use, prepare_credentials) now",
			RunE: func(*cobra.Command, []string) error {
				removed, err := client.RemoveTempCredentials(client.Home(), true, nil)
				for _, p := range removed {
					fmt.Println("removed", p)
				}
				if err == nil && len(removed) == 0 {
					fmt.Println("no credential files written on demand here")
				}
				return err
			}},
	)
	return c
}

func restoreSecrets(e *client.Engine, force bool) error {
	rs, err := e.RestoreSecretFiles(force)
	for _, r := range rs {
		fmt.Printf("secret %-24s %s %s\n", r.Name, r.Action, r.Path)
	}
	return err
}

func tildePath(abs string) string {
	h, err := os.UserHomeDir()
	if err == nil && strings.HasPrefix(abs, h+string(filepath.Separator)) {
		return "~/" + strings.TrimPrefix(abs, h+string(filepath.Separator))
	}
	return abs
}

func passwdCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "passwd",
		Short: "Change the master password (other devices keep working)",
		RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			old, err := readPasswordVar("HEARTH_PASSWORD", "Current password: ", false)
			if err != nil {
				return err
			}
			nw, err := readPasswordVar("HEARTH_NEW_PASSWORD", "New password: ", true)
			if err != nil {
				return err
			}
			return report(e.ChangePassword(old, nw), "password changed")
		},
	}
}

func recoveryKeyCmd() *cobra.Command {
	c := &cobra.Command{Use: "recovery-key", Short: "Manage the account recovery key"}
	c.AddCommand(recoveryDelegateCmd())
	c.AddCommand(&cobra.Command{
		Use:   "rotate",
		Short: "Issue a new recovery key and invalidate the old one (e.g. it was shown to someone)",
		RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			pw, err := readPassword("Master password: ", false)
			if err != nil {
				return err
			}
			rk, err := e.RotateRecoveryKey(pw)
			if err != nil {
				return err
			}
			fmt.Println("New recovery key (shown once, store it offline, e.g. in a password manager; do not paste it into chats):")
			fmt.Println("  " + rk)
			fmt.Println("The previous recovery key no longer works. Devices and data are unaffected.")
			return nil
		},
	})
	return c
}

func recoverCmd() *cobra.Command {
	var server, email, device, caCert string
	var insecure, adminCode bool
	c := &cobra.Command{
		Use:   "recover",
		Short: "Reset a forgotten password with a Recovery Key (signs out devices) or an administrator reset code",
		RunE: func(*cobra.Command, []string) error {
			if err := prepareServer(server, caCert, insecure); err != nil {
				return err
			}
			if adminCode {
				return resetWithCode(server, email)
			}
			rk, err := readPasswordVar("HEARTH_RECOVERY_KEY", "Recovery key: ", false)
			if err != nil {
				return err
			}
			nw, err := readPasswordVar("HEARTH_NEW_PASSWORD", "New password: ", true)
			if err != nil {
				return err
			}
			if device == "" {
				device, _ = os.Hostname()
			}
			cfg, err := client.Recover(client.Home(), server, email, string(rk), nw, device)
			if err != nil {
				return err
			}
			fmt.Printf("password reset; all other devices were signed out and must log in again. This machine is logged in as %s.\n", cfg.Email)
			return nil
		},
	}
	c.Flags().BoolVar(&adminCode, "reset-code", false, "use an operator-issued code instead of a Recovery Key; only changes the password")
	c.Flags().StringVar(&server, "server", "", "server URL")
	c.Flags().StringVar(&email, "email", "", "account email")
	c.Flags().StringVar(&device, "device", "", "device name (default: hostname)")
	c.Flags().StringVar(&caCert, "ca-cert", "", "PEM certificate to trust for a self-signed server")
	c.Flags().BoolVar(&insecure, "insecure", false, "allow plain HTTP to a non-loopback server")
	c.MarkFlagRequired("server")
	c.MarkFlagRequired("email")
	return c
}

// secretUseCmd writes the credentials a skill (or a file secret) needs,
// for a while: on-demand machines restore none at setup.
func secretUseCmd() *cobra.Command {
	var ttl time.Duration
	c := &cobra.Command{Use: "use <skill|NAME>...", Short: "Write the credentials a skill or file secret needs (0600) for a while; removed after --ttl",
		Long: "Writes the credential files of the named skills (kept encrypted by the machine that had them) or the named file\n" +
			"secrets to their places, mode 0600, and prints the paths, never the values. They are removed after --ttl\n" +
			"(default 12h; 0 = keep) by the daemon, or now with hearth secret clean, and are not uploaded from here.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, a []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			us, err := e.UseCredentials(a, ttl)
			printCredUse(us, ttl)
			return err
		}}
	c.Flags().DurationVar(&ttl, "ttl", 12*time.Hour, "remove the files after this long (0 = keep)")
	return c
}

func printCredUse(us []client.CredUse, ttl time.Duration) {
	for _, u := range us {
		where := u.Path
		if u.Action == "env" {
			where = "(environment variable; hearth secret exec -- <command>)"
		}
		note := ""
		if u.Action == "written" && ttl > 0 {
			note = " (removed in " + ttl.String() + ")"
		}
		fmt.Printf("%-10s %-14s %s%s\n", u.For, u.Action, where, note)
	}
}

// secretExecCmd runs one command with the env-style secrets in its
// environment and, with --for, the credential files of skills or file
// secrets in place for the time it runs.
func secretExecCmd() *cobra.Command {
	var skill string
	c := &cobra.Command{Use: "exec [--for <skill>] -- <command> [args...]",
		Short: "Run with a skill’s bound credentials (--for), or all environment secrets when omitted",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, a []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			run := func(env []string) error {
				cmd := exec.Command(a[0], a[1:]...)
				cmd.Env = append(os.Environ(), env...)
				cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
				return cmd.Run()
			}
			if c.Flags().Changed("for") {
				err = e.RunWithSkill(skill, run)
			} else {
				env, envErr := e.SecretEnv()
				if envErr != nil {
					return envErr
				}
				err = run(env)
			}
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				os.Exit(ee.ExitCode())
			}
			return err
		}}
	c.Flags().StringVar(&skill, "for", "", "inject only this skill's bound Hearth credentials")
	return c
}
