package client

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	defaultBuiltinMaxConns    = 64
	defaultBuiltinAuthTimeout = 30 * time.Second
)

// BuiltinSSHDConfig configures Hearth's embedded pure-Go SSH server fallback.
type BuiltinSSHDConfig struct {
	ListenAddrs    []string      // host:port endpoints to bind
	HostKeyPath    string        // OpenSSH private key path (ed25519)
	AuthorizedKeys string        // authorized_keys file (re-read per auth attempt)
	AllowedUser    string        // only accept this username (default: current user)
	SetEnv         []string      // fixed KEY=VAL overrides applied to every session
	PermitUserEnv  []string      // allowed env key names from authorized_keys environment="K=V"
	PIDFile        string        // optional pid file written while running
	ServerVersion  string        // SSH banner version suffix (default: HearthSSH_<Version>)
	MaxConns       int           // concurrent connection cap (default: 64)
	AuthTimeout    time.Duration // pre-auth handshake timeout (default: 30s)
	Logf           func(string, ...any)
	Now            func() time.Time // optional clock override for tests
}

var builtinEnvKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// RunBuiltinSSHD starts the pure-Go SSH server on cfg.ListenAddrs and serves
// until ctx is cancelled.
func RunBuiltinSSHD(ctx context.Context, cfg BuiltinSSHDConfig) error {
	if len(cfg.ListenAddrs) == 0 {
		return errors.New("builtin sshd: at least one listen address is required")
	}
	if cfg.HostKeyPath == "" {
		return errors.New("builtin sshd: host key path is required")
	}
	if cfg.AuthorizedKeys == "" {
		return errors.New("builtin sshd: authorized_keys path is required")
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = defaultBuiltinMaxConns
	}
	if cfg.AuthTimeout <= 0 {
		cfg.AuthTimeout = defaultBuiltinAuthTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.AllowedUser == "" {
		if u, err := user.Current(); err == nil && u.Username != "" {
			cfg.AllowedUser = u.Username
		}
	}

	signer, err := loadBuiltinHostKey(cfg.HostKeyPath)
	if err != nil {
		return err
	}

	listeners := make([]net.Listener, 0, len(cfg.ListenAddrs))
	closeAll := func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}
	for _, addr := range cfg.ListenAddrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			closeAll()
			return fmt.Errorf("builtin sshd listen %s: %w", addr, err)
		}
		listeners = append(listeners, ln)
	}
	defer closeAll()

	if cfg.PIDFile != "" {
		_ = os.MkdirAll(filepath.Dir(cfg.PIDFile), 0o700)
		_ = writeFileAtomic(cfg.PIDFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
		defer os.Remove(cfg.PIDFile)
	}

	srv := &builtinSSHD{
		cfg:           cfg,
		signer:        signer,
		permitUserEnv: toStringSet(cfg.PermitUserEnv),
		setEnv:        parseEnvAssignments(cfg.SetEnv),
		sem:           make(chan struct{}, cfg.MaxConns),
	}

	go func() {
		<-ctx.Done()
		closeAll()
	}()

	var wg sync.WaitGroup
	for _, ln := range listeners {
		wg.Add(1)
		go func(l net.Listener) {
			defer wg.Done()
			srv.acceptLoop(ctx, l)
		}(ln)
	}
	wg.Wait()
	return nil
}

type builtinSSHD struct {
	cfg           BuiltinSSHDConfig
	signer        ssh.Signer
	permitUserEnv map[string]bool
	setEnv        map[string]string
	sem           chan struct{}
}

func loadBuiltinHostKey(path string) (ssh.Signer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read host key %s: %w", path, err)
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		return nil, fmt.Errorf("parse host key %s: %w", path, err)
	}
	return signer, nil
}

func sanitizeBannerVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		v = Version
	}
	if v == "" {
		v = "dev"
	}
	if strings.HasPrefix(v, "SSH-2.0-") {
		v = strings.TrimPrefix(v, "SSH-2.0-")
	} else {
		v = "HearthSSH_" + v
	}
	var b strings.Builder
	for _, r := range v {
		if r > 0x20 && r < 0x7f {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return "SSH-2.0-" + b.String()
}

func (s *builtinSSHD) serverConfig() *ssh.ServerConfig {
	sc := &ssh.ServerConfig{
		NoClientAuth:      false,
		ServerVersion:     sanitizeBannerVersion(s.cfg.ServerVersion),
		PublicKeyCallback: s.authPublicKey,
	}
	sc.AddHostKey(s.signer)
	return sc
}

func (s *builtinSSHD) authPublicKey(conn ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
	if s.cfg.AllowedUser != "" && conn.User() != s.cfg.AllowedUser {
		return nil, fmt.Errorf("user %q not allowed", conn.User())
	}
	data, err := os.ReadFile(s.cfg.AuthorizedKeys)
	if err != nil {
		return nil, errors.New("authorized_keys unavailable")
	}
	wantBlob := pub.Marshal()
	now := s.cfg.Now()

	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pk, _, opts, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			continue
		}
		if subtle.ConstantTimeCompare(pk.Marshal(), wantBlob) != 1 {
			continue
		}
		exts, ok := evaluateAuthorizedKeyOptions(opts, s.permitUserEnv, now)
		if !ok {
			continue
		}
		return &ssh.Permissions{Extensions: exts}, nil
	}
	return nil, errors.New("public key not authorized")
}

// evaluateAuthorizedKeyOptions enforces expiry-time and extracts permitted
// environment="K=V" options from an authorized_keys entry.
func evaluateAuthorizedKeyOptions(opts []string, permitEnv map[string]bool, now time.Time) (map[string]string, bool) {
	exts := map[string]string{}
	for _, opt := range opts {
		opt = strings.TrimSpace(opt)
		lower := strings.ToLower(opt)
		switch {
		case strings.HasPrefix(lower, "expiry-time="):
			rawVal := strings.TrimSpace(opt[len("expiry-time="):])
			val := unquoteAuthorizedKeyOption(rawVal)
			exp, err := parseOpenSSHExpiryTime(val)
			if err != nil || !now.Before(exp) {
				return nil, false
			}
		case strings.HasPrefix(lower, "environment="):
			rawVal := strings.TrimSpace(opt[len("environment="):])
			kv := unquoteAuthorizedKeyOption(rawVal)
			k, v, ok := strings.Cut(kv, "=")
			if ok && builtinEnvKeyRE.MatchString(k) && permitEnv[k] {
				exts["env:"+k] = v
			}
		}
	}
	return exts, true
}

func unquoteAuthorizedKeyOption(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
	}
	return v
}

// parseOpenSSHExpiryTime parses OpenSSH authorized_keys expiry-time timestamps:
// YYYYMMDD, YYYYMMDDHHMM, YYYYMMDDHHMMSS, with optional trailing "Z" (UTC).
func parseOpenSSHExpiryTime(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	loc := time.Local
	if strings.HasSuffix(v, "Z") || strings.HasSuffix(v, "z") {
		loc = time.UTC
		v = v[:len(v)-1]
	}
	switch len(v) {
	case 8:
		return time.ParseInLocation("20060102", v, loc)
	case 12:
		return time.ParseInLocation("200601021504", v, loc)
	case 14:
		return time.ParseInLocation("20060102150405", v, loc)
	default:
		return time.Time{}, fmt.Errorf("invalid expiry-time %q", v)
	}
}

func (s *builtinSSHD) acceptLoop(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case s.sem <- struct{}{}:
			go func(c net.Conn) {
				defer func() { <-s.sem }()
				s.handleConn(ctx, c)
			}(conn)
		default:
			_ = conn.Close()
		}
	}
}

type builtinConnState struct {
	sconn *ssh.ServerConn
	srv   *builtinSSHD

	mu             sync.Mutex
	noMoreSessions bool
	forwards       map[string]net.Listener
	done           chan struct{}
}

func (s *builtinSSHD) handleConn(ctx context.Context, raw net.Conn) {
	defer raw.Close()

	_ = raw.SetDeadline(time.Now().Add(s.cfg.AuthTimeout))
	sconn, chans, reqs, err := ssh.NewServerConn(raw, s.serverConfig())
	if err != nil {
		return
	}
	_ = raw.SetDeadline(time.Time{})

	cs := &builtinConnState{
		sconn:    sconn,
		srv:      s,
		forwards: map[string]net.Listener{},
		done:     make(chan struct{}),
	}
	defer func() {
		cs.closeAllForwards()
		_ = sconn.Close()
	}()

	go func() {
		defer close(cs.done)
		select {
		case <-ctx.Done():
			_ = sconn.Close()
		case <-waitServerConn(sconn):
		}
	}()

	go cs.handleGlobalRequests(reqs)

	var chanWG sync.WaitGroup
	for newChan := range chans {
		chanWG.Add(1)
		go func(nc ssh.NewChannel) {
			defer chanWG.Done()
			cs.handleChannel(nc)
		}(newChan)
	}
	chanWG.Wait()
}

func waitServerConn(sconn *ssh.ServerConn) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		_ = sconn.Wait()
		close(ch)
	}()
	return ch
}

func (cs *builtinConnState) closeAllForwards() {
	cs.mu.Lock()
	for k, ln := range cs.forwards {
		_ = ln.Close()
		delete(cs.forwards, k)
	}
	cs.mu.Unlock()
}

func (cs *builtinConnState) handleGlobalRequests(reqs <-chan *ssh.Request) {
	for req := range reqs {
		switch req.Type {
		case "keepalive@openssh.com":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "no-more-sessions@openssh.com":
			cs.mu.Lock()
			cs.noMoreSessions = true
			cs.mu.Unlock()
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "tcpip-forward":
			cs.handleTCPIPForward(req)
		case "cancel-tcpip-forward":
			cs.handleCancelTCPIPForward(req)
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

type tcpipForwardReq struct {
	BindAddr string
	BindPort uint32
}

type forwardedTCPIPPayload struct {
	ConnectedAddr string
	ConnectedPort uint32
	OriginAddr    string
	OriginPort    uint32
}

func normalizeForwardBindAddr(addr string) string {
	switch strings.TrimSpace(addr) {
	case "", "localhost":
		return "127.0.0.1"
	default:
		return addr
	}
}

func (cs *builtinConnState) handleTCPIPForward(req *ssh.Request) {
	var p tcpipForwardReq
	if err := ssh.Unmarshal(req.Payload, &p); err != nil {
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		return
	}
	listenHost := normalizeForwardBindAddr(p.BindAddr)
	ln, err := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(int(p.BindPort))))
	if err != nil {
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		return
	}
	boundPort := uint32(ln.Addr().(*net.TCPAddr).Port)
	key := net.JoinHostPort(p.BindAddr, strconv.Itoa(int(boundPort)))

	cs.mu.Lock()
	if old, exists := cs.forwards[key]; exists {
		_ = old.Close()
	}
	cs.forwards[key] = ln
	cs.mu.Unlock()

	if req.WantReply {
		if p.BindPort == 0 {
			var reply [4]byte
			binary.BigEndian.PutUint32(reply[:], boundPort)
			_ = req.Reply(true, reply[:])
		} else {
			_ = req.Reply(true, nil)
		}
	}

	go func(bindAddr string, port uint32, l net.Listener) {
		defer func() {
			_ = l.Close()
			cs.mu.Lock()
			if cs.forwards[key] == l {
				delete(cs.forwards, key)
			}
			cs.mu.Unlock()
		}()
		for {
			tc, err := l.Accept()
			if err != nil {
				return
			}
			go cs.forwardAcceptedTCP(tc, bindAddr, port)
		}
	}(p.BindAddr, boundPort, ln)
}

func (cs *builtinConnState) handleCancelTCPIPForward(req *ssh.Request) {
	var p tcpipForwardReq
	if err := ssh.Unmarshal(req.Payload, &p); err != nil {
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		return
	}
	key := net.JoinHostPort(p.BindAddr, strconv.Itoa(int(p.BindPort)))
	cs.mu.Lock()
	ln, ok := cs.forwards[key]
	if ok {
		delete(cs.forwards, key)
	}
	cs.mu.Unlock()
	if ok {
		_ = ln.Close()
	}
	if req.WantReply {
		_ = req.Reply(ok, nil)
	}
}

func (cs *builtinConnState) forwardAcceptedTCP(tc net.Conn, connectedAddr string, connectedPort uint32) {
	defer tc.Close()
	origHost, origPort := splitHostPortUint32(tc.RemoteAddr())
	payload := ssh.Marshal(forwardedTCPIPPayload{
		ConnectedAddr: connectedAddr,
		ConnectedPort: connectedPort,
		OriginAddr:    origHost,
		OriginPort:    origPort,
	})
	ch, reqs, err := cs.sconn.OpenChannel("forwarded-tcpip", payload)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	bridgeHalfClose(ch, tc)
}

func (cs *builtinConnState) handleChannel(newChan ssh.NewChannel) {
	switch newChan.ChannelType() {
	case "direct-tcpip":
		cs.handleDirectTCPIP(newChan)
	case "session":
		cs.mu.Lock()
		blocked := cs.noMoreSessions
		cs.mu.Unlock()
		if blocked {
			_ = newChan.Reject(ssh.Prohibited, "no more sessions")
			return
		}
		cs.handleSession(newChan)
	default:
		_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel type")
	}
}

type directTCPIPReq struct {
	DestAddr string
	DestPort uint32
	OrigAddr string
	OrigPort uint32
}

func (cs *builtinConnState) handleDirectTCPIP(newChan ssh.NewChannel) {
	var p directTCPIPReq
	if err := ssh.Unmarshal(reqExtraData(newChan), &p); err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, "bad direct-tcpip payload")
		return
	}
	target := net.JoinHostPort(p.DestAddr, strconv.Itoa(int(p.DestPort)))
	tc, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newChan.Accept()
	if err != nil {
		_ = tc.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	bridgeHalfClose(ch, tc)
}

func reqExtraData(nc ssh.NewChannel) []byte { return nc.ExtraData() }

func bridgeHalfClose(ch ssh.Channel, tc net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(tc, ch)
		if cw, ok := tc.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(ch, tc)
		_ = ch.CloseWrite()
	}()
	wg.Wait()
	_ = ch.Close()
	_ = tc.Close()
}

type envReq struct {
	Name  string
	Value string
}

type ptyReq struct {
	Term   string
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
	Modes  string
}

type windowChangeReq struct {
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
}

type execReq struct {
	Command string
}

type signalReq struct {
	Signal string
}

type subsystemReq struct {
	Subsystem string
}

type exitStatusMsg struct {
	Status uint32
}

type exitSignalMsg struct {
	Signal     string
	CoreDumped bool
	Error      string
	Lang       string
}

func (cs *builtinConnState) handleSession(newChan ssh.NewChannel) {
	ch, reqs, err := newChan.Accept()
	if err != nil {
		return
	}

	var (
		mu           sync.Mutex
		started      bool
		wantPTY      bool
		ptyTerm      string
		ptyWin       = pty.Winsize{Rows: 24, Cols: 80}
		ptmx         *os.File
		clientEnv    = map[string]string{}
		agentSock    string
		agentCleanup func()
		activeCmd    *exec.Cmd
		activePGID   int
	)

	cleanupAgent := func() {
		mu.Lock()
		fn := agentCleanup
		agentCleanup = nil
		mu.Unlock()
		if fn != nil {
			fn()
		}
	}

	var sessionWG sync.WaitGroup
	defer func() {
		sessionWG.Wait()
		cleanupAgent()
		_ = ch.Close()
	}()

	for req := range reqs {
		switch req.Type {
		case "env":
			var p envReq
			ok := false
			if ssh.Unmarshal(req.Payload, &p) == nil && isAcceptedClientEnv(p.Name, cs.srv.permitUserEnv) {
				mu.Lock()
				clientEnv[p.Name] = p.Value
				mu.Unlock()
				ok = true
			}
			if req.WantReply {
				_ = req.Reply(ok, nil)
			}

		case "pty-req":
			var p ptyReq
			if err := ssh.Unmarshal(req.Payload, &p); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			mu.Lock()
			wantPTY = true
			ptyTerm = p.Term
			ptyWin = clampWinsize(p.Rows, p.Cols, p.Width, p.Height)
			mu.Unlock()
			if req.WantReply {
				_ = req.Reply(true, nil)
			}

		case "window-change":
			var p windowChangeReq
			if err := ssh.Unmarshal(req.Payload, &p); err == nil {
				ws := clampWinsize(p.Rows, p.Cols, p.Width, p.Height)
				mu.Lock()
				ptyWin = ws
				if ptmx != nil {
					_ = pty.Setsize(ptmx, &ws)
				}
				mu.Unlock()
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "auth-agent-req@openssh.com":
			mu.Lock()
			already := agentSock != ""
			mu.Unlock()
			if already {
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				continue
			}
			sock, clean, err := cs.startAgentForwardListener()
			if err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			mu.Lock()
			agentSock = sock
			agentCleanup = clean
			mu.Unlock()
			if req.WantReply {
				_ = req.Reply(true, nil)
			}

		case "exec":
			var p execReq
			if err := ssh.Unmarshal(req.Payload, &p); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			mu.Lock()
			if started {
				mu.Unlock()
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			usePTY := wantPTY
			termName := ptyTerm
			ws := ptyWin
			sock := agentSock
			envCopy := cloneStringMap(clientEnv)
			mu.Unlock()

			shellPath := resolveUserShell(cs.srv.cfg.AllowedUser)
			cmd := exec.Command(shellPath, "-c", p.Command)
			cs.startCommandSession(req, ch, cmd, usePTY, termName, ws, sock, envCopy, &mu, &ptmx, &activeCmd, &activePGID, &sessionWG, cleanupAgent)

		case "shell":
			mu.Lock()
			if started {
				mu.Unlock()
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			usePTY := wantPTY
			termName := ptyTerm
			ws := ptyWin
			sock := agentSock
			envCopy := cloneStringMap(clientEnv)
			mu.Unlock()

			shellPath := resolveUserShell(cs.srv.cfg.AllowedUser)
			cmd := exec.Command(shellPath)
			cmd.Args = []string{"-" + filepath.Base(shellPath)}
			cs.startCommandSession(req, ch, cmd, usePTY, termName, ws, sock, envCopy, &mu, &ptmx, &activeCmd, &activePGID, &sessionWG, cleanupAgent)

		case "signal":
			var p signalReq
			ok := false
			if ssh.Unmarshal(req.Payload, &p) == nil {
				if sig, valid := parseSSHSignal(p.Signal); valid {
					mu.Lock()
					c := activeCmd
					pgid := activePGID
					mu.Unlock()
					if pgid > 0 {
						_ = syscall.Kill(-pgid, sig)
						ok = true
					} else if c != nil && c.Process != nil {
						_ = c.Process.Signal(sig)
						ok = true
					}
				}
			}
			if req.WantReply {
				_ = req.Reply(ok, nil)
			}

		case "subsystem":
			var p subsystemReq
			if err := ssh.Unmarshal(req.Payload, &p); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			if p.Subsystem != "sftp" {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			mu.Lock()
			if started {
				mu.Unlock()
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			mu.Unlock()

			homeDir := resolveUserHome(cs.srv.cfg.AllowedUser)
			var opts []sftp.ServerOption
			if homeDir != "" {
				opts = append(opts, sftp.WithServerWorkingDirectory(homeDir))
			}
			// Wrap ch so sftpSrv.Close() releases OS file handles without
			// closing the SSH channel before we send exit-status (OpenSSH scp
			// fails if the sftp subsystem closes without an exit-status).
			sftpSrv, err := sftp.NewServer(nopCloserRWC{ch}, opts...)
			if err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				_ = ch.Close()
				return
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			sessionWG.Add(1)
			go func() {
				defer sessionWG.Done()
				defer cleanupAgent()
				defer ch.Close()
				err := sftpSrv.Serve()
				_ = sftpSrv.Close()
				code := uint32(0)
				if err != nil && !errors.Is(err, io.EOF) {
					code = 1
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: code}))
			}()

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (cs *builtinConnState) startCommandSession(
	req *ssh.Request,
	ch ssh.Channel,
	cmd *exec.Cmd,
	usePTY bool,
	termName string,
	ws pty.Winsize,
	agentSock string,
	clientEnv map[string]string,
	mu *sync.Mutex,
	ptmxRef **os.File,
	activeCmdRef **exec.Cmd,
	activePGIDRef *int,
	sessionWG *sync.WaitGroup,
	cleanupAgent func(),
) {
	homeDir := resolveUserHome(cs.srv.cfg.AllowedUser)
	if homeDir != "" {
		cmd.Dir = homeDir
	}

	if usePTY {
		ptmx, tty, err := pty.Open()
		if err != nil {
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
			_ = ch.Close()
			return
		}
		_ = pty.Setsize(ptmx, &ws)
		cmd.Env = cs.buildSessionEnv(homeDir, cmd.Path, termName, tty.Name(), agentSock, clientEnv)
		cmd.Stdin = tty
		cmd.Stdout = tty
		cmd.Stderr = tty
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		}
		if err := cmd.Start(); err != nil {
			_ = tty.Close()
			_ = ptmx.Close()
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
			_ = ch.Close()
			return
		}
		_ = tty.Close()

		mu.Lock()
		*ptmxRef = ptmx
		*activeCmdRef = cmd
		*activePGIDRef = cmd.Process.Pid
		mu.Unlock()

		if req.WantReply {
			_ = req.Reply(true, nil)
		}

		sessionWG.Add(1)
		go func() {
			defer sessionWG.Done()
			defer cleanupAgent()
			defer ch.Close()

			// Copy PTY output to SSH channel; on Linux reading ptmx after slave close returns EIO.
			outDone := make(chan struct{})
			go func() {
				defer close(outDone)
				buf := make([]byte, 32*1024)
				for {
					n, rerr := ptmx.Read(buf)
					if n > 0 {
						if _, werr := ch.Write(buf[:n]); werr != nil {
							return
						}
					}
					if rerr != nil {
						return
					}
				}
			}()

			// Copy SSH channel input to PTY master.
			go func() {
				_, _ = io.Copy(ptmx, ch)
			}()

			// Wait for child exit, or hang up the PTY foreground process group if the SSH connection drops.
			waitDone := make(chan error, 1)
			go func() {
				waitDone <- cmd.Wait()
			}()

			closePTMX := func() {
				mu.Lock()
				f := *ptmxRef
				*ptmxRef = nil
				if f != nil {
					_ = f.Close()
				}
				mu.Unlock()
			}

			var waitErr error
			select {
			case waitErr = <-waitDone:
			case <-cs.done:
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
				closePTMX()
				waitErr = <-waitDone
			}

			mu.Lock()
			*activeCmdRef = nil
			*activePGIDRef = 0
			mu.Unlock()

			// Allow trailing PTY output buffered in kernel to flush before closing ptmx.
			select {
			case <-outDone:
			case <-time.After(200 * time.Millisecond):
				closePTMX()
				<-outDone
			}
			closePTMX()

			sendExitStatus(ch, waitErr)
		}()
		return
	}

	// Non-PTY mode: separate stdout/stderr pipes, propagate stdin EOF, and
	// never kill detached setsid grandchildren on exit (required by `hearth ssh job`).
	cmd.Env = cs.buildSessionEnv(homeDir, cmd.Path, "", "", agentSock, clientEnv)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		_ = ch.Close()
		return
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		_ = ch.Close()
		return
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		_ = ch.Close()
		return
	}

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
		_ = ch.Close()
		return
	}

	mu.Lock()
	*activeCmdRef = cmd
	mu.Unlock()

	if req.WantReply {
		_ = req.Reply(true, nil)
	}

	sessionWG.Add(1)
	go func() {
		defer sessionWG.Done()
		defer cleanupAgent()
		defer ch.Close()

		go func() {
			_, _ = io.Copy(stdinPipe, ch)
			_ = stdinPipe.Close()
		}()

		var outWG sync.WaitGroup
		outWG.Add(2)
		go func() {
			defer outWG.Done()
			_, _ = io.Copy(ch, stdoutPipe)
		}()
		go func() {
			defer outWG.Done()
			_, _ = io.Copy(ch.Stderr(), stderrPipe)
		}()

		// os/exec requires draining stdout/stderr pipes before calling cmd.Wait.
		outWG.Wait()
		waitErr := cmd.Wait()
		mu.Lock()
		*activeCmdRef = nil
		mu.Unlock()
		sendExitStatus(ch, waitErr)
	}()
}

func sendExitStatus(ch ssh.Channel, waitErr error) {
	if waitErr == nil {
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: 0}))
		return
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				if name := signalToSSHName(ws.Signal()); name != "" {
					_, _ = ch.SendRequest("exit-signal", false, ssh.Marshal(exitSignalMsg{
						Signal:     name,
						CoreDumped: ws.CoreDump(),
					}))
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: uint32(128 + int(ws.Signal()))}))
				return
			}
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: uint32(ws.ExitStatus())}))
			return
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: uint32(ee.ExitCode())}))
		return
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: 1}))
}

func (cs *builtinConnState) startAgentForwardListener() (string, func(), error) {
	dir, err := os.MkdirTemp("", "hearth-agent-*")
	if err != nil {
		return "", nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	sock := filepath.Join(dir, "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
		return "", nil, err
	}

	go func() {
		for {
			uc, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				ach, areqs, err := cs.sconn.OpenChannel("auth-agent@openssh.com", nil)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(areqs)
				bridgeHalfClose(ach, c)
			}(uc)
		}
	}()

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = ln.Close()
			_ = os.RemoveAll(dir)
		})
	}
	return sock, cleanup, nil
}

func (cs *builtinConnState) buildSessionEnv(homeDir, shellPath, termName, ttyName, agentSock string, clientEnv map[string]string) []string {
	strip := map[string]bool{
		"HEARTH_DAEMON":                 true,
		"HEARTH_HOME":                   true,
		"HEARTH_NO_WORKSPACE_DISCOVERY": true,
		"HEARTH_WORKSPACE":              true,
		"HEARTH_WORKSPACE_FROM_PROFILE": true,
		"HEARTH_USER":                   true,
		"SSH_AUTH_SOCK":                 true,
		"SSH_CLIENT":                    true,
		"SSH_CONNECTION":                true,
		"SSH_TTY":                       true,
	}

	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strip[k] {
			continue
		}
		env[k] = v
	}

	if strings.TrimSpace(env["PATH"]) == "" {
		env["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	if homeDir != "" {
		env["HOME"] = homeDir
	}
	if cs.srv.cfg.AllowedUser != "" {
		env["USER"] = cs.srv.cfg.AllowedUser
		env["LOGNAME"] = cs.srv.cfg.AllowedUser
	}
	if shellPath != "" {
		env["SHELL"] = shellPath
	}

	remoteIP, remotePort := splitHostPortUint32(cs.sconn.RemoteAddr())
	localIP, localPort := splitHostPortUint32(cs.sconn.LocalAddr())
	if remoteIP != "" {
		env["SSH_CLIENT"] = fmt.Sprintf("%s %d %d", remoteIP, remotePort, localPort)
		env["SSH_CONNECTION"] = fmt.Sprintf("%s %d %s %d", remoteIP, remotePort, localIP, localPort)
	}
	if ttyName != "" {
		env["SSH_TTY"] = ttyName
	}
	if agentSock != "" {
		env["SSH_AUTH_SOCK"] = agentSock
	}

	// Apply safe client-sent env requests (LANG, LC_*, COLORTERM, TERM).
	for k, v := range clientEnv {
		env[k] = v
	}
	if termName != "" {
		env["TERM"] = termName
	} else if ttyName != "" && env["TERM"] == "" {
		env["TERM"] = "xterm-256color"
	}

	// Apply server-configured SetEnv (e.g. shared workspace HEARTH_USER / HEARTH_HOME).
	for k, v := range cs.srv.setEnv {
		env[k] = v
	}

	// Apply per-key authorized_keys environment="..." options (highest precedence).
	if cs.sconn.Permissions != nil {
		for k, v := range cs.sconn.Permissions.Extensions {
			if name, ok := strings.CutPrefix(k, "env:"); ok {
				env[name] = v
			}
		}
	}

	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func isAcceptedClientEnv(name string, permitUserEnv map[string]bool) bool {
	if !builtinEnvKeyRE.MatchString(name) {
		return false
	}
	if name == "TERM" || name == "LANG" || name == "COLORTERM" || strings.HasPrefix(name, "LC_") {
		return true
	}
	return permitUserEnv[name]
}

func resolveUserHome(username string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	if username != "" {
		if u, err := user.Lookup(username); err == nil && u.HomeDir != "" {
			return u.HomeDir
		}
	}
	return "/"
}

func resolveUserShell(username string) string {
	if username != "" {
		if sh := passwdShell(username); sh != "" {
			if _, err := os.Stat(sh); err == nil {
				return sh
			}
		}
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	for _, cand := range []string{"/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return "/bin/sh"
}

func passwdShell(username string) string {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) >= 7 && parts[0] == username {
			sh := strings.TrimSpace(parts[6])
			if sh != "" && !strings.HasSuffix(sh, "/nologin") && !strings.HasSuffix(sh, "/false") {
				return sh
			}
			return ""
		}
	}
	return ""
}

func clampWinsize(rows, cols, width, height uint32) pty.Winsize {
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	if rows > 65535 {
		rows = 65535
	}
	if cols > 65535 {
		cols = 65535
	}
	if width > 65535 {
		width = 65535
	}
	if height > 65535 {
		height = 65535
	}
	return pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
		X:    uint16(width),
		Y:    uint16(height),
	}
}

func splitHostPortUint32(addr net.Addr) (string, uint32) {
	if addr == nil {
		return "", 0
	}
	h, pStr, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String(), 0
	}
	p, _ := strconv.Atoi(pStr)
	if p < 0 {
		p = 0
	}
	return h, uint32(p)
}

func parseSSHSignal(name string) (syscall.Signal, bool) {
	switch strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(name), "SIG")) {
	case "ABRT":
		return syscall.SIGABRT, true
	case "ALRM":
		return syscall.SIGALRM, true
	case "FPE":
		return syscall.SIGFPE, true
	case "HUP":
		return syscall.SIGHUP, true
	case "ILL":
		return syscall.SIGILL, true
	case "INT":
		return syscall.SIGINT, true
	case "KILL":
		return syscall.SIGKILL, true
	case "PIPE":
		return syscall.SIGPIPE, true
	case "QUIT":
		return syscall.SIGQUIT, true
	case "SEGV":
		return syscall.SIGSEGV, true
	case "TERM":
		return syscall.SIGTERM, true
	case "USR1":
		return syscall.SIGUSR1, true
	case "USR2":
		return syscall.SIGUSR2, true
	default:
		return 0, false
	}
}

func signalToSSHName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGABRT:
		return "ABRT"
	case syscall.SIGALRM:
		return "ALRM"
	case syscall.SIGFPE:
		return "FPE"
	case syscall.SIGHUP:
		return "HUP"
	case syscall.SIGILL:
		return "ILL"
	case syscall.SIGINT:
		return "INT"
	case syscall.SIGKILL:
		return "KILL"
	case syscall.SIGPIPE:
		return "PIPE"
	case syscall.SIGQUIT:
		return "QUIT"
	case syscall.SIGSEGV:
		return "SEGV"
	case syscall.SIGTERM:
		return "TERM"
	case syscall.SIGUSR1:
		return "USR1"
	case syscall.SIGUSR2:
		return "USR2"
	default:
		return ""
	}
}

func toStringSet(items []string) map[string]bool {
	out := map[string]bool{}
	for _, raw := range items {
		for _, part := range strings.Split(raw, ",") {
			if k := strings.TrimSpace(part); k != "" {
				out[k] = true
			}
		}
	}
	return out
}

func parseEnvAssignments(items []string) map[string]string {
	out := map[string]string{}
	for _, raw := range items {
		for _, tok := range strings.Fields(raw) {
			if k, v, ok := strings.Cut(tok, "="); ok && builtinEnvKeyRE.MatchString(k) {
				out[k] = v
			}
		}
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

type nopCloserRWC struct {
	io.ReadWriter
}

func (nopCloserRWC) Close() error { return nil }
