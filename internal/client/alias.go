package client

import (
	"net"
	"regexp"
	"strings"
)

// Machine aliases: the default name a machine gets on setup and in ~/.ssh/config
// is its lowercased short hostname (up to the first dot, unless it is an IP),
// with non-alphanumeric characters normalized to "-". [ssh.aliases] in
// config.toml or a device alias overrides it.

var nonAliasRE = regexp.MustCompile(`[^a-z0-9]+`)

// MachineAlias builds a machine's default alias from its hostname (lowercased).
func MachineAlias(name string, _ map[string]any) string {
	host := strings.ToLower(name)
	if net.ParseIP(host) == nil {
		if i := strings.IndexByte(host, '.'); i > 0 {
			host = host[:i]
		}
	}
	host = strings.Trim(nonAliasRE.ReplaceAllString(host, "-"), "-")
	if host == "" {
		return "machine"
	}
	return host
}

// MachineAliases gives every machine a unique alias: [ssh.aliases] first,
// then MachineAlias; machines that would share one get their id's start.
// Devices with the same name and address (two Hearth homes on one machine)
// are one machine and share the alias.
func MachineAliases(home string, ids, names []string, facts []map[string]any, addrs ...[]string) []string {
	manual := map[string]string{}
	if c, err := UserConfig(home); err == nil && c.SSH != nil {
		for k, v := range c.SSH.Aliases {
			manual[k] = v
		}
	}
	out := make([]string, len(ids))
	count := map[string]int{}
	same := map[string]bool{} // alias|address already counted
	for i := range ids {
		if a := manual[ids[i]]; a != "" {
			out[i] = a
		} else {
			out[i] = MachineAlias(names[i], facts[i])
		}
		addr := ""
		if len(addrs) > 0 && i < len(addrs[0]) {
			addr = addrs[0][i]
		}
		if k := out[i] + "|" + addr; addr == "" || !same[k] {
			same[k] = true
			count[out[i]]++
		}
	}
	for i := range out {
		if count[out[i]] > 1 && manual[ids[i]] == "" {
			out[i] += "-" + ids[i][:min(6, len(ids[i]))]
		}
	}
	return out
}
