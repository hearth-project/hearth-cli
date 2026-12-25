package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/client"
)

// sshdBuiltinCmd runs Hearth's embedded pure-Go SSH server as a detached
// subprocess (`hearth _sshd ...`) when the host lacks system OpenSSH `sshd`
// (or when [ssh] backend = "builtin").
func sshdBuiltinCmd() *cobra.Command {
	var listenAddrs, setEnv, permitUserEnv []string
	var hostKey, authorizedKeys, allowedUser, pidFile string
	c := &cobra.Command{
		Use:          "_sshd",
		Short:        "Run Hearth's built-in pure-Go SSH server (internal)",
		Hidden:       true,
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return client.RunBuiltinSSHD(ctx, client.BuiltinSSHDConfig{
				ListenAddrs:    listenAddrs,
				HostKeyPath:    hostKey,
				AuthorizedKeys: authorizedKeys,
				AllowedUser:    allowedUser,
				SetEnv:         setEnv,
				PermitUserEnv:  permitUserEnv,
				PIDFile:        pidFile,
				ServerVersion:  version,
				Logf:           log.Printf,
			})
		},
	}
	c.Flags().StringArrayVar(&listenAddrs, "listen", nil, "host:port address to listen on (repeatable)")
	c.Flags().StringVar(&hostKey, "host-key", "", "path to OpenSSH private host key")
	c.Flags().StringVar(&authorizedKeys, "authorized-keys", "", "path to authorized_keys file")
	c.Flags().StringVar(&allowedUser, "user", "", "allowed login username")
	c.Flags().StringArrayVar(&setEnv, "set-env", nil, "fixed KEY=VAL env override(s) for all sessions")
	c.Flags().StringSliceVar(&permitUserEnv, "permit-user-env", nil, "allowed env var names from authorized_keys environment= options")
	c.Flags().StringVar(&pidFile, "pid-file", "", "path to write pid file")
	return c
}

func runSSHDBuiltinCmd(args []string) error {
	cmd := sshdBuiltinCmd()
	cmd.SetArgs(args)
	return cmd.Execute()
}
