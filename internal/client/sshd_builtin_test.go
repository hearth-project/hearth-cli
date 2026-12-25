package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/hearth-project/hearth-cli/internal/library"
)

type builtinTestHarness struct {
	t          *testing.T
	dir        string
	hostKey    string
	clientKey  string
	clientPub  string
	authKeys   string
	knownHosts string
	user       string
	addr       string
	port       int
	cancel     context.CancelFunc
	done       chan error
}

func startBuiltinTestHarness(t *testing.T, authContent string, setEnv, permitUserEnv []string) *builtinTestHarness {
	t.Helper()
	dir := t.TempDir()
	hostKey := filepath.Join(dir, "host_ed25519")
	hostPub, err := ensureKey(hostKey, "test-host")
	if err != nil {
		t.Fatal(err)
	}
	clientKey := filepath.Join(dir, "client_ed25519")
	clientPub, err := ensureKey(clientKey, "test-client")
	if err != nil {
		t.Fatal(err)
	}
	if authContent == "" {
		authContent = clientPub + "\n"
	}
	authKeys := filepath.Join(dir, "authorized_keys")
	if err := os.WriteFile(authKeys, []byte(authContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Pick an unused loopback port.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}

	knownHosts := filepath.Join(dir, "known_hosts")
	khLine := fmt.Sprintf("[127.0.0.1]:%d %s\n", port, hostPub)
	if err := os.WriteFile(knownHosts, []byte(khLine), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunBuiltinSSHD(ctx, BuiltinSSHDConfig{
			ListenAddrs:    []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))},
			HostKeyPath:    hostKey,
			AuthorizedKeys: authKeys,
			AllowedUser:    u.Username,
			SetEnv:         setEnv,
			PermitUserEnv:  permitUserEnv,
			PIDFile:        filepath.Join(dir, "sshd.pid"),
			ServerVersion:  "test-1.0",
			Logf:           t.Logf,
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if listening("127.0.0.1", port) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !listening("127.0.0.1", port) {
		cancel()
		t.Fatalf("builtin sshd did not listen on 127.0.0.1:%d", port)
	}

	h := &builtinTestHarness{
		t:          t,
		dir:        dir,
		hostKey:    hostKey,
		clientKey:  clientKey,
		clientPub:  clientPub,
		authKeys:   authKeys,
		knownHosts: knownHosts,
		user:       u.Username,
		addr:       "127.0.0.1",
		port:       port,
		cancel:     cancel,
		done:       done,
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("builtin sshd did not exit cleanly")
		}
	})
	return h
}

func (h *builtinTestHarness) baseSSHArgs() []string {
	return []string{
		"-F", "/dev/null",
		"-i", h.clientKey,
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "UserKnownHostsFile=" + h.knownHosts,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "LogLevel=ERROR",
		"-p", strconv.Itoa(h.port),
	}
}

func (h *builtinTestHarness) dialGoSSH(keyPath string) (*ssh.Client, error) {
	if keyPath == "" {
		keyPath = h.clientKey
	}
	kb, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(kb)
	if err != nil {
		return nil, err
	}
	return ssh.Dial("tcp", net.JoinHostPort(h.addr, strconv.Itoa(h.port)), &ssh.ClientConfig{
		User:            h.user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	})
}

func TestBuiltinSSHDExecStdioExitCodeAndEnv(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed")
	}
	t.Setenv("HEARTH_DAEMON", "1")
	h := startBuiltinTestHarness(t, "", []string{"HEARTH_USER=alice@example.com"}, nil)

	// 1) Stdout/stderr separation + stdin piping + SSH_CONNECTION + HEARTH_DAEMON stripped.
	args := append(h.baseSSHArgs(), "-T", h.user+"@"+h.addr,
		`cat; printf 'out-line:%s:%s:%s\n' "${HEARTH_USER:-}" "${HEARTH_DAEMON:-}" "${SSH_CONNECTION:+set}"; echo err-line >&2`)
	cmd := exec.Command("ssh", args...)
	cmd.Stdin = strings.NewReader("stdin-payload\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("ssh exec failed: %v (stderr=%q)", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "stdin-payload\n") {
		t.Fatalf("stdout missing stdin payload: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "out-line:alice@example.com::set\n") {
		t.Fatalf("stdout missing expected env values: %q", stdout.String())
	}
	if strings.TrimSpace(stderr.String()) != "err-line" {
		t.Fatalf("stderr = %q, want err-line", stderr.String())
	}

	// 2) Non-zero exit code propagation.
	args2 := append(h.baseSSHArgs(), "-T", h.user+"@"+h.addr, "exit 42")
	err := exec.Command("ssh", args2...).Run()
	var ee *exec.ExitError
	if err == nil || !isExitCode(err, 42, &ee) {
		t.Fatalf("expected exit 42, got %v", err)
	}
}

func isExitCode(err error, want int, ee **exec.ExitError) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*exec.ExitError); ok {
		*ee = e
		return e.ExitCode() == want
	}
	return false
}

func TestBuiltinSSHDPtyResizeAndEnv(t *testing.T) {
	h := startBuiltinTestHarness(t, "", nil, nil)
	cl, err := h.dialGoSSH("")
	if err != nil {
		t.Fatalf("dialGoSSH: %v", err)
	}
	defer cl.Close()

	sess, err := cl.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	if err := sess.RequestPty("xterm-256color", 30, 100, ssh.TerminalModes{}); err != nil {
		t.Fatalf("RequestPty: %v", err)
	}
	in, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sess.Stdout = &out

	if err := sess.Start(`read _; printf 'SZ=%s TTY=%s CONN=%s TERM=%s\n' "$(stty size)" "${SSH_TTY:+yes}" "${SSH_CONNECTION:+yes}" "$TERM"`); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Resize PTY before releasing the read barrier so stty sees the updated size.
	time.Sleep(150 * time.Millisecond)
	if err := sess.WindowChange(45, 120); err != nil {
		t.Fatalf("WindowChange: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	_, _ = io.WriteString(in, "go\n")
	if err := sess.Wait(); err != nil {
		t.Fatalf("Wait: %v (out=%q)", err, out.String())
	}
	got := out.String()
	for _, want := range []string{"SZ=45 120", "TTY=yes", "CONN=yes", "TERM=xterm-256color"} {
		if !strings.Contains(got, want) {
			t.Fatalf("PTY output missing %q: %q", want, got)
		}
	}
}

func TestBuiltinSSHDDetachedJobSurvivesExecExit(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed")
	}
	h := startBuiltinTestHarness(t, "", nil, nil)
	marker := filepath.Join(h.dir, "detached-survived.txt")

	// Start a detached background job (exact `hearth ssh job start` pattern:
	// stdin/stdout/stderr redirected away from session pipes, new session via nohup/setsid).
	script := fmt.Sprintf(`nohup sh -c 'sleep 0.35; echo ok > %s' </dev/null >/dev/null 2>&1 & echo started:$!`, marker)
	args := append(h.baseSSHArgs(), "-T", h.user+"@"+h.addr, script)

	t0 := time.Now()
	out, err := exec.Command("ssh", args...).CombinedOutput()
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("ssh job start failed: %v (out=%q)", err, string(out))
	}
	if !strings.Contains(string(out), "started:") {
		t.Fatalf("unexpected output: %q", string(out))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("ssh exec waited too long for detached job: %v", elapsed)
	}

	// Wait for the detached process to finish writing marker AFTER SSH exited.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(b)) == "ok" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("detached background job did not survive exec exit (marker %s missing)", marker)
}

func TestBuiltinSSHDPortForwardLocalAndReverse(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed")
	}
	h := startBuiltinTestHarness(t, "", nil, nil)

	// Target echo server for both -L and -R tests.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				b, _ := io.ReadAll(conn)
				_, _ = conn.Write(append([]byte("echo:"), b...))
			}(c)
		}
	}()

	freePort := func() int {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		return p
	}

	// 1) Local forward (-L -> direct-tcpip) with half-close verification.
	localPort := freePort()
	ctxL, cancelL := context.WithCancel(context.Background())
	defer cancelL()
	argsL := append(h.baseSSHArgs(), "-N", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, echoPort),
		h.user+"@"+h.addr)
	cmdL := exec.CommandContext(ctxL, "ssh", argsL...)
	if err := cmdL.Start(); err != nil {
		t.Fatalf("start ssh -L: %v", err)
	}
	defer func() { cancelL(); _ = cmdL.Wait() }()

	if !waitTCP(t, "127.0.0.1", localPort, 5*time.Second) {
		t.Fatalf("ssh -L port %d did not listen", localPort)
	}
	if got := roundTripHalfClose(t, "127.0.0.1", localPort, "hello-local"); got != "echo:hello-local" {
		t.Fatalf("-L roundtrip = %q, want echo:hello-local", got)
	}

	// 2) Reverse forward (-R -> tcpip-forward + forwarded-tcpip).
	revPort := freePort()
	ctxR, cancelR := context.WithCancel(context.Background())
	defer cancelR()
	argsR := append(h.baseSSHArgs(), "-N", "-o", "ExitOnForwardFailure=yes",
		"-R", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", revPort, echoPort),
		h.user+"@"+h.addr)
	cmdR := exec.CommandContext(ctxR, "ssh", argsR...)
	if err := cmdR.Start(); err != nil {
		t.Fatalf("start ssh -R: %v", err)
	}
	defer func() { cancelR(); _ = cmdR.Wait() }()

	if !waitTCP(t, "127.0.0.1", revPort, 5*time.Second) {
		t.Fatalf("ssh -R port %d did not listen", revPort)
	}
	if got := roundTripHalfClose(t, "127.0.0.1", revPort, "hello-reverse"); got != "echo:hello-reverse" {
		t.Fatalf("-R roundtrip = %q, want echo:hello-reverse", got)
	}
}

func waitTCP(t *testing.T, host string, port int, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if listening(host, port) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func roundTripHalfClose(t *testing.T, host string, port int, payload string) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s:%d: %v", host, port, err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(b)
}

func TestBuiltinSSHDForwardAgent(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed")
	}
	if _, err := exec.LookPath("ssh-add"); err != nil {
		t.Skip("ssh-add not installed")
	}
	h := startBuiltinTestHarness(t, "", nil, nil)

	// Start an in-process SSH agent with a synthetic ed25519 key.
	ring := agent.NewKeyring()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := ring.Add(agent.AddedKey{PrivateKey: priv, Comment: "hearth-agent-test"}); err != nil {
		t.Fatal(err)
	}

	// Keep unix socket path short (macOS 104-char sun_path limit).
	sockDir, err := os.MkdirTemp("/tmp", "ha-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "a.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = agent.ServeAgent(ring, conn)
			}(c)
		}
	}()

	args := append(h.baseSSHArgs(), "-T", "-o", "ForwardAgent=yes", h.user+"@"+h.addr, "ssh-add -L")
	cmd := exec.Command("ssh", args...)
	cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+sockPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-add -L over forwarded agent failed: %v (out=%q)", err, string(out))
	}
	if !strings.Contains(string(out), "hearth-agent-test") {
		t.Fatalf("forwarded agent output missing test key comment: %q", string(out))
	}
}

func TestBuiltinSSHDKeyExpiryEnvAndDynamicReload(t *testing.T) {
	dir := t.TempDir()
	expiredKey := filepath.Join(dir, "expired_ed25519")
	expiredPub, err := ensureKey(expiredKey, "expired")
	if err != nil {
		t.Fatal(err)
	}
	validKey := filepath.Join(dir, "valid_ed25519")
	validPub, err := ensureKey(validKey, "valid")
	if err != nil {
		t.Fatal(err)
	}

	authContent := fmt.Sprintf(
		"expiry-time=\"20200101\" %s\n"+
			"environment=\"HEARTH_USER=bob@example.com\",environment=\"HEARTH_HOME=/tmp/bob-ws\",environment=\"DISALLOWED=evil\",expiry-time=\"20990101\" %s\n",
		expiredPub, validPub,
	)
	h := startBuiltinTestHarness(t, authContent, nil, []string{"HEARTH_USER", "HEARTH_HOME"})

	// 1) Expired key must be rejected.
	if cl, err := h.dialGoSSH(expiredKey); err == nil {
		cl.Close()
		t.Fatal("expired key was unexpectedly accepted")
	}

	// 2) Valid key accepted with ONLY permitted environment= vars applied.
	cl, err := h.dialGoSSH(validKey)
	if err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	sess, err := cl.NewSession()
	if err != nil {
		cl.Close()
		t.Fatal(err)
	}
	out, err := sess.CombinedOutput(`printf '%s|%s|%s' "${HEARTH_USER:-}" "${HEARTH_HOME:-}" "${DISALLOWED:-}"`)
	sess.Close()
	cl.Close()
	if err != nil {
		t.Fatalf("exec with valid key failed: %v", err)
	}
	if string(out) != "bob@example.com|/tmp/bob-ws|" {
		t.Fatalf("got env %q, want bob@example.com|/tmp/bob-ws|", string(out))
	}

	// 3) Dynamic authorized_keys reload: emptying the file revokes access immediately.
	if err := os.WriteFile(h.authKeys, []byte("# empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cl, err := h.dialGoSSH(validKey); err == nil {
		cl.Close()
		t.Fatal("revoked key was still accepted after authorized_keys update")
	}
}

func TestBuiltinSSHDSFTPAndSCP(t *testing.T) {
	if _, err := exec.LookPath("sftp"); err != nil {
		t.Skip("sftp client not installed")
	}
	h := startBuiltinTestHarness(t, "", nil, nil)

	srcFile := filepath.Join(h.dir, "upload-src.bin")
	payload := []byte("hearth-builtin-sftp-payload-0123456789\n")
	if err := os.WriteFile(srcFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	remoteFile := filepath.Join(h.dir, "uploaded.bin")
	downloadFile := filepath.Join(h.dir, "downloaded.bin")

	// 1) SFTP batch put + get via OpenSSH sftp client.
	batch := fmt.Sprintf("put %s %s\nget %s %s\n", srcFile, remoteFile, remoteFile, downloadFile)
	sftpArgs := []string{
		"-F", "/dev/null",
		"-i", h.clientKey,
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "UserKnownHostsFile=" + h.knownHosts,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "LogLevel=ERROR",
		"-P", strconv.Itoa(h.port),
		"-b", "-",
		h.user + "@" + h.addr,
	}
	cmd := exec.Command("sftp", sftpArgs...)
	cmd.Stdin = strings.NewReader(batch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sftp put/get failed: %v (out=%q)", err, string(out))
	}
	got, err := os.ReadFile(downloadFile)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("sftp downloaded content = %q (err=%v), want %q", string(got), err, string(payload))
	}

	// 2) Modern scp (-s SFTP mode when supported, or default scp).
	if _, err := exec.LookPath("scp"); err == nil {
		scpRemote := filepath.Join(h.dir, "scp-uploaded.bin")
		scpDownload := filepath.Join(h.dir, "scp-downloaded.bin")
		scpCommon := []string{
			"-F", "/dev/null",
			"-i", h.clientKey,
			"-o", "IdentitiesOnly=yes",
			"-o", "BatchMode=yes",
			"-o", "UserKnownHostsFile=" + h.knownHosts,
			"-o", "StrictHostKeyChecking=yes",
			"-o", "LogLevel=ERROR",
			"-P", strconv.Itoa(h.port),
		}
		if out, err := exec.Command("scp", append(append([]string{}, scpCommon...), srcFile, h.user+"@"+h.addr+":"+scpRemote)...).CombinedOutput(); err != nil {
			t.Fatalf("scp upload failed: %v (out=%q)", err, string(out))
		}
		if out, err := exec.Command("scp", append(append([]string{}, scpCommon...), h.user+"@"+h.addr+":"+scpRemote, scpDownload)...).CombinedOutput(); err != nil {
			t.Fatalf("scp download failed: %v (out=%q)", err, string(out))
		}
		gotSCP, err := os.ReadFile(scpDownload)
		if err != nil || !bytes.Equal(gotSCP, payload) {
			t.Fatalf("scp downloaded content = %q (err=%v), want %q", string(gotSCP), err, string(payload))
		}
	}
}

func TestEnsureSSHDFallbackToBuiltinAndRelayBridge(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed")
	}
	// Build the real hearth binary so EnsureSSHD spawns detached `hearth _sshd`.
	binDir := t.TempDir()
	hearthBin := filepath.Join(binDir, "hearth")
	buildCmd := exec.Command("go", "build", "-o", hearthBin, "../../cmd/hearth")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build hearth binary: %v\n%s", err, string(out))
	}

	// Simulate a Linux container with no /usr/sbin/sshd on PATH or disk.
	origLook := lookSystemSSHD
	origExe := builtinSSHDExe
	lookSystemSSHD = func() (string, bool) { return "", false }
	builtinSSHDExe = func() (string, error) { return hearthBin, nil }
	t.Cleanup(func() {
		lookSystemSSHD = origLook
		builtinSSHDExe = origExe
	})

	en := newEnv(t)
	target := en.machine("container-no-sshd")
	caller := en.machine("laptop")

	// Enable SSH on target (needed on macOS test hosts where default is off),
	// bind loopback address on a free ephemeral port, and keep [ssh] backend = "auto".
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wantPort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	on := true
	ucfg, _ := UserConfig(target.Home)
	ucfg.SSH = &library.SSHConfig{Enabled: &on, Address: "127.0.0.1", Port: wantPort}
	if err := SaveUserConfig(target.Home, ucfg); err != nil {
		t.Fatal(err)
	}

	// Publish caller's device key so target authorizes it.
	if _, err := caller.PublishDeviceKey(); err != nil {
		t.Fatal(err)
	}
	if _, err := target.PublishDeviceKey(); err != nil {
		t.Fatal(err)
	}

	// EnsureSSHD should automatically fall back to built-in `hearth _sshd`.
	st, err := target.EnsureSSHD()
	if err != nil {
		t.Fatalf("EnsureSSHD fallback failed: %v", err)
	}
	t.Cleanup(func() { _ = StopSSHD(target.Home) })

	if !st.Running || !st.Builtin || st.PID <= 0 || st.Port != wantPort {
		t.Fatalf("unexpected SSHStatus after fallback: %+v", st)
	}
	health := target.MachineHealth()
	if health.SSH == nil || !health.SSH.Running || !health.SSH.Builtin || !health.SSH.Answers || !health.SSH.KeyOK {
		t.Fatalf("unexpected SSHHealth after fallback: %+v", health.SSH)
	}

	// Caller discovers target's published endpoint and connects directly using Hearth's key.
	eps, err := caller.SSHEndpoints()
	if err != nil {
		t.Fatal(err)
	}
	if err := caller.WriteKnownHosts(eps); err != nil {
		t.Fatal(err)
	}
	ep, err := caller.FindSSHEndpoint("container-no-sshd")
	if err != nil {
		t.Fatalf("FindSSHEndpoint: %v", err)
	}
	sshOut, err := exec.Command("ssh",
		"-F", "/dev/null",
		"-i", SSHKeyPath(caller.Home),
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "UserKnownHostsFile="+SSHKnownHosts(caller.Home),
		"-o", "StrictHostKeyChecking=yes",
		"-o", "LogLevel=ERROR",
		"-p", strconv.Itoa(ep.Port),
		"-T", ep.User+"@"+ep.Address,
		"echo direct-fallback-ok",
	).CombinedOutput()
	if err != nil || strings.TrimSpace(string(sshOut)) != "direct-fallback-ok" {
		t.Fatalf("direct SSH to built-in fallback failed: %v (out=%q)", err, string(sshOut))
	}

	// Also verify inbound SSH through Hearth's relay agent -> built-in `_sshd`.
	relayCtx, relayCancel := context.WithCancel(context.Background())
	defer relayCancel()
	go target.RunRelayAgent(relayCtx, nil, func(string, ...any) {})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ids, err := caller.RelayDevices(); err == nil && len(ids) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	rconn, err := caller.DialRelay(context.Background(), target.Cfg.DeviceID)
	if err != nil {
		t.Fatalf("DialRelay: %v", err)
	}
	defer rconn.Close()

	kb, err := os.ReadFile(SSHKeyPath(caller.Home))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(kb)
	if err != nil {
		t.Fatal(err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(rconn, net.JoinHostPort(ep.Address, strconv.Itoa(ep.Port)), &ssh.ClientConfig{
		User:            ep.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("SSH over relay to built-in fallback failed: %v", err)
	}
	cl := ssh.NewClient(cc, chans, reqs)
	defer cl.Close()
	sess, err := cl.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	relayedOut, err := sess.CombinedOutput("echo relayed-fallback-ok")
	sess.Close()
	if err != nil || strings.TrimSpace(string(relayedOut)) != "relayed-fallback-ok" {
		t.Fatalf("relayed exec failed: %v (out=%q)", err, string(relayedOut))
	}

	// Also verify permissive $HOME (e.g., 0777 /root in a container) falls back
	// to a 0600 authorized_keys inside 0700 $HEARTH_HOME/ssh when using built-in sshd.
	permHome := t.TempDir()
	if err := os.Chmod(permHome, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", permHome)
	stPerm, err := target.EnsureSSHD()
	if err != nil {
		t.Fatalf("EnsureSSHD with permissive HOME failed: %v", err)
	}
	if !stPerm.Running || !stPerm.Builtin || stPerm.Keys == 0 {
		t.Fatalf("unexpected SSHStatus with permissive HOME: %+v", stPerm)
	}
	if err := StopSSHD(target.Home); err != nil {
		t.Fatalf("StopSSHD after permissive HOME: %v", err)
	}
	for i := 0; i < 30 && listening("127.0.0.1", wantPort); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if listening("127.0.0.1", wantPort) {
		t.Fatalf("built-in sshd still listening on %d after StopSSHD", wantPort)
	}
}

func TestParseOpenSSHExpiryTime(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		raw   string
		valid bool
	}{
		{"20270101Z", true},
		{"20261225120001Z", true},
		{"20261225120000Z", false}, // expired at exact boundary
		{"20200101", false},
		{"not-a-date", false},
	}
	for _, tc := range cases {
		_, ok := evaluateAuthorizedKeyOptions([]string{`expiry-time="` + tc.raw + `"`}, nil, now)
		if ok != tc.valid {
			t.Errorf("expiry-time %q: got valid=%v, want %v", tc.raw, ok, tc.valid)
		}
	}
}
