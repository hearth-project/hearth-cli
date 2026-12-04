package server

import (
	"bufio"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sshReach remembers, per address, whether the server reached an SSH
// server there (banner within 3 s). A check runs in the background at most
// every 5 minutes, so listing machines never waits for it.
type sshReach struct {
	mu sync.Mutex
	m  map[string]sshReachEntry
}

type sshReachEntry struct {
	ok, running bool
	at          time.Time
}

func (r *sshReach) check(addr string, port int) (ok, done bool) {
	if addr == "" || port == 0 {
		return false, false
	}
	k := net.JoinHostPort(addr, strconv.Itoa(port))
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]sshReachEntry{}
	}
	e, seen := r.m[k]
	if (!seen || time.Since(e.at) > 5*time.Minute) && !e.running {
		e.running = true
		r.m[k] = e
		go func() {
			res := sshAnswers(k)
			r.mu.Lock()
			r.m[k] = sshReachEntry{ok: res, at: time.Now()}
			r.mu.Unlock()
		}()
	}
	return e.ok, seen && !e.at.IsZero()
}

func sshAnswers(hostport string) bool {
	c, err := net.DialTimeout("tcp", hostport, 3*time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && strings.HasPrefix(line, "SSH-")
}

// The health check of a machine, from its latest health report (sent with the
// heartbeat): SSH reachability and whether the Hearth client is up to date.
// Shown in the Hearth app and by `hearth machine`.

// EnvProblem is one finding. Code says what it is; the CLI and app word it.
type EnvProblem struct {
	Level  string `json:"level"` // error, warn
	Code   string `json:"code"`  // hearth, ssh_down, ssh_hostkey, ssh_blocked, ssh_nat
	Tool   string `json:"tool,omitempty"`
	Have   string `json:"have,omitempty"`
	Latest string `json:"latest,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// MachineEnv is a machine's health check.
type MachineEnv struct {
	Status    string       `json:"status"` // ok, warn, error, unknown
	Problems  []EnvProblem `json:"problems"`
	SSH       *EnvSSH      `json:"ssh,omitempty"`
	CheckedAt int64        `json:"checked_at,omitempty"`
}

// EnvSSH says whether the user's devices can SSH into the machine.
type EnvSSH struct {
	Status  string `json:"status"` // ok, off, down, blocked (the machine answers itself, the server cannot reach it), checking, stale
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

type reportedHealth struct {
	SSH *struct {
		On        bool     `json:"on"`
		Running   bool     `json:"running"`
		Address   string   `json:"address"`
		Addresses []string `json:"addresses"` // all it listens on (newer clients, when more than one)
		Port      int      `json:"port"`
		Answers   bool     `json:"answers"`
		KeyOK     bool     `json:"key_ok"`
		Detail    string   `json:"detail"`
	} `json:"ssh"`
	Client    string `json:"client"` // Hearth build that made the report (newer than the stored one right after an update)
	CheckedAt int64  `json:"checked_at"`
}

// machineEnv judges a machine. clientVersion is the Hearth build it runs,
// lastIP the address its requests come from, device its device id (to see
// whether it holds a relay connection).
func (s *Server) machineEnv(healthJSON, clientVersion, lastIP, device string) *MachineEnv {
	var h reportedHealth
	if strings.TrimSpace(healthJSON) == "" || healthJSON == "{}" || json.Unmarshal([]byte(healthJSON), &h) != nil || h.CheckedAt == 0 {
		return &MachineEnv{Status: "unknown", Problems: []EnvProblem{}}
	}
	env := &MachineEnv{Problems: []EnvProblem{}, CheckedAt: h.CheckedAt}
	add := func(p EnvProblem) { env.Problems = append(env.Problems, p) }
	if x := h.SSH; x != nil {
		es := &EnvSSH{Address: x.Address, Port: x.Port, Detail: x.Detail}
		switch {
		case !x.On:
			es.Status = "off"
		case s.now()-h.CheckedAt > 15*60:
			es.Status = "stale" // an old report (machine offline): nothing to judge now
		case !x.Answers:
			es.Status = "down"
			add(EnvProblem{Level: "error", Code: "ssh_down", Tool: "ssh", Detail: x.Detail})
		case !x.KeyOK:
			es.Status = "down"
			add(EnvProblem{Level: "error", Code: "ssh_hostkey", Tool: "ssh", Detail: x.Detail})
		default:
			addrs := x.Addresses
			if len(addrs) == 0 {
				addrs = []string{x.Address}
			}
			reached, done := "", true
			for _, a := range addrs {
				ok, d := s.sshReach.check(a, x.Port)
				if ok && reached == "" {
					reached = a
				}
				done = done && d
			}
			switch {
			case reached != "":
				es.Status, es.Address = "ok", reached
			case !done:
				es.Status = "checking"
			case s.relayConnected(device):
				// The server cannot dial the sshd itself (a container's private
				// network), but the machine accepts connections through the
				// relay, which is how every device reaches it: not a problem.
				es.Status, es.Detail = "ok", "reachable through the server relay"
			default:
				es.Status = "blocked"
				p := EnvProblem{Level: "warn", Code: "ssh_blocked", Tool: "ssh", Have: x.Address + ":" + strconv.Itoa(x.Port)}
				if lastIP != "" && !slices.Contains(addrs, lastIP) {
					// It reaches the server from an address it does not
					// listen on (has not): NAT, nobody can connect in.
					p.Code, p.Detail = "ssh_nat", lastIP
					es.Detail = "behind NAT: its requests come from " + lastIP
				}
				add(p)
			}
		}
		env.SSH = es
	}
	if h.Client != "" {
		clientVersion = h.Client
	}
	if served := s.servedVersion(); served != "" && clientVersion != "" && clientVersion < served && !strings.HasSuffix(clientVersion, "-dev") {
		add(EnvProblem{Level: "warn", Code: "hearth", Tool: "hearth", Have: clientVersion, Latest: served})
	}
	env.Status = "ok"
	for _, p := range env.Problems {
		if p.Level == "error" {
			env.Status = "error"
			break
		}
		env.Status = "warn"
	}
	return env
}
