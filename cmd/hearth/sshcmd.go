package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/paths"
)

func sshCmd() *cobra.Command {
	var tty bool
	c := &cobra.Command{
		Use:   "ssh [machine] [-- command ...]",
		Short: "SSH to your machines with Hearth managing the keys (no machine: list them)",
		Long: "Every Linux machine of your account accepts SSH from your own devices: Hearth gives each device a key,\n" +
			"keeps the public keys (plus each device's ~/.ssh/id_*.pub) end-to-end encrypted, writes the keys of your\n" +
			"active devices into a marked block of ~/.ssh/authorized_keys, and runs the system sshd the way it is set\n" +
			"up by hand on GPU containers (public keys only, the machine's own addresses only, port 8022; an sshd already listening\n" +
			"there is used as it is). Revoking a device removes its keys everywhere within a minute.\n\n" +
			"  hearth ssh                 machines you can reach\n" +
			"  hearth ssh <machine>       log in (part of the name is enough)\n" +
			"  hearth ssh exec <machine> -- <cmd>     run a command with structured output & timeout\n" +
			"  hearth ssh job start <machine> -- <cmd>  run & monitor a detached background job\n" +
			"  hearth ssh forward <machine> 8000:8000 forward TCP ports (direct or relay)\n" +
			"  hearth ssh -t <machine> -- <command>   run a command that needs a terminal (QR-code login)\n" +
			"  hearth ssh config          Host entries in ~/.ssh/config (VS Code / Cursor Remote-SSH, scp, rsync)",
		Args:               cobra.ArbitraryArgs,
		DisableFlagParsing: false,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if _, err := e.PublishDeviceKey(); err != nil {
				return err
			}
			eps, err := e.SSHEndpoints()
			if err != nil {
				return err
			}
			if err := e.WriteKnownHosts(eps); err != nil {
				return err
			}
			if len(args) == 0 {
				if len(eps) == 0 {
					fmt.Println("no machine accepts SSH yet: machines turn it on when their hearth daemon runs (Linux; hearth ssh status there)")
					return nil
				}
				t := &table{}
				t.add("MACHINE", "STATE", "SSH HOST (ssh, VS Code, Cursor)")
				aliases := sshAliases(e, eps)
				for i, ep := range eps {
					st := "offline"
					if ep.Online {
						st = "online"
					}
					t.add(ep.Name, st, aliases[i])
				}
				t.fit()
				t.print()
				if n, path, err := writeSSHConfig(e, false); err == nil && n > 0 {
					fmt.Printf("in %s with their host keys: ssh <host>, or pick them in VS Code / Cursor Remote-SSH\n", path)
				} else {
					fmt.Println("hearth ssh config adds them to ~/.ssh/config (with host keys) for ssh, scp, rsync and VS Code / Cursor; hearth ssh <host> works either way")
				}
				return nil
			}
			ep, err := findSSHTarget(e, eps, args[0])
			if err != nil {
				return err
			}
			bin, err := exec.LookPath("ssh")
			if err != nil {
				return fmt.Errorf("no ssh client on this machine")
			}
			argv := append([]string{"ssh"}, sshArgs(e.Home, ep)...)
			if tty {
				argv = append(argv, "-t") // a terminal for the command: QR-code logins, prompts
			}
			addr, opts, ok, relayed := sshRoute(e, ep, 3*time.Second)
			switch {
			case relayed:
				fmt.Fprintf(os.Stderr, "hearth: %s does not answer directly; connecting through the Hearth server\n", ep.Name)
				argv = append(argv, opts...)
			case !ok:
				// Still try: the user's ~/.ssh/config may route it (ProxyJump).
				fmt.Fprintln(os.Stderr, unreachableHint(e, ep))
			}
			argv = append(argv, ep.User+"@"+addr)
			argv = append(argv, args[1:]...)
			return syscall.Exec(bin, argv, os.Environ())
		},
	}
	c.Flags().BoolVarP(&tty, "tty", "t", false, "give the command a terminal (logins that show a QR code or ask questions): hearth ssh -t <machine> -- <command>")
	var all bool
	setOn := func(on bool) func(*cobra.Command, []string) error {
		return func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if all {
				if err := client.SetSSHConfig(e.Home, on); err != nil {
					return err
				}
				if _, err := e.LibPush(false); err != nil {
					fmt.Printf("library not pushed: %v\n", err)
				}
			}
			if err := client.SetSSHHere(e.Home, on); err != nil {
				return err
			}
			st, err := e.EnsureSSHD()
			printSSHStatus(st)
			return err
		}
	}
	enable := &cobra.Command{Use: "enable", Short: "Accept SSH on this machine (default on Linux)", RunE: setOn(true)}
	disable := &cobra.Command{Use: "disable", Short: "Stop accepting SSH on this machine (--all: on every machine of the account)", RunE: setOn(false)}
	disable.Flags().BoolVar(&all, "all", false, "every machine of the account (synced setting)")
	enable.Flags().BoolVar(&all, "all", false, "every machine of the account (synced setting)")
	var keyName string
	authorize := &cobra.Command{Use: "authorize <public key | file>", Short: "Also accept a key that is not a Hearth device (e.g. an existing laptop key)", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, a []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			line := a[0]
			if b, err := os.ReadFile(paths.Expand(a[0])); err == nil {
				line = string(b)
			}
			k, err := e.AuthorizeKey(line, keyName)
			if err != nil {
				return err
			}
			fmt.Printf("authorized %s (%s) on all your machines within a minute\n", k.Name, k.ID)
			return nil
		}}
	authorize.Flags().StringVar(&keyName, "name", "", "a name for the key (default: its comment)")
	c.AddCommand(sshExecCmd("exec"), sshJobCmd(), sshForwardCmd(), enable, disable, authorize,
		&cobra.Command{Use: "status", Short: "This machine's sshd: running, address, accepted keys", RunE: func(*cobra.Command, []string) error {
			printSSHStatus(client.SSHServerStatus(client.Home()))
			return nil
		}},
		&cobra.Command{Use: "keys", Short: "Keys your machines accept", RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if _, err := e.PublishDeviceKey(); err != nil {
				return err
			}
			keys, err := e.SSHKeys()
			if err != nil {
				return err
			}
			t := &table{}
			t.add("NAME", "KIND", "ID", "KEY")
			for _, k := range keys {
				kind := "device"
				if !k.Device {
					kind = "added (hearth ssh unauthorize)"
				}
				f := strings.Fields(k.Key)
				short := f[0]
				if len(f) > 1 && len(f[1]) > 16 {
					short += " …" + f[1][len(f[1])-12:]
				}
				t.add(k.Name, kind, k.ID, short)
			}
			t.fit()
			t.print()
			return nil
		}},
		&cobra.Command{Use: "unauthorize <id|name>", Short: "Remove a key added with authorize", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if err := e.UnauthorizeKey(a[0]); err != nil {
				return err
			}
			fmt.Println("removed; your machines stop accepting it within a minute")
			return nil
		}},
		&cobra.Command{Use: "config", Short: "Write Host entries for your machines into ~/.ssh/config (kept up to date by the daemon)", RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if _, err := e.PublishDeviceKey(); err != nil {
				return err
			}
			r, err := writeSSHConfigResult(e, true)
			if err != nil {
				return err
			}
			if len(r.Written) == 0 {
				if len(r.Skipped) > 0 {
					fmt.Printf("no other machine can be reached now (%d offline); the daemon adds them once they are online\n", len(r.Skipped))
				} else {
					fmt.Println("no other machine accepts SSH yet")
				}
				return nil
			}
			fmt.Printf("%d machine(s) in %s (kept up to date by the daemon):\n", len(r.Written), r.Path)
			for _, m := range r.Written {
				fmt.Printf("  %-40s %s\n", m[0], m[1])
			}
			if len(r.Skipped) > 0 {
				fmt.Printf("left out, nothing reaches them now (added back once they are online): %d\n", len(r.Skipped))
				for _, m := range r.Skipped {
					fmt.Printf("  %-40s %s\n", m[0], m[1])
				}
			}
			fmt.Println("connect: ssh <host> (also listed in VS Code / Cursor Remote-SSH)")
			return nil
		}},
	)
	return c
}

func sshArgs(home string, ep client.SSHEndpoint) []string {
	a := []string{"-i", client.SSHKeyPath(home), "-o", "IdentitiesOnly=yes", "-o", "UserKnownHostsFile=" + client.SSHKnownHosts(home),
		"-o", "StrictHostKeyChecking=yes", "-o", "LogLevel=ERROR", "-p", strconv.Itoa(ep.Port)}
	if client.SSHForwardAgent(home) {
		a = append(a, "-o", "ForwardAgent=yes")
	}
	return a
}

// unreachableHint says why a machine does not answer and what to do,
// from the server's view of it: the address it connects from and whether
// the server reaches its sshd.
func unreachableHint(e *client.Engine, ep client.SSHEndpoint) string {
	var where []string
	for _, a := range ep.Addrs() {
		where = append(where, net.JoinHostPort(a, strconv.Itoa(ep.Port)))
	}
	msg := fmt.Sprintf("hearth: %s does not answer at %s from this machine.", ep.Name, strings.Join(where, ", "))
	var dev *api.Device
	if ds, err := e.API.Devices(); err == nil {
		for i := range ds {
			if ds[i].ID == ep.DeviceID {
				dev = &ds[i]
			}
		}
	}
	status := ""
	if dev != nil {
		if s, ok := dev.Env["ssh"].(map[string]any); ok {
			status, _ = s["status"].(string)
		}
	}
	switch {
	case dev != nil && dev.LastIP != "" && !slices.Contains(ep.Addrs(), dev.LastIP) && status != "ok":
		msg += fmt.Sprintf("\n  Its requests reach the Hearth server from %s, an address its sshd does not listen on: it is probably"+
			"\n  behind NAT (a container's private network) or a proxy, and your machines cannot connect in. On that machine,"+
			"\n  set [ssh] address to an address of it your devices reach, or map a port to %s. With a newer Hearth on both sides"+
			"\n  its daemon accepts connections through the Hearth server (the relay): hearth self-update there, and check [ssh] relay is not false.", dev.LastIP, where[0])
	case status == "ok":
		msg += "\n  The Hearth server reaches it, so this machine's network does not (a firewall?): try from another machine."
	default:
		msg += "\n  Your network may not reach it (a firewall, or another network); hearth machine inspect " + ep.Name + " shows what the server sees."
	}
	return msg + "\n  Trying anyway (your ~/.ssh/config may route it)..."
}

func printSSHStatus(st client.SSHStatus) {
	kind := "sshd"
	if st.Builtin {
		kind = "built-in sshd"
	}
	switch {
	case !st.On:
		fmt.Println("ssh: off on this machine (hearth ssh enable)")
	case st.Running && st.External:
		fmt.Printf("ssh: accepting %d key(s) of your devices at %s:%d (an sshd started outside Hearth; keys in ~/.ssh/authorized_keys)\n", st.Keys, st.Address, st.Port)
	case st.Running && st.Shared:
		fmt.Printf("ssh: accepting %d key(s) of your devices at %s:%d (%s pid %d, one for everyone using Hearth on this account)\n", st.Keys, st.Address, st.Port, kind, st.PID)
	case st.Running:
		fmt.Printf("ssh: accepting %d key(s) of your devices at %s:%d (%s pid %d)\n", st.Keys, st.Address, st.Port, kind, st.PID)
	default:
		msg := "not running yet (the daemon starts it within a minute)"
		if st.Err != "" {
			msg = st.Err
		}
		fmt.Println("ssh: " + msg)
	}
}

const sshBlockBegin = "# >>> hearth ssh (managed; hearth ssh config) >>>"
const sshBlockEnd = "# <<< hearth ssh <<<"

// sshAliases are the machines' names in ~/.ssh/config (the same names
// hearth machine list shows).
func sshAliases(e *client.Engine, eps []client.SSHEndpoint) []string {
	by := map[string]string{}
	if ds, err := e.API.Devices(); err == nil {
		by = deviceAliases(e, ds)
	}
	out := make([]string, len(eps))
	for i, ep := range eps {
		if out[i] = by[ep.DeviceID]; out[i] == "" {
			out[i] = client.MachineAlias(ep.Name, nil)
		}
	}
	return out
}

// deviceAliases names every active device (device id -> alias).
func deviceAliases(e *client.Engine, ds []api.Device) map[string]string {
	var ids, names, addrs []string
	var fs []map[string]any
	for _, d := range ds {
		if d.Status != "" && d.Status != "active" {
			continue
		}
		f, _ := d.Machine["facts"].(map[string]any)
		ids, names, fs, addrs = append(ids, d.ID), append(names, d.Name), append(fs, f), append(addrs, d.LastIP)
	}
	out := map[string]string{}
	for i, a := range client.MachineAliases(e.Home, ids, names, fs, addrs) {
		out[ids[i]] = a
	}
	// A name the user gave the machine is its SSH host name too.
	for _, d := range ds {
		if d.Alias != "" && (d.Status == "" || d.Status == "active") {
			out[d.ID] = d.Alias
		}
	}
	return out
}

// findSSHTarget resolves a machine by its alias, else by name or id.
func findSSHTarget(e *client.Engine, eps []client.SSHEndpoint, ref string) (client.SSHEndpoint, error) {
	for i, a := range sshAliases(e, eps) {
		if a == ref || "hearth-"+shortHost(eps[i].Name) == ref {
			return eps[i], nil
		}
	}
	return e.FindSSHEndpoint(ref)
}

// sshConfigResult is what writeSSHConfigResult wrote: the machines in the
// block (alias, name) and the ones left out because nothing reaches them.
type sshConfigResult struct {
	Path             string
	Written, Skipped [][2]string
}

func writeSSHConfig(e *client.Engine, create bool) (int, string, error) {
	r, err := writeSSHConfigResult(e, create)
	return len(r.Written), r.Path, err
}

// writeSSHConfigResult puts one Host entry per machine that can be reached
// (not this one) into ~/.ssh/config, inside a managed block, with Hearth's
// known_hosts so the host keys are checked. On a Mac a machine neither its
// address nor the relay reaches is left out, so ssh, Codex Desktop and VS
// Code do not list hosts that cannot connect; the daemon rewrites the block on
// every sync, so it comes back once it is online. create: write the block
// even if there is none yet (hearth ssh config; on by default on a Mac,
// [ssh] config); otherwise only an existing block is refreshed.
func writeSSHConfigResult(e *client.Engine, create bool) (sshConfigResult, error) {
	h, _ := os.UserHomeDir()
	path := filepath.Join(h, ".ssh", "config")
	res := sshConfigResult{Path: path}
	cur, _ := os.ReadFile(path)
	text := string(cur)
	i, j := strings.Index(text, sshBlockBegin), strings.Index(text, sshBlockEnd)
	if !create && (i < 0 || j < i) && !client.SSHClientConfigOn(e.Home) {
		return res, nil
	}
	all, err := e.SSHEndpoints()
	if err != nil {
		return res, err
	}
	if err := e.WriteKnownHosts(all); err != nil {
		return res, err
	}
	aliases := sshAliases(e, all)
	routes := sshConfigRoutes(e.Home, e.Cfg.DeviceID, all, e.RelayDevices, runtime.GOOS == "darwin")
	var b strings.Builder
	b.WriteString(sshBlockBegin + "\n")
	n := 0
	for k, ep := range all {
		if ep.DeviceID == e.Cfg.DeviceID {
			continue // this machine
		}
		if routes[k].skip {
			res.Skipped = append(res.Skipped, [2]string{aliases[k], ep.Name})
			continue
		}
		n++
		res.Written = append(res.Written, [2]string{aliases[k], ep.Name})
		host := routes[k].host
		fmt.Fprintf(&b, "Host %s\n  HostName %s\n  Port %d\n  User %s\n  IdentityFile %s\n  IdentitiesOnly yes\n  UserKnownHostsFile %s\n  StrictHostKeyChecking yes\n",
			aliases[k], host, ep.Port, ep.User, client.SSHKeyPath(e.Home), client.SSHKnownHosts(e.Home))
		if client.SSHForwardAgent(e.Home) {
			b.WriteString("  ForwardAgent yes\n") // git there uses this device's keys; none stored there
		}
		if routes[k].proxy != "" {
			fmt.Fprintf(&b, "  ProxyCommand %s\n", routes[k].proxy)
		}
	}
	if n == 0 && (i < 0 || j < i) {
		return res, nil // nothing to add, no block to refresh
	}
	b.WriteString(sshBlockEnd + "\n")
	if i >= 0 && j > i {
		text = text[:i] + b.String() + strings.TrimPrefix(text[j+len(sshBlockEnd):], "\n")
	} else {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += b.String()
	}
	if text == string(cur) {
		return res, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return sshConfigResult{Path: path}, err
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return sshConfigResult{Path: path}, err
	}
	return res, nil
}

// sshHostRoute is what a machine's Host entry gets: the address, and a
// ProxyCommand only when the relay is the way to it.
type sshHostRoute struct {
	direct bool // a published endpoint answered from this client
	host   string
	proxy  string
	skip   bool // nothing reaches it: not written
}

// sshConfigRoutes decides the entries of the managed block. A machine whose
// sshd answers from here gets its plain entry, as before the relay existed.
// Only a machine that does not answer but holds a relay connection gets a
// ProxyCommand (direct first, relay when the direct address still does not
// answer), so existing connections and configuration stay as they are. On
// a Mac (skipOffline) a machine that neither answers nor holds a relay
// connection is skipped, so its apps list only hosts that connect (but
// kept while the relay's list is unknown, so a server hiccup does not
// empty the block); elsewhere every machine is written as before. The block is rewritten on every sync, so the entry
// follows reachability.
func sshConfigRoutes(home, self string, eps []client.SSHEndpoint, relayDevices func() ([]string, error), skipOffline bool) []sshHostRoute {
	routes := make([]sshHostRoute, len(eps))
	reachable := make([]bool, len(eps))
	var wg sync.WaitGroup
	for k, ep := range eps {
		routes[k].host = ep.Address
		if ep.DeviceID == self {
			reachable[k] = true // not written
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			addr, ok := ep.ReachableAddress(1500 * time.Millisecond)
			reachable[k] = ok
			if len(ep.Addrs()) > 1 {
				routes[k].host = addr
			}
		}()
	}
	wg.Wait()
	relayOff := client.RelayDisabled(home)
	var relayed []string
	var asked, known bool
	for k, ep := range eps {
		if reachable[k] {
			routes[k].direct = ep.DeviceID != self
			continue
		}
		if relayOff {
			routes[k].skip = skipOffline
			continue
		}
		if !asked {
			asked = true
			var err error
			relayed, err = relayDevices()
			known = err == nil // unknown: no machine is changed
		}
		switch {
		case slices.Contains(relayed, ep.DeviceID):
			routes[k].proxy = relayProxyCommand(home, ep.DeviceID, false)
		case known:
			routes[k].skip = skipOffline
		}
	}
	return routes
}
