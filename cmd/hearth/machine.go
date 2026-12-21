package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/machine"
	"github.com/hearth-project/hearth-cli/internal/paths"
)

// printMachine shows the facts and active profiles of this machine.
func printMachine(home, indent string) {
	m, err := client.Machine(home)
	if err != nil {
		fmt.Printf("%smachine: %v\n", indent, err)
		return
	}
	prof := "none"
	if n := m.Names(); len(n) > 0 {
		prof = strings.Join(n, ", ")
	}
	fmt.Printf("%smachine: %s; profiles: %s", indent, m.Facts.Summary(), prof)
	if ws := paths.Workspace(); ws != "" {
		fmt.Printf("; workspace %s", ws)
	}
	fmt.Println()
	if len(m.File.Profiles) > 0 && len(m.Profiles) == 0 {
		fmt.Printf("%s  no profile matches; steps limited to profiles are skipped (hearth machine add|use)\n", indent)
	}
}

func machineCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "machine",
		Short: "List machines, tags, live resources, health checks and default workspaces",
		Long: "Inspect your machines, assign synced tags, and optionally define machine profiles in\n" +
			"library/machines.toml (matching by os, arch, gpu, hostname or $HEARTH_LABELS) to set a default\n" +
			"working directory (${WORKSPACE}) on matching machines unless `hearth init` set one.",
		RunE: func(*cobra.Command, []string) error {
			home := client.Home()
			printMachine(home, "")
			m, err := client.Machine(home)
			if err != nil {
				return err
			}
			for _, p := range m.File.Profiles {
				mark := " "
				for _, a := range m.Profiles {
					if a.Name == p.Name {
						mark = "*"
					}
				}
				fmt.Printf("%s %-16s %-40s %s\n", mark, p.Name, matchString(p.Match), p.Workspace)
			}
			return nil
		},
	}
	var match map[string]string
	var workspace, desc string
	var here bool
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add or update a profile (--here: match machines like this one)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, a []string) error {
			home := client.Home()
			m, err := client.Machine(home)
			if err != nil {
				return err
			}
			p, _ := m.File.Get(a[0])
			p.Name = a[0]
			if here {
				p.Match = machine.Suggest(m.Facts).Match
			}
			if len(match) > 0 {
				if p.Match == nil {
					p.Match = map[string]string{}
				}
				for k, v := range match {
					p.Match[k] = v
				}
			}
			if workspace != "" {
				p.Workspace = workspace
			}
			if desc != "" {
				p.Description = desc
			}
			m.File.Set(p)
			if err := m.File.Save(client.MachinesPath(home)); err != nil {
				return err
			}
			fmt.Printf("profile %s: %s %s (syncs with your library)\n", p.Name, matchString(p.Match), p.Workspace)
			if !m.Facts.Matches(p) {
				fmt.Println("note: this machine does not match it; `hearth machine use " + p.Name + "` applies it here anyway")
			}
			return nil
		},
	}
	add.Flags().StringToStringVar(&match, "match", nil, "conditions, e.g. --match gpu=rtx4090,rtx5090 --match arch=x86_64 (keys: "+strings.Join(machine.MatchKeys, ", ")+")")
	add.Flags().StringVar(&workspace, "workspace", "", "working directory on these machines, e.g. /mnt/ssd/$USER/work")
	add.Flags().StringVar(&desc, "description", "", "description")
	add.Flags().BoolVar(&here, "here", false, "match machines like this one (by GPU model, else OS and architecture)")
	var listAll, listJSON bool
	var listTag string
	list := &cobra.Command{Use: "list", Short: "List your machines, tags, live resources, tools and status", RunE: func(*cobra.Command, []string) error {
		e, err := engine()
		if err != nil {
			return err
		}
		ds, err := e.API.Devices()
		if err != nil {
			return err
		}
		if listTag != "" {
			var filtered []api.Device
			for _, d := range ds {
				if client.HasTag(e.Home, d, listTag) {
					filtered = append(filtered, d)
				}
			}
			ds = filtered
		}
		if listJSON {
			rows := machineRows(e, ds, listAll)
			if os.Getenv("HEARTH_PROBE_SSH_ROUTES") == "1" {
				machineRoutes(e, ds, rows.Machines)
			}
			return printJSON(rows)
		}
		t := &table{}
		t.add("MACHINE", "STATE", "FACTS", "RESOURCES", "TOOLS", "TAGS", "ENVIRONMENT", "SSH HOST")
		aliases := deviceAliases(e, ds)
		hidden := 0
		for _, d := range ds {
			if d.Status != "" && d.Status != "active" && !listAll {
				hidden++
				continue
			}
			state := "offline"
			if d.Status != "active" {
				state = d.Status
			} else if d.Online {
				state = "online"
			}
			if d.Ephemeral {
				state += " [ephemeral]"
			} else if d.Scope == api.ScopeWorker {
				state += " [worker]"
			}
			facts, _ := d.Machine["facts"].(map[string]any)
			fact := "unknown"
			if facts != nil {
				fact = fmt.Sprintf("%v/%v", facts["os"], facts["arch"])
				if g, ok := facts["gpu"].(string); ok && g != "" {
					fact += " " + g
				}
			}
			res := client.FormatResourceMap(d.Health["resources"])
			if res == "" {
				res = "-"
			}
			tools := client.FormatToolsMap(d.Health["tools"])
			if tools == "" {
				tools = "-"
			}
			tags := strings.Join(client.DeviceTags(e.Home, d), ",")
			if tags == "" {
				tags = "-"
			}
			ag := envSummary(d.Env)
			restore := aliases[d.ID]
			if d.Status != "active" {
				tools, ag, restore = "-", "-", "-"
			}
			t.add(client.DeviceLabel(d), state, fact, res, tools, tags, ag, restore)
		}
		t.fit()
		t.print()
		if hidden > 0 {
			fmt.Printf("%d revoked machine(s) hidden (--all)\n", hidden)
		}
		fmt.Println("details: hearth machine inspect <machine>; tags: hearth machine tag <machine> <tag...>")
		return nil
	}}
	list.Flags().BoolVar(&listAll, "all", false, "also revoked machines")
	list.Flags().BoolVar(&listJSON, "json", false, "machine-readable (the macOS menu bar app reads it)")
	list.Flags().StringVar(&listTag, "tag", "", "only show machines with this tag")
	inspect := &cobra.Command{Use: "inspect <machine>", Short: "Show a machine's public health report", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		e, err := engine()
		if err != nil {
			return err
		}
		ds, err := e.API.Devices()
		if err != nil {
			return err
		}
		d, err := client.FindDevice(ds, a[0])
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(d, "", "  ")
		fmt.Println(string(b))
		return nil
	}}
	check := &cobra.Command{Use: "check", Short: "Check this machine's health now and report it (the daemon does it every 5 minutes)", RunE: func(*cobra.Command, []string) error {
		e, err := engine()
		if err != nil {
			return err
		}
		h, err := reportHealthOf(e)
		if err != nil {
			return err
		}
		for _, name := range client.ProbeTools {
			th := h.Tools[name]
			if th.Installed {
				ver := th.Version
				if ver == "" {
					ver = "installed"
				}
				fmt.Printf("  %-12s %s  %s\n", name, ver, th.Path)
			} else {
				fmt.Printf("  %-12s not installed\n", name)
			}
		}
		if h.SSH != nil {
			switch {
			case !h.SSH.On:
				fmt.Println("  ssh          off")
			case h.SSH.Answers && h.SSH.KeyOK:
				fmt.Printf("  ssh          ok  %s:%d\n", h.SSH.Address, h.SSH.Port)
			default:
				fmt.Printf("  ssh          down (%s)\n", h.SSH.Detail)
			}
		}
		if res := client.FormatResources(h.Resources); res != "" {
			fmt.Printf("  resources    %s\n", res)
		}
		ds, err := e.API.Devices()
		if err != nil {
			return err
		}
		for _, d := range ds {
			if d.ID == e.Cfg.DeviceID {
				fmt.Println("environment:", envSummary(d.Env))
				if _, probs := filterEnv(d.Env); len(probs) > 1 {
					for _, m := range probs {
						fmt.Println("  -", envProblemText(m))
					}
				}
			}
		}
		return nil
	}}
	var cmdJSON bool
	installCmd := &cobra.Command{Use: "install-command", Short: "Print a one-time command that installs hearth on a new machine and logs it in (30 minutes, once)", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		e, err := engine()
		if err != nil {
			return err
		}
		ic, err := e.MakeInstallCommand()
		if err != nil {
			return err
		}
		if cmdJSON {
			return printJSON(ic)
		}
		fmt.Println(ic.Command)
		if ic.OneTime {
			fmt.Fprintln(os.Stderr, "Run it on the new machine within 30 minutes; it logs in without a password and works once.")
		} else {
			fmt.Fprintln(os.Stderr, "Run it on the new machine; it asks for your master password.")
		}
		return nil
	}}
	installCmd.Flags().BoolVar(&cmdJSON, "json", false, "machine-readable (the macOS menu bar app reads it)")
	var tagSet, tagRemove, tagClear, tagNoPush bool
	tagCmd := &cobra.Command{
		Use:   "tag <machine> [tag...]",
		Short: "View or update tags on a machine (synced via config.toml [ssh.tags])",
		Long: "Assign arbitrary labels (e.g. gpu, train, prod, dev) to any machine in your account.\n" +
			"Tags sync across machines with your library and can be used with `hearth exec --tag`,\n" +
			"`hearth machine list --tag`, and MCP tools (`list_machines`, `run_on_machines`).\n\n" +
			"  hearth machine tag gpu-a                show tags on gpu-a\n" +
			"  hearth machine tag gpu-a gpu train      add tags\n" +
			"  hearth machine tag --set gpu-a prod     replace tags\n" +
			"  hearth machine tag --rm gpu-a train     remove tags\n" +
			"  hearth machine tag --clear gpu-a        remove all configured tags",
		Args: cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, a []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			ds, err := e.API.Devices()
			if err != nil {
				return err
			}
			d, err := client.FindDevice(ds, a[0])
			if err != nil {
				return err
			}
			tags := a[1:]
			if len(tags) == 0 && !tagClear && !tagSet {
				cur := client.DeviceTags(e.Home, d)
				if len(cur) == 0 {
					fmt.Printf("%s: (no tags)\n", client.DeviceLabel(d))
				} else {
					fmt.Printf("%s: %s\n", client.DeviceLabel(d), strings.Join(cur, ", "))
				}
				return nil
			}
			var updated []string
			switch {
			case tagClear:
				updated, err = client.SetDeviceTags(e.Home, d.ID, nil)
			case tagRemove:
				updated, err = client.RemoveDeviceTags(e.Home, d.ID, tags)
			case tagSet:
				updated, err = client.SetDeviceTags(e.Home, d.ID, tags)
			default:
				updated, err = client.AddDeviceTags(e.Home, d.ID, tags)
			}
			if err != nil {
				return err
			}
			if !tagNoPush {
				if _, pushErr := e.LibPush(false); pushErr != nil {
					fmt.Fprintf(os.Stderr, "note: saved locally (library push: %v)\n", pushErr)
				}
			}
			if len(updated) == 0 {
				fmt.Printf("%s: tags cleared\n", client.DeviceLabel(d))
			} else {
				fmt.Printf("%s: %s\n", client.DeviceLabel(d), strings.Join(updated, ", "))
			}
			return nil
		},
	}
	tagCmd.Flags().BoolVar(&tagSet, "set", false, "replace existing tags instead of adding")
	tagCmd.Flags().BoolVar(&tagRemove, "rm", false, "remove the given tags")
	tagCmd.Flags().BoolVar(&tagClear, "clear", false, "clear all configured tags on the machine")
	tagCmd.Flags().BoolVar(&tagNoPush, "no-push", false, "save locally without waiting for library upload (daemon or `hearth lib push` syncs it)")

	c.AddCommand(list, inspect, check, add, tagCmd, installCmd, enrollKeyCmd(), machineWaitCmd(),
		&cobra.Command{Use: "rm <name>", Short: "Remove a profile", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
			home := client.Home()
			m, err := client.Machine(home)
			if err != nil {
				return err
			}
			if !m.File.Remove(a[0]) {
				return fmt.Errorf("no profile %q", a[0])
			}
			return report(m.File.Save(client.MachinesPath(home)), "removed profile "+a[0])
		}},
		&cobra.Command{Use: "use [name...]", Short: "Apply profiles to this machine even if they do not match (no names: clear)", RunE: func(_ *cobra.Command, a []string) error {
			home := client.Home()
			m, err := client.Machine(home)
			if err != nil {
				return err
			}
			for _, n := range a {
				if _, ok := m.File.Get(n); !ok {
					return fmt.Errorf("no profile %q (hearth machine add %s)", n, n)
				}
			}
			if err := client.SetChosenProfiles(home, a); err != nil {
				return err
			}
			printMachine(home, "")
			return nil
		}},
		&cobra.Command{Use: "facts", Short: "Print the detected facts as JSON", RunE: func(*cobra.Command, []string) error {
			b, _ := jsonMarshalIndent(client.Facts())
			os.Stdout.Write(append(b, '\n'))
			return nil
		}},
	)
	return c
}

func matchString(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	if len(parts) == 0 {
		return "(manual: machine use)"
	}
	return strings.Join(parts, " ")
}

func jsonMarshalIndent(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

// isIgnoredEnvProblem drops retired agent/tool installation, codex-mixin route,
// and recipe checks that older servers may still return in device env reports.
func isIgnoredEnvProblem(code string) bool {
	switch code {
	case "missing", "outdated", "doctor", "integration", "node", "steps",
		"no_login", "bypass", "unreachable", "shared_home", "stale_app_server":
		return true
	}
	return false
}

// filterEnv filters out retired agent/tool problems from a server's env report
// and recomputes the effective status.
func filterEnv(env map[string]any) (string, []map[string]any) {
	st, _ := env["status"].(string)
	if st == "" || st == "unknown" {
		return st, nil
	}
	raw, _ := env["problems"].([]any)
	var probs []map[string]any
	effective := "ok"
	for _, p := range raw {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		code, _ := pm["code"].(string)
		if isIgnoredEnvProblem(code) {
			continue
		}
		probs = append(probs, pm)
		if lvl, _ := pm["level"].(string); lvl == "error" {
			effective = "error"
		} else if effective != "error" {
			effective = "warn"
		}
	}
	return effective, probs
}

// envSummary is the server's environment check in one cell.
func envSummary(env map[string]any) string {
	st, probs := filterEnv(env)
	switch st {
	case "ok":
		return "ok"
	case "", "unknown":
		return "not reported"
	}
	var first string
	if len(probs) > 0 {
		first = envProblemText(probs[0])
	}
	if len(probs) > 1 {
		return fmt.Sprintf("%d problems: %s, …", len(probs), first)
	}
	return first
}

func envProblemText(p map[string]any) string {
	s := func(k string) string { v, _ := p[k].(string); return v }
	switch s("code") {
	case "hearth":
		return "hearth " + s("have") + " → " + s("latest")
	case "ssh_down":
		return "remote ssh does not work: " + s("detail")
	case "ssh_hostkey":
		return "remote ssh answers with another host key"
	case "ssh_blocked":
		return "sshd works here, but the server cannot reach " + s("have")
	case "ssh_nat":
		return "the server cannot reach " + s("have") + ": the machine's requests come from " + s("detail") + ", an address sshd does not listen on (NAT or a proxy): set [ssh] address there, or map a port"
	}
	return s("code")
}

// reportHealth runs the health check and sends it to the server.
func reportHealth(e *client.Engine) error { _, err := reportHealthOf(e); return err }

func reportHealthOf(e *client.Engine) (client.HealthReport, error) {
	h := e.MachineHealth()
	_, err := e.API.HeartbeatReport(map[string]any{"facts": h.Machine, "profiles": h.Profiles, "workspace": h.Workspace},
		map[string]any{"status": h.Status, "client": h.Client, "tools": h.Tools,
			"issues": h.Issues, "ssh": h.SSH, "resources": h.Resources, "checked_at": h.CheckedAt})
	return h, err
}

// reportHealthQuiet reports after a change (a restore step done); a
// failure only means the daemon reports it a few minutes later.
func reportHealthQuiet(e *client.Engine) { _ = reportHealth(e) }

// machinesJSON is `hearth machine list --json`: what the console's machine
// list shows, for the macOS menu bar app and scripts. Public readiness data
// only (never credentials or contents).
type machinesJSON struct {
	Server   string        `json:"server"`
	Email    string        `json:"email"`
	Machines []machineJSON `json:"machines"`
}

type machineJSON struct {
	ID        string                     `json:"id"`
	Name      string                     `json:"name"`            // device (host) name
	Alias     string                     `json:"alias,omitempty"` // the name the user gave it
	Label     string                     `json:"label"`           // "alias (host)"
	Host      string                     `json:"host"`            // SSH host name; sentences about the machine use it
	This      bool                       `json:"this,omitempty"`  // the machine this command runs on
	Status    string                     `json:"status"`          // active, revoked
	Online    bool                       `json:"online"`
	Scope     string                     `json:"scope,omitempty"`
	Ephemeral bool                       `json:"ephemeral,omitempty"`
	LastSeen  int64                      `json:"last_seen"`
	IP        string                     `json:"ip,omitempty"`
	OS        string                     `json:"os,omitempty"`
	Arch      string                     `json:"arch,omitempty"`
	GPU       string                     `json:"gpu,omitempty"`
	Tags      []string                   `json:"tags,omitempty"`
	Resources map[string]any             `json:"resources,omitempty"`
	Tools     map[string]client.ToolInfo `json:"tools,omitempty"`
	Version   string                     `json:"version,omitempty"` // Hearth client version
	Env       string                     `json:"env"`               // ok, warn, error, unknown
	Problems  []problemJSON              `json:"problems"`
	SSH       string                     `json:"ssh,omitempty"`       // ok, blocked, down, off, checking, stale
	SSHRoute  string                     `json:"ssh_route,omitempty"` // locally probed direct, relay or unreachable
	SSHAddr   string                     `json:"ssh_addr,omitempty"`
	CheckedAt int64                      `json:"checked_at,omitempty"`
}

type problemJSON struct {
	Code   string `json:"code"`
	Level  string `json:"level"`
	Tool   string `json:"tool,omitempty"`
	Have   string `json:"have,omitempty"`
	Latest string `json:"latest,omitempty"`
	Behind int    `json:"behind,omitempty"`
	Text   string `json:"text"` // English, as `hearth machine list` prints it
}

func machineRows(e *client.Engine, ds []api.Device, all bool) machinesJSON {
	out := machinesJSON{Server: e.Cfg.Server, Email: e.Cfg.Email, Machines: []machineJSON{}}
	hosts := deviceAliases(e, ds)
	for _, d := range ds {
		if d.Status != "" && d.Status != "active" && !all {
			continue
		}
		m := machineJSON{ID: d.ID, Name: d.Name, Alias: d.Alias, Label: client.DeviceLabel(d), Host: hosts[d.ID],
			This: d.ID == e.Cfg.DeviceID, Status: orDefault(d.Status, "active"), Online: d.Online, Scope: d.Scope, Ephemeral: d.Ephemeral, LastSeen: d.LastSeen,
			IP: d.LastIP, Env: "unknown", Problems: []problemJSON{}}
		if m.Host == "" {
			m.Host = d.Name
		}
		if f, _ := d.Machine["facts"].(map[string]any); f != nil {
			m.OS, _ = f["os"].(string)
			m.Arch, _ = f["arch"].(string)
			m.GPU, _ = f["gpu"].(string)
		}
		m.Tags = client.DeviceTags(e.Home, d)
		if res, _ := d.Health["resources"].(map[string]any); len(res) > 0 {
			m.Resources = res
		}
		if tools := client.ExtractProbedTools(d.Health["tools"]); len(tools) > 0 {
			m.Tools = tools
		}
		m.Version, _ = d.Health["client"].(string)
		st, probs := filterEnv(d.Env)
		if st != "" {
			m.Env = st
		}
		if at, _ := d.Env["checked_at"].(float64); at > 0 {
			m.CheckedAt = int64(at)
		}
		for _, pm := range probs {
			str := func(k string) string { v, _ := pm[k].(string); return v }
			n, _ := pm["behind"].(float64)
			m.Problems = append(m.Problems, problemJSON{Code: str("code"), Level: str("level"), Tool: str("tool"),
				Have: str("have"), Latest: str("latest"), Behind: int(n), Text: envProblemText(pm)})
		}
		if ssh, _ := d.Env["ssh"].(map[string]any); ssh != nil {
			m.SSH, _ = ssh["status"].(string)
			if a, _ := ssh["address"].(string); a != "" {
				m.SSHAddr = a
				if p, _ := ssh["port"].(float64); p > 0 {
					m.SSHAddr = fmt.Sprintf("%s:%d", a, int(p))
				}
			}
		}
		out.Machines = append(out.Machines, m)
	}
	return out
}

// The server checks SSH readiness from its own network. For the desktop map,
// probe the advertised addresses from here with the same policy as SSH config.
func machineRoutes(e *client.Engine, ds []api.Device, rows []machineJSON) {
	reports := make(map[string]map[string]any, len(ds))
	for _, d := range ds {
		reports[d.ID], _ = d.Health["ssh"].(map[string]any)
	}
	var eps []client.SSHEndpoint
	var indexes []int
	for i, m := range rows {
		if m.This || !m.Online || m.Status != "active" {
			continue
		}
		switch m.SSH {
		case "ok", "blocked", "checking":
		default:
			continue
		}
		report := reports[m.ID]
		address, _ := report["address"].(string)
		port, _ := report["port"].(float64)
		if address == "" || port < 1 || port > 65535 {
			continue
		}
		ep := client.SSHEndpoint{DeviceID: m.ID, Address: address, Port: int(port)}
		addrs, _ := report["addresses"].([]any)
		for _, a := range addrs {
			if ip, ok := a.(string); ok && ip != "" {
				ep.Addresses = append(ep.Addresses, ip)
			}
		}
		eps = append(eps, ep)
		indexes = append(indexes, i)
	}
	for i, r := range sshConfigRoutes(e.Home, e.Cfg.DeviceID, eps, e.RelayDevices, true) {
		rows[indexes[i]].SSHRoute = r.mapRoute()
	}
}

func (r sshHostRoute) mapRoute() string {
	switch {
	case r.direct:
		return "direct"
	case r.proxy != "":
		return "relay"
	case r.skip:
		return "unreachable"
	default:
		return ""
	}
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
