// Command hearth provides a centralized multi-agent skills library and
// multi-machine remote control with end-to-end encryption. See README.md.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hearth-project/hearth-cli/internal/client"
)

func main() {
	takeUpdateAck()
	if len(os.Args) >= 7 && os.Args[1] == "_observe-daemon-update" {
		if err := observeDaemonUpdate(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "_sshd" {
		client.Version = version
		if err := runSSHDBuiltinCmd(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	client.Version = version
	if err := rootCommand().Execute(); err != nil {
		var ec *exitCodeError
		if errors.As(err, &ec) {
			if ec.err != nil {
				fmt.Fprintln(os.Stderr, ec.err)
			}
			os.Exit(ec.code)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "hearth",
		Short: "Hearth: centralized skills, multi-machine remote control, credentials and setup (end-to-end encrypted)",
		Long: "Hearth: centralized skills (Codex / Claude Code / AGY), multi-machine SSH/exec/jobs/cp, credentials and setup (end-to-end encrypted)\n\n" +
			"  new machine:  hearth setup          everyday:  hearth status · hearth ssh · hearth exec · hearth cp\n" +
			"  or just ask any coding agent (Codex / Claude / AGY) using the Hearth MCP server",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version,
	}
	var workspace string
	root.PersistentFlags().StringVar(&workspace, "workspace", "", "your working directory (state goes to <dir>/.hearth; default: found from the current directory)")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if isWorkerLifecycleCmd(cmd) {
			return nil
		}
		chosen := os.Getenv("HEARTH_HOME") != "" || os.Getenv("HEARTH_USER") != ""
		if workspace != "" {
			home := client.WorkspaceHomeHere(workspace)
			if client.WorkspaceOf(home) == "" && cmd.Name() != "uninstall" {
				var err error
				if home, err = client.InitWorkspace(workspace); err != nil {
					return err
				}
			}
			os.Setenv("HEARTH_HOME", home)
		} else if cmd.Name() == "daemon" && os.Getenv("HEARTH_HOME") == "" {
			// Background `hearth daemon` without explicit --workspace or HEARTH_HOME
			// defaults cleanly to ~/.hearth and never walks an inherited cwd.
			os.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "1")
			os.Setenv("HEARTH_HOME", client.DefaultHome())
		}
		if cmd.Name() != "server" && (cmd.Parent() == nil || cmd.Parent().Name() != "server") {
			isAuthMutation := (cmd.Parent() == nil || cmd.Parent() == root) &&
				(cmd.Name() == "setup" || cmd.Name() == "login" || cmd.Name() == "register" || cmd.Name() == "init")
			home := client.ActivateWithFallback(!isAuthMutation)
			if !chosen && cmd.Name() != "setup" {
				warnSharedWorkspace(home)
			}
		}
		return nil
	}
	root.AddCommand(initCmd(), serverCmd(), registerCmd(), loginCmd(), logoutCmd(), statusCmd(),
		whoamiCmd(),
		uninstallCmd(), daemonCmd(), appCmd(), cpCmd(), xferCmd(), transferCmd(), deviceCmd(), setupCmd(), libCmd(), mcpCmd(), secretCmd(), passwdCmd(), recoverCmd(),
		mcpConfigCmd(), agentsCmd(),
		teamCmd(), sourceCmd(), findCmd(), linkCmd(), unlinkCmd(), linksCmd(), updateCmd(), publishCmd(), docsCmd(), selfUpdateCmd(), configCmd(), machineCmd(), onboardCmd(), recoveryKeyCmd(), sshProxyCmd(), relayAgentCmd(), sshCmd(), sshExecCmd("exec"), sshForwardCmd(),
		joinCmd(), leaveCmd(), runCmd())
	groupCommands(root)
	return root
}

// readPassword reads from HEARTH_PASSWORD (for automation) or the
// terminal without echo.
func readPassword(prompt string, confirm bool) ([]byte, error) {
	return readPasswordVar("HEARTH_PASSWORD", prompt, confirm)
}

func aigateVaultPasswordPrompt(email string) func() ([]byte, error) {
	return aigateVaultPasswordPromptWithIO(email, os.Stdin, os.Stderr)
}

func aigateVaultPasswordPromptWithIO(email string, in io.Reader, errW io.Writer) func() ([]byte, error) {
	if in == nil {
		in = os.Stdin
	}
	if errW == nil {
		errW = os.Stderr
	}
	var lineReader *bufio.Reader
	getReader := func() *bufio.Reader {
		if lineReader == nil {
			if in == os.Stdin {
				lineReader = stdinLines
			} else {
				lineReader = bufio.NewReader(in)
			}
		}
		return lineReader
	}
	explained := false
	return func() ([]byte, error) {
		if p := os.Getenv("HEARTH_PASSWORD"); p != "" {
			return []byte(p), nil
		}
		f, isFile := in.(*os.File)
		isTTY := isFile && term.IsTerminal(int(f.Fd()))
		if !explained {
			if isTTY {
				fmt.Fprintf(errW, "\nExisting password account detected for %s.\nEnter your Hearth master password once to unlock the encrypted vault (input is hidden; future Ruliu QR logins will not require it).\nForgot your password? Use `hearth recover` with a Recovery Key, or type RESET to erase undecryptable cloud secrets and sign in passwordlessly.\n", email)
			}
			explained = true
		}
		var pw []byte
		if isTTY {
			fmt.Fprint(errW, "Hearth master password for "+email+" (or type RESET): ")
			var err error
			pw, err = term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(errW)
			if err != nil {
				return nil, err
			}
		} else {
			line, err := getReader().ReadString('\n')
			if err != nil && line == "" {
				return nil, errors.New("no password on stdin")
			}
			pw = []byte(strings.TrimRight(line, "\r\n"))
		}
		if string(pw) == "RESET" {
			fmt.Fprint(errW, "Type RESET-VAULT to erase undecryptable cloud secrets and sign in passwordlessly (keeps account, teams, and local skills on disk): ")
			var confirmLine string
			var err error
			if isTTY {
				confirmLine, err = bufio.NewReader(f).ReadString('\n')
			} else {
				confirmLine, err = getReader().ReadString('\n')
			}
			if err != nil && confirmLine == "" {
				fmt.Fprintln(errW, "Vault reset cancelled.")
				return nil, errors.New("vault reset cancelled")
			}
			if strings.TrimRight(confirmLine, "\r\n") == "RESET-VAULT" {
				return nil, client.ErrAIGateResetVault
			}
			fmt.Fprintln(errW, "Vault reset cancelled.")
			return nil, errors.New("vault reset cancelled")
		}
		return pw, nil
	}
}

var stdinLines = bufio.NewReader(os.Stdin)

// readPasswordVar reads a secret from env var, or a line of stdin when it is
// not a terminal, or a hidden terminal prompt.
func readPasswordVar(envVar, prompt string, confirm bool) ([]byte, error) {
	if p := os.Getenv(envVar); p != "" {
		return []byte(p), nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		line, err := stdinLines.ReadString('\n')
		if err != nil && line == "" {
			return nil, errors.New("no password on stdin")
		}
		return []byte(strings.TrimRight(line, "\r\n")), nil
	}
	fmt.Fprint(os.Stderr, prompt)
	p, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return nil, err
	}
	if confirm {
		fmt.Fprint(os.Stderr, "Repeat password: ")
		q, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return nil, err
		}
		if string(p) != string(q) {
			return nil, errors.New("passwords do not match")
		}
	}
	return p, nil
}

func initCmd() *cobra.Command {
	var moveLogin, shared bool
	c := &cobra.Command{
		Use:   "init [dir]",
		Short: "Make a directory your hearth workspace (state in <dir>/.hearth; --move-login brings the login of ~/.hearth)",
		Long: "On machines where several people share one Unix account, each person keeps their state, " +
			"agent config dirs and credentials in their own workspace instead of the shared $HOME.\n\n" +
			"A workspace has its own login. If this machine is already logged in without one (~/.hearth) and the\n" +
			"workspace is yours, --move-login moves that login and its state there (the daemon restarts); otherwise\n" +
			"log in inside the workspace with hearth setup.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, a []string) error {
			dir := "."
			if len(a) == 1 {
				dir = a[0]
			}
			abs, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			target := client.WorkspaceHomeHere(abs)
			def := client.DefaultHome()
			defCfg, defErr := client.LoadConfig(def)
			if defErr == nil {
				// The login to move: its own place in the directory, which
				// another person may use too.
				target = client.WorkspaceHomeFor(abs, defCfg.Email)
			}
			_, tgtErr := client.LoadConfig(target)
			movable := defErr == nil && tgtErr != nil && filepath.Clean(def) != filepath.Clean(target)
			restart := false
			if moveLogin {
				if !movable {
					return fmt.Errorf("nothing to move: %s is not logged in, or %s already is", def, target)
				}
				// A plain hearth init leaves only its marker and the CA copy
				// (and maybe empty directories from `hearth mcp`). Checked
				// before stopping the daemon so a refusal leaves it running.
				if name := client.OwnState(target); name != "" {
					return fmt.Errorf("%s already holds hearth state (%s); move it away first", target, name)
				}
				wasRunning := client.DaemonPID(def) != 0
				if wasRunning {
					if err := client.StopDaemon(def, 30*time.Second); err != nil {
						return fmt.Errorf("stop the daemon of %s: %w", def, err)
					}
				}
				// Renamed, or copied then removed on another disk (cluster
				// storage); rc-file blocks follow it.
				if _, err := client.MoveHome(def, abs); err != nil {
					return fmt.Errorf("move %s to %s: %w", def, target, err)
				}
				fmt.Printf("moved the login and state of %s to %s\n", def, target)
				restart = wasRunning
			}
			initHome := ""
			if moveLogin {
				initHome = target
			}
			home, err := client.InitWorkspaceHome(abs, initHome)
			if err != nil {
				return err
			}
			if shared {
				if err := client.SetWorkspaceShared(home, true); err != nil {
					return err
				}
			}
			if moveLogin {
				// Links and registrations named the old home: point them here.
				os.Setenv("HEARTH_HOME", home)
				if e, err := client.NewEngine(home); err == nil {
					if _, err := e.Render(false); err != nil {
						fmt.Println("skills and agents:", err)
					}
				}
				if _, err := installSkillMCP(true); err != nil {
					fmt.Println("skill search:", err)
				}
				if restart {
					if err := startDaemon(); err != nil {
						fmt.Println("daemon:", err)
					}
				}
			}
			fmt.Printf("workspace %s (state %s)\n", abs, home)
			if dev, other := client.OtherHostHome(abs); other {
				fmt.Printf("this disk is shared: %s/.hearth is machine %s's, this machine keeps its own in %s\n", abs, orDefault(dev, "another machine"), home)
			}
			if _, err := client.LoadConfig(home); err != nil {
				if movable {
					cfg, _ := client.LoadConfig(def)
					fmt.Printf("not logged in here yet: hearth commands inside the workspace use its own login. ~/.hearth is logged in as %s;\n", cfg.Email)
					fmt.Printf("  yours: hearth init --move-login %s   (moves that login here)\n  or:    cd %s && hearth setup\n", abs, abs)
				} else {
					fmt.Printf("not logged in here yet:  cd %s && hearth setup\n", abs)
				}
			}
			fmt.Println("hearth commands run anywhere inside it use this state.")
			return nil
		},
	}
	c.Flags().BoolVar(&moveLogin, "move-login", false, "move the login and state of ~/.hearth into this workspace")
	c.Flags().BoolVar(&shared, "shared", false, "mark this workspace as shared by multiple people on one Unix account (disables implicit $HOME fallback)")
	return c
}

func engine() (*client.Engine, error) {
	home := client.Home()
	e, err := client.NewEngine(home)
	if err == nil {
		labelEngine = e
		return e, nil
	}
	return nil, client.DiagnoseNotLoggedIn(home, err)
}

// Machine names as shown: "alias (host)" for machines the user named. The
// device list is fetched once per command, when a name is first shown.
var (
	labelEngine *client.Engine
	labelOnce   sync.Once
	labelByID   map[string]string
)

func deviceLabelByID(id, name string) string {
	labelOnce.Do(func() {
		labelByID = map[string]string{}
		if labelEngine == nil {
			return
		}
		if ds, err := labelEngine.API.Devices(); err == nil {
			for _, d := range ds {
				if d.Alias != "" {
					labelByID[d.ID] = d.Alias
				}
			}
		}
	})
	if a := labelByID[id]; a != "" {
		return client.LabelOf(a, shortHost(name))
	}
	return name
}

// prepareServer validates the server URL and installs an optional CA.
func prepareServer(server, caCert string, insecure bool) error {
	if err := client.CheckServerURL(server, insecure); err != nil {
		return err
	}
	if caCert != "" {
		return client.InstallCA(client.Home(), caCert)
	}
	return nil
}

func registerCmd() *cobra.Command {
	var server, email, invite, caCert string
	var insecure bool
	c := &cobra.Command{
		Use:   "register",
		Short: "Create an account (prints a one-time recovery key)",
		RunE: func(*cobra.Command, []string) error {
			if err := prepareServer(server, caCert, insecure); err != nil {
				return err
			}
			pw, err := readPassword("Master password: ", true)
			if err != nil {
				return err
			}
			rk, err := client.Register(client.Home(), server, email, pw, invite)
			if err != nil {
				if client.StatusOf(err) == 403 {
					return fmt.Errorf("%w (ask the server admin for an invite: hearth server invite)", err)
				}
				return err
			}
			fmt.Println("Account created.")
			fmt.Println("Recovery key (shown once, store it offline; use it to recover data if you forget the password):")
			fmt.Println("  " + rk)
			fmt.Println("Next: hearth login --server", server, "--email", email)
			return nil
		},
	}
	c.Flags().StringVar(&server, "server", "", "server URL")
	c.Flags().StringVar(&email, "email", "", "account email")
	c.Flags().StringVar(&invite, "invite", "", "single-use invite code from the server admin")
	c.Flags().StringVar(&caCert, "ca-cert", "", "PEM certificate to trust for a self-signed server")
	c.Flags().BoolVar(&insecure, "insecure", false, "allow plain HTTP to a non-loopback server")
	c.MarkFlagRequired("server")
	c.MarkFlagRequired("email")
	return c
}

func loginCmd() *cobra.Command {
	var server, email, device, caCert string
	var insecure, switchLogin, aigate, uiStdio bool
	c := &cobra.Command{
		Use:   "login",
		Short: "Log in and register this machine as a device",
		Long: "Logs in with the account this machine already knows: an existing login, $HEARTH_IDENTITY, or\n" +
			"global git user.email for --email. Pass --aigate for Ruliu/EAC login (direct OAuth2 by default, or aigate-cli when HEARTH_AIGATE_PATH is set); pass --switch to replace another account.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			home := client.Home()
			cfg, cfgErr := client.LoadConfig(home)
			server = resolveLoginServer(home, server, cfg, cfgErr)
			if uiStdio {
				return runLoginUIStdio(cmd, home, server, email, device, caCert, insecure, switchLogin, aigate)
			}
			if server == "" {
				return errors.New("which server? pass --server <url> (the address your admin gave you, as in the install command)")
			}
			if err := prepareServer(server, caCert, insecure); err != nil {
				return err
			}
			alreadyValidLogin := cfgErr == nil && !switchLogin && sameServer(cfg.Server, server) &&
				cfg.ExpiresAt > time.Now().Unix() && (email == "" || strings.EqualFold(cfg.Email, email))
			if !aigate && !cmd.Flags().Changed("aigate") && !uiStdio && os.Getenv("HEARTH_PASSWORD") == "" && !alreadyValidLogin {
				if info, infoErr := client.FetchServerInfo(home, server); infoErr == nil && info.AIGateOAuth && !info.AIGateLoopback {
					aigate = true
				}
			}
			if aigate {
				scan, err := client.ScanAIGateForServer(cmd.Context(), home, server, email)
				if err != nil {
					return err
				}
				if !switchLogin {
					if err = client.CheckSwitch(home, server, scan.Email); err != nil {
						return err
					}
				}
				if device == "" {
					device, _ = os.Hostname()
				}
				cfg, err = scan.Login(home, server, device, os.Getenv("HEARTH_INSTALL_TOKEN"), aigateVaultPasswordPromptWithIO(scan.Email, cmd.InOrStdin(), cmd.ErrOrStderr()))
				if err != nil {
					return err
				}
				rememberServerURL(home, cfg.Server)
				fmt.Printf("Logged in as %s on device %s (%s).\n", cfg.Email, cfg.DeviceName, cfg.DeviceID)
				return nil
			}
			if email == "" {
				detect := client.DetectIdentity
				if switchLogin {
					detect = client.DetectLocalIdentity
				}
				if id, ok := detect(home); ok && id.Email != "" {
					email = id.Email
					fmt.Printf("local identity: %s (%s)\n", id.Email, id.Source)
				}
			}
			if email == "" {
				var err error
				if email, err = pickIdentity(home); err != nil {
					return err
				}
			}
			if !switchLogin {
				if err := client.CheckSwitch(home, server, email); err != nil {
					return err
				}
				if cfgErr == nil && sameServer(cfg.Server, server) && strings.EqualFold(cfg.Email, email) &&
					cfg.ExpiresAt > time.Now().Unix() {
					fmt.Printf("Already logged in as %s on %s (device %s, token valid until %s).\n",
						cfg.Email, cfg.Server, cfg.DeviceName, time.Unix(cfg.ExpiresAt, 0).Format("2006-01-02 15:04"))
					return nil
				}
			}
			if device == "" {
				device, _ = os.Hostname()
			}
			pw, err := readPassword("Master password: ", false)
			if err != nil {
				return err
			}
			cfg, err = client.Login(home, server, email, pw, device)
			if err != nil {
				return err
			}
			rememberServerURL(home, cfg.Server)
			fmt.Printf("Logged in as %s on device %s (%s). State in %s\n", cfg.Email, cfg.DeviceName, cfg.DeviceID, client.Home())
			return nil
		},
	}
	c.Flags().StringVar(&server, "server", "", "server URL (default: the existing login's, else $HEARTH_SERVER or <home>/server-url)")
	c.Flags().StringVar(&email, "email", "", "account email (default: the local identity)")
	c.Flags().StringVar(&device, "device", "", "device name (default: hostname)")
	c.Flags().StringVar(&caCert, "ca-cert", "", "PEM certificate to trust for a self-signed server")
	c.Flags().BoolVar(&insecure, "insecure", false, "allow plain HTTP to a non-loopback server")
	c.Flags().BoolVar(&aigate, "aigate", os.Getenv("HEARTH_AIGATE_PATH") != "", "sign in with Ruliu/EAC (auto-enabled on EAC servers; pass --aigate=false for master password)")
	c.Flags().BoolVar(&switchLogin, "switch", false, "replace an existing login to another account or server")
	c.Flags().BoolVar(&uiStdio, "ui-stdio", false, "silent desktop UI JSON-line protocol on stdin/stdout (no browser, auto-recovers daemon and SSH)")
	return c
}

func resolveLoginServer(home, server string, cfg *client.Config, cfgErr error) string {
	if s := strings.TrimSpace(server); s != "" {
		return s
	}
	if cfgErr == nil && cfg != nil {
		if s := strings.TrimSpace(cfg.Server); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(client.DefaultServer(home)); s != "" {
		return s
	}
	for _, h := range []string{home, client.DefaultHome()} {
		if b, err := os.ReadFile(filepath.Join(h, "server-url")); err == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				return s
			}
		}
	}
	return ""
}

type uiStdioEvent struct {
	Type         string `json:"type"`
	Event        string `json:"event,omitempty"`
	AuthorizeURL string `json:"authorize_url,omitempty"`
	QRURL        string `json:"qr_url,omitempty"`
	ExpiresIn    int    `json:"expires_in,omitempty"`
	Email        string `json:"email,omitempty"`
	Server       string `json:"server,omitempty"`
	DeviceID     string `json:"device_id,omitempty"`
	Code         string `json:"code,omitempty"`
	Message      string `json:"message,omitempty"`
	RetriesLeft  *int   `json:"retries_left,omitempty"`
}

type uiStdioEmitter struct {
	mu sync.Mutex
	w  io.Writer
}

func (e *uiStdioEmitter) emit(ev uiStdioEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ev); err != nil {
		return
	}
	_, _ = e.w.Write(buf.Bytes())
	if flusher, ok := e.w.(interface{ Flush() error }); ok {
		_ = flusher.Flush()
	}
}

func classifyUIStdioError(err error, aigateMode bool) (code, msg string) {
	if errors.Is(err, client.ErrAIGateExpired) {
		return "expired", "二维码已过期，请点击刷新"
	}
	if errors.Is(err, client.ErrAIGatePasswordExhausted) {
		if aigateMode {
			return "auth", "主密码连续错误，请重新扫码"
		}
		return "auth", "主密码连续错误，请重试"
	}
	if errors.Is(err, io.EOF) {
		return "auth", "已取消主密码输入"
	}
	if errors.Is(err, context.Canceled) {
		return "auth", "登录已取消"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if aigateMode {
			return "expired", "二维码已过期，请点击刷新"
		}
		return "network", "连接服务器超时，请检查网络后重试"
	}
	if status := client.StatusOf(err); status != 0 {
		if status == 403 && strings.Contains(strings.ToLower(err.Error()), "expired") {
			return "expired", "二维码已过期，请点击刷新"
		}
		if status >= 500 {
			return "network", err.Error()
		}
		return "auth", err.Error()
	}
	var netErr *client.NetError
	var urlErr *url.Error
	var nErr net.Error
	if errors.As(err, &netErr) || errors.As(err, &urlErr) || errors.As(err, &nErr) {
		return "network", err.Error()
	}
	return "auth", err.Error()
}

func parseUIStdioUnlockLine(raw string, allowReset bool) (pw []byte, reset bool) {
	line := strings.TrimRight(raw, "\r\n")
	var cmd struct {
		Action   string  `json:"action"`
		Password *string `json:"password"`
	}
	if err := json.Unmarshal([]byte(line), &cmd); err == nil {
		if allowReset && cmd.Action == "reset_vault" {
			return nil, true
		}
		if cmd.Password != nil {
			return []byte(*cmd.Password), false
		}
	}
	return []byte(line), false
}

func runLoginUIStdio(cmd *cobra.Command, home, server, email, device, caCert string, insecure, switchLogin, aigate bool) error {
	emitter := &uiStdioEmitter{w: cmd.OutOrStdout()}
	fail := func(code, msg string) error {
		emitter.emit(uiStdioEvent{Type: "error", Code: code, Message: msg})
		return &exitCodeError{code: 1}
	}
	if server == "" {
		return fail("auth", "未找到服务器地址，请先配置 server-url 或传入 --server")
	}
	if err := prepareServer(server, caCert, insecure); err != nil {
		return fail("auth", err.Error())
	}
	if device == "" {
		device, _ = os.Hostname()
	}

	inReader := bufio.NewReader(cmd.InOrStdin())
	readUnlockInput := func(allowReset bool) ([]byte, error) {
		line, err := inReader.ReadString('\n')
		if err != nil && line == "" {
			return nil, io.EOF
		}
		pw, reset := parseUIStdioUnlockLine(line, allowReset)
		if reset {
			return nil, client.ErrAIGateResetVault
		}
		return pw, nil
	}

	if aigate {
		scan, err := client.ScanAIGateWithOptions(cmd.Context(), home, server, email, client.AIGateScanOptions{
			NoBrowser: true,
			Quiet:     true,
			ForceEAC:  true,
			OnAuthorize: func(authorizeURL, qrURL string, expiresIn int) {
				emitter.emit(uiStdioEvent{
					Type:         "qr",
					AuthorizeURL: authorizeURL,
					QRURL:        qrURL,
					ExpiresIn:    expiresIn,
				})
			},
			OnScanned: func() {
				emitter.emit(uiStdioEvent{
					Type:    "scanned",
					Event:   "scanned",
					Message: "请在手机完成确认",
				})
			},
		})
		if err != nil {
			code, msg := classifyUIStdioError(err, true)
			return fail(code, msg)
		}
		if !switchLogin {
			if err := client.CheckSwitch(home, server, scan.Email); err != nil {
				return fail("auth", err.Error())
			}
		}
		cfg, err := scan.LoginWithOptions(home, server, device, os.Getenv("HEARTH_INSTALL_TOKEN"), client.AIGateLoginOptions{
			Quiet:         true,
			IgnoreEnvPass: true,
			MaxAttempts:   3,
			OnNeedPassword: func(needEmail string) {
				emitter.emit(uiStdioEvent{Type: "need_password", Email: needEmail})
			},
			OnPasswordError: func(_ error, empty bool, retriesLeft int) {
				msg := "主密码不正确，请重试"
				if empty {
					msg = "主密码不能为空，请重试"
				}
				left := retriesLeft
				emitter.emit(uiStdioEvent{
					Type:        "password_error",
					Message:     msg,
					RetriesLeft: &left,
				})
			},
			OnResetError: func(resetErr error) {
				msg := strings.TrimSpace(resetErr.Error())
				if msg == "" {
					msg = "重置保险库失败，请重试"
				}
				emitter.emit(uiStdioEvent{
					Type:    "password_error",
					Message: msg,
				})
			},
			Password: func() ([]byte, error) { return readUnlockInput(true) },
		})
		if err != nil {
			code, msg := classifyUIStdioError(err, true)
			return fail(code, msg)
		}
		rememberServerURL(home, cfg.Server)
		recoverAfterLogin(home, cmd.ErrOrStderr())
		emitter.emit(uiStdioEvent{
			Type:     "success",
			Email:    cfg.Email,
			Server:   cfg.Server,
			DeviceID: cfg.DeviceID,
		})
		return nil
	}

	// Mode B: master password login (--aigate=false --ui-stdio)
	if email == "" {
		detect := client.DetectIdentity
		if switchLogin {
			detect = client.DetectLocalIdentity
		}
		if id, ok := detect(home); ok && id.Email != "" {
			email = id.Email
		}
	}
	if strings.TrimSpace(email) == "" {
		return fail("auth", "请提供账号邮箱（--email）")
	}
	if !switchLogin {
		if err := client.CheckSwitch(home, server, email); err != nil {
			return fail("auth", err.Error())
		}
	}
	emitter.emit(uiStdioEvent{Type: "need_password", Email: email})
	const maxAttempts = 3
	var cfg *client.Config
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		pw, err := readUnlockInput(false)
		if err != nil {
			return fail("auth", "已取消主密码输入")
		}
		if len(pw) == 0 {
			if attempt < maxAttempts {
				left := maxAttempts - attempt
				emitter.emit(uiStdioEvent{
					Type:        "password_error",
					Message:     "主密码不能为空，请重试",
					RetriesLeft: &left,
				})
				continue
			}
			return fail("auth", "主密码连续错误，请重试")
		}
		cfg, err = client.Login(home, server, email, pw, device)
		if err == nil {
			break
		}
		if errors.Is(err, client.ErrBadLogin) || client.StatusOf(err) == 401 {
			if attempt < maxAttempts {
				left := maxAttempts - attempt
				emitter.emit(uiStdioEvent{
					Type:        "password_error",
					Message:     "主密码不正确，请重试",
					RetriesLeft: &left,
				})
				continue
			}
			return fail("auth", "主密码连续错误，请重试")
		}
		code, msg := classifyUIStdioError(err, false)
		return fail(code, msg)
	}
	rememberServerURL(home, cfg.Server)
	recoverAfterLogin(home, cmd.ErrOrStderr())
	emitter.emit(uiStdioEvent{
		Type:     "success",
		Email:    cfg.Email,
		Server:   cfg.Server,
		DeviceID: cfg.DeviceID,
	})
	return nil
}

// whoamiCmd shows what this machine thinks the user is, and which hearth
// account (if any) this workspace is logged in to.
func whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show the local identity and this workspace's hearth login",
		RunE: func(*cobra.Command, []string) error {
			home := client.Home()
			if id, ok := client.DetectLocalIdentity(home); ok {
				line := "local identity: " + id.Username
				if id.Email != "" {
					line += " <" + id.Email + ">"
				}
				fmt.Printf("%s (%s)\n", line, id.Source)
			} else {
				fmt.Println("local identity: not found")
			}
			cfg, err := client.LoadConfig(home)
			if err != nil {
				fmt.Printf("hearth: not logged in (%s)\n", home)
				return nil
			}
			state := "expires " + time.Unix(cfg.ExpiresAt, 0).Format("2006-01-02 15:04")
			if cfg.ExpiresAt <= time.Now().Unix() {
				state = "expired " + time.Unix(cfg.ExpiresAt, 0).Format("2006-01-02 15:04")
			}
			fmt.Printf("hearth: %s on %s, device %s, token %s\n", cfg.Email, cfg.Server, cfg.DeviceName, state)
			return nil
		},
	}
}

func logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Revoke this device, clear its local login and clean temporary credentials",
		RunE: func(cmd *cobra.Command, _ []string) error {
			home := client.Home()
			if cfg, err := client.LoadConfig(home); err == nil && strings.TrimSpace(cfg.Server) != "" {
				rememberServerURL(home, cfg.Server)
			}
			status, err := client.Logout(home)
			for _, line := range status {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			return err
		},
	}
}

// groupCommands sorts `hearth --help` into a few sections, most used
// first; plumbing and aliases stay out of the list (still runnable).
func groupCommands(root *cobra.Command) {
	groups := []struct {
		id, title string
		names     []string
	}{
		{"start", "Start here:", []string{"setup", "status", "config"}},
		{"machines", "Multi-machine control:", []string{"ssh", "exec", "forward", "cp", "transfer", "machine", "device", "join", "leave", "run"}},
		{"library", "Skills and agents:", []string{"lib", "agents", "team", "mcp-config"}},
		{"machine", "This machine's setup:", []string{"secret", "init", "daemon", "self-update", "uninstall"}},
		{"account", "Account:", []string{"login", "logout", "whoami", "passwd", "recover", "recovery-key"}},
		{"server", "Server (admins):", []string{"server"}},
	}
	byName := map[string]*cobra.Command{}
	for _, c := range root.Commands() {
		byName[c.Name()] = c
	}
	// Listed in the order above, not alphabetically.
	cobra.EnableCommandSorting = false
	rest := root.Commands()
	root.RemoveCommand(rest...)
	placed := map[string]bool{}
	for _, g := range groups {
		root.AddGroup(&cobra.Group{ID: g.id, Title: g.title})
		for _, n := range g.names {
			if c := byName[n]; c != nil {
				c.GroupID = g.id
				root.AddCommand(c)
				placed[n] = true
			}
		}
	}
	for _, c := range rest {
		if !placed[c.Name()] {
			root.AddCommand(c)
		}
	}
	// One home per topic: sharing commands under lib.
	// The old top-level names keep working (hidden).
	if lib := byName["lib"]; lib != nil {
		lib.AddCommand(findCmd(), linkCmd(), unlinkCmd(), linksCmd(), updateCmd(), publishCmd(), sourceCmd())
	}
	// Aliases and plumbing (agents, scripts): hidden from the list,
	// documented in docs/cli.md.
	for _, n := range []string{"mcp", "find", "link", "unlink", "links", "update", "publish", "source",
		"onboard", "register"} {
		if c := byName[n]; c != nil {
			c.Hidden = true
			switch n { // agent plumbing without another documented home
			case "mcp", "onboard", "register":
				c.Annotations = map[string]string{"documented": "yes"}
			}
		}
	}
	root.SetHelpCommandGroupID("account")
	root.SetCompletionCommandGroupID("account")
}

// warnSharedWorkspace says, in a terminal, whose login a command uses when
// several people are logged in to this workspace on this machine and
// nothing (HEARTH_USER, HEARTH_HOME) said who is asking.
func warnSharedWorkspace(home string) {
	ws := client.WorkspaceOf(home)
	if ws == "" || !term.IsTerminal(int(os.Stderr.Fd())) {
		return
	}
	people := client.WorkspacePeople(ws)
	if len(people) < 2 {
		return
	}
	who := "the first of them"
	if cfg, err := client.LoadConfig(home); err == nil {
		who = cfg.Email
	}
	fmt.Fprintf(os.Stderr, "hearth: %s is used by %s; acting as %s. Someone else: export HEARTH_USER=<email> (sessions through hearth ssh set it)\n",
		ws, strings.Join(people, ", "), who)
}
