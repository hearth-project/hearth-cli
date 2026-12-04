package server

import (
	"net"
	"strconv"
	"testing"
	"time"
)

// Legacy tool and agent installation reports (codex, codex-mixin, claude, node)
// are ignored; machine health only evaluates SSH reachability and Hearth version.
func TestMachineEnvIgnoresAgentAndToolChecks(t *testing.T) {
	s := &Server{}
	health := `{"checked_at":1,
	 "agents":{"codex":{"enabled":true,"installed":false,"ready":false},
	           "claude":{"enabled":true,"installed":true,"ready":false}},
	 "tools":{"codex":{"expected":true,"installed":false},
	          "codex-mixin":{"expected":true,"installed":false,"ok":false,"detail":"down"},
	          "claude":{"expected":true,"installed":true,"version":"2.1.293","ok":false},
	          "node":{"expected":true,"installed":true,"version":"18.0.0"}}}`
	env := s.machineEnv(health, "", "", "")
	if env.Status != "ok" || len(env.Problems) != 0 {
		t.Fatalf("expected ok with no tool/agent problems, got %+v", env)
	}
	if s.machineEnv("{}", "", "", "").Status != "unknown" {
		t.Fatal("no report is unknown")
	}
}

// SSH that does not answer is an error (red); the server's own reachability
// check runs in the background.
func TestMachineEnvSSHAndLevels(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &Server{cfg: Config{Now: func() time.Time { return now }}}
	at := strconv.FormatInt(now.Unix(), 10)
	env := s.machineEnv(`{"checked_at":`+at+`,"tools":{"codex":{"expected":true,"installed":false}},
	 "ssh":{"on":true,"running":false,"address":"127.0.0.1","port":1,"answers":false,"detail":"sshd not found"}}`, "", "", "")
	if len(env.Problems) != 1 || env.Problems[0].Code != "ssh_down" || env.Problems[0].Level != "error" || env.SSH.Status != "down" {
		t.Fatalf("%+v %+v", env.Problems, env.SSH)
	}
	// Answers locally: the server checks it can reach it too.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("SSH-2.0-OpenSSH_8.2\r\n"))
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	rep := `{"checked_at":` + at + `,"ssh":{"on":true,"running":true,"address":"127.0.0.1","port":` + strconv.Itoa(port) + `,"answers":true,"key_ok":true}}`
	if e := s.machineEnv(rep, "", "", ""); e.SSH.Status != "checking" || len(e.Problems) != 0 {
		t.Fatalf("first look: %+v", e.SSH)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		e := s.machineEnv(rep, "", "", "")
		if e.SSH.Status == "ok" && e.Status == "ok" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never reached: %+v", e.SSH)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// An old report (machine offline) is not judged.
	old := strconv.FormatInt(now.Unix()-3600, 10)
	if e := s.machineEnv(`{"checked_at":`+old+`,"ssh":{"on":true,"answers":false}}`, "", "", ""); e.SSH.Status != "stale" || len(e.Problems) != 0 {
		t.Fatalf("stale: %+v %+v", e.SSH, e.Problems)
	}
}

// A machine listening on several addresses is reachable when one answers;
// one the server cannot reach whose requests come from an address it does
// not listen on is behind NAT.
func TestMachineEnvSSHAddresses(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &Server{cfg: Config{Now: func() time.Time { return now }}}
	at := strconv.FormatInt(now.Unix(), 10)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
			c.Close()
		}
	}()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	wait := func(rep, lastIP string, done func(*MachineEnv) bool) *MachineEnv {
		deadline := time.Now().Add(5 * time.Second)
		for {
			e := s.machineEnv(rep, "", lastIP, "")
			if done(e) || time.Now().After(deadline) {
				return e
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	two := `{"checked_at":` + at + `,"ssh":{"on":true,"running":true,"address":"127.0.0.2","addresses":["127.0.0.2","127.0.0.1"],"port":` + port + `,"answers":true,"key_ok":true}}`
	if e := wait(two, "127.0.0.2", func(e *MachineEnv) bool { return e.SSH.Status == "ok" }); e.SSH.Status != "ok" || e.SSH.Address != "127.0.0.1" {
		t.Fatalf("second address answers: %+v", e.SSH)
	}
	l.Close()
	nat := `{"checked_at":` + at + `,"ssh":{"on":true,"running":true,"address":"127.0.0.3","port":` + port + `,"answers":true,"key_ok":true}}`
	e := wait(nat, "10.79.185.146", func(e *MachineEnv) bool { return e.SSH.Status == "blocked" })
	if e.SSH.Status != "blocked" || len(e.Problems) != 1 || e.Problems[0].Code != "ssh_nat" || e.Problems[0].Detail != "10.79.185.146" {
		t.Fatalf("nat: %+v %+v", e.SSH, e.Problems)
	}
	e = wait(nat, "127.0.0.3", func(e *MachineEnv) bool { return e.SSH.Status == "blocked" })
	if len(e.Problems) != 1 || e.Problems[0].Code != "ssh_blocked" {
		t.Fatalf("blocked: %+v", e.Problems)
	}
}

// A machine the server cannot dial (a container behind NAT) that holds a
// relay connection is reachable by every device: no ssh problem is raised.
func TestMachineEnvSSHRelayConnected(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &Server{relay: newRelayHub(), cfg: Config{Now: func() time.Time { return now }}}
	at := strconv.FormatInt(now.Unix(), 10)
	// 127.0.0.1:1 refuses connections, so the direct probe fails.
	rep := `{"checked_at":` + at + `,"ssh":{"on":true,"running":true,"address":"127.0.0.1","port":1,"answers":true,"key_ok":true}}`
	s.relay.agents["dev1"] = &relayAgent{}
	wait := func(device string) *MachineEnv {
		deadline := time.Now().Add(5 * time.Second)
		for {
			e := s.machineEnv(rep, "", "10.79.185.146", device)
			if (e.SSH.Status != "checking") || time.Now().After(deadline) {
				return e
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if e := wait("dev1"); e.SSH.Status != "ok" || len(e.Problems) != 0 {
		t.Fatalf("relay connected: %+v %+v", e.SSH, e.Problems)
	}
	if e := wait("other"); e.SSH.Status != "blocked" || len(e.Problems) != 1 || e.Problems[0].Code != "ssh_nat" {
		t.Fatalf("not on the relay: %+v %+v", e.SSH, e.Problems)
	}
}
