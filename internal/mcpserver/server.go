// Package mcpserver exposes centralized skill search and multi-machine remote
// control over MCP (stdio), so any coding agent (Codex, Claude Code, AGY, etc.)
// can discover/load skills on demand and run commands, background jobs, or file
// transfers on any machine in the user's Hearth account.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hearth-project/hearth-cli/internal/search"
)

// Source is a directory of skills; earlier sources win on name clashes
// (local before shared, design doc 8.3).
type Source struct {
	Name string
	Dir  string
}

// Service holds the index and refreshes it when skill files change.
type Service struct {
	Sources  []Source
	UsageLog string // JSON lines of get_skill calls; "" disables
	// Remote optionally lists shared skills that are not installed locally
	// (trusted sources only); Fetch downloads one so get_skill can return it.
	Remote    func() ([]search.Skill, error)
	Fetch     func(sk search.Skill) (dir string, err error)
	RemoteTTL time.Duration
	// RemoteSearch queries team indexes on the server per request (fast,
	// server-side BM25); results not present locally are offered as
	// "not linked" and fetched on get_skill.
	RemoteSearch func(query string, limit int) []search.Result
	// TeamList lists the teams' shared skills for list_skills (cached for
	// RemoteTTL); the ones not here are fetched on get_skill.
	TeamList func() []search.Skill
	// PrepareCredentials writes the credential files a skill (or a named
	// file secret) needs and reports their paths, never the values.
	PrepareCredentials func(names []string) (string, error)
	// Multi-machine remote control: discover machines, execute commands
	// (single or batch), manage detached background jobs, inspect remote
	// files/directories, and copy files between machines.
	ListMachines        func(ctx context.Context, onlineOnly bool, tag string) (string, error)
	RunOnMachine        func(ctx context.Context, req RemoteExecRequest) (RemoteExecResult, error)
	RunOnMachines       func(ctx context.Context, req BatchExecRequest) (BatchExecResult, error)
	RemoteJob           func(ctx context.Context, req RemoteJobRequest) (string, error)
	ReadRemoteFile      func(ctx context.Context, req ReadRemoteFileRequest) (string, error)
	ListRemoteDir       func(ctx context.Context, req ListRemoteDirRequest) (string, error)
	CopyBetweenMachines func(ctx context.Context, req CopyRequest) (string, error)

	mu        sync.Mutex
	sig       string
	ix        *search.Index
	remote    []search.Skill
	remoteAt  time.Time
	remoteErr error
	hits      map[string]search.Skill // remote search results by name, for get_skill
	team      []search.Skill
	teamAt    time.Time
}

// remember makes a shared skill found remotely loadable by get_skill.
func (s *Service) remember(sk search.Skill) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hits == nil {
		s.hits = map[string]search.Skill{}
	}
	s.hits[sk.Name] = sk
}

func (s *Service) teamSkills() []search.Skill {
	if s.TeamList == nil {
		return nil
	}
	s.mu.Lock()
	fresh := !s.teamAt.IsZero() && time.Since(s.teamAt) < s.ttl()
	list := s.team
	s.mu.Unlock()
	if fresh {
		return list
	}
	list = s.TeamList()
	s.mu.Lock()
	s.team, s.teamAt = list, time.Now()
	s.mu.Unlock()
	return list
}

func (s *Service) ttl() time.Duration {
	if s.RemoteTTL == 0 {
		return 5 * time.Minute
	}
	return s.RemoteTTL
}

// signature changes whenever a SKILL.md is added, removed or modified.
func (s *Service) signature() string {
	var b strings.Builder
	for _, src := range s.Sources {
		entries, _ := os.ReadDir(src.Dir)
		for _, e := range entries {
			if fi, err := os.Stat(filepath.Join(src.Dir, e.Name(), "SKILL.md")); err == nil {
				fmt.Fprintf(&b, "%s/%s:%d:%d;", src.Name, e.Name(), fi.ModTime().UnixNano(), fi.Size())
			}
		}
	}
	return b.String()
}

// Index returns an up-to-date index.
func (s *Service) Index() (*search.Index, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sig := s.signature()
	if s.Remote != nil {
		if s.remoteAt.IsZero() || time.Since(s.remoteAt) > s.ttl() {
			s.remote, s.remoteErr = s.Remote()
			s.remoteAt = time.Now()
			s.sig = "" // force rebuild
		}
	}
	if s.ix != nil && sig == s.sig {
		return s.ix, nil
	}
	var all []search.Skill
	seen := map[string]bool{}
	for _, src := range s.Sources {
		skills, err := search.LoadDir(src.Dir, src.Name)
		if err != nil {
			return nil, err
		}
		for _, sk := range skills {
			if !seen[sk.Name] {
				seen[sk.Name] = true
				all = append(all, sk)
			}
		}
	}
	for _, sk := range s.remote {
		if !seen[sk.Name] {
			seen[sk.Name] = true
			all = append(all, sk)
		}
	}
	s.ix, s.sig = search.Build(all), sig
	return s.ix, nil
}

func (s *Service) recordUse(skill string) {
	if s.UsageLog == "" {
		return
	}
	f, err := os.OpenFile(s.UsageLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(map[string]any{"time": time.Now().Unix(), "event": "get_skill", "skill": skill})
	f.Write(append(line, '\n'))
}

type searchArgs struct {
	Query string `json:"query" jsonschema:"the task in a few words; include English keywords as well as the user's language, e.g. '压测 吞吐 benchmark throughput'"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum number of results (default 5)"`
}

type getArgs struct {
	Name string `json:"name" jsonschema:"exact skill name from search_skills or list_skills"`
}

type listArgs struct{}

// RemoteExecRequest describes a synchronous command to run on a remote machine.
type RemoteExecRequest struct {
	Machine        string            `json:"machine" jsonschema:"target machine alias, name, short hostname, or device id prefix (from list_machines)"`
	Command        string            `json:"command" jsonschema:"shell command to execute on the target machine"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"working directory on the target machine (default: the machine's Hearth workspace or home directory)"`
	TimeoutSec     int               `json:"timeout_sec,omitempty" jsonschema:"timeout in seconds (default 60, max 600); use remote_job for longer tasks"`
	Env            map[string]string `json:"env,omitempty" jsonschema:"extra environment variables to set for the command"`
	MaxOutputBytes int               `json:"max_output_bytes,omitempty" jsonschema:"max stdout/stderr bytes to return (default 32768)"`
}

// RemoteExecResult is the structured outcome of RunOnMachine.
type RemoteExecResult struct {
	Machine         string `json:"machine"`
	Route           string `json:"route,omitempty"` // direct, relay, or local
	Cwd             string `json:"cwd,omitempty"`
	ExitCode        int    `json:"exit_code"`
	TimedOut        bool   `json:"timed_out,omitempty"`
	DurationMs      int64  `json:"duration_ms"`
	Stdout          string `json:"stdout,omitempty"`
	Stderr          string `json:"stderr,omitempty"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
}

// RemoteJobRequest manages detached background jobs on a remote machine.
type RemoteJobRequest struct {
	Machine     string            `json:"machine" jsonschema:"target machine alias, name, short hostname, or device id prefix"`
	Action      string            `json:"action" jsonschema:"one of: start, status, logs, list, stop"`
	JobID       string            `json:"job_id,omitempty" jsonschema:"job id (required for status, logs, stop; optional custom id for start)"`
	Command     string            `json:"command,omitempty" jsonschema:"shell command to run in the background (required for action=start)"`
	Cwd         string            `json:"cwd,omitempty" jsonschema:"working directory for action=start (default: the machine's workspace or home)"`
	Env         map[string]string `json:"env,omitempty" jsonschema:"extra environment variables for action=start"`
	TailLines   int               `json:"tail_lines,omitempty" jsonschema:"number of trailing log lines to return for status/logs (default 40 for status, 100 for logs; max 1000)"`
	OffsetBytes int64             `json:"offset_bytes,omitempty" jsonschema:"byte offset into the job log for incremental reading with action=logs"`
	Force       bool              `json:"force,omitempty" jsonschema:"send SIGKILL after SIGTERM when action=stop"`
}

// CopyRequest copies files or directories between machines.
type CopyRequest struct {
	Source    string `json:"source" jsonschema:"source path, optionally prefixed with machine: (e.g. ./dist or gpu-a:/data/ckpt)"`
	Target    string `json:"target" jsonschema:"destination path, optionally prefixed with machine: (e.g. gpu-a:/workspace/ or ./ckpt)"`
	NoClobber bool   `json:"no_clobber,omitempty" jsonschema:"do not overwrite existing destination files"`
	Force     bool   `json:"force,omitempty" jsonschema:"overwrite destination files even if size and mtime match"`
}

// BatchExecRequest runs one shell command concurrently across multiple machines.
type BatchExecRequest struct {
	Machines       []string          `json:"machines,omitempty" jsonschema:"list of target machine aliases, names, or 'local'; omit when using all=true or tag"`
	Tag            string            `json:"tag,omitempty" jsonschema:"run on all online machines carrying this tag (see hearth machine tag)"`
	All            bool              `json:"all,omitempty" jsonschema:"when true, run on all currently online machines in the account"`
	Command        string            `json:"command" jsonschema:"shell command to run on every selected machine"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"working directory on target machines (default: each machine's workspace or home)"`
	TimeoutSec     int               `json:"timeout_sec,omitempty" jsonschema:"per-machine timeout in seconds (default 60, max 600)"`
	Env            map[string]string `json:"env,omitempty" jsonschema:"extra environment variables to set for the command"`
	Concurrency    int               `json:"concurrency,omitempty" jsonschema:"max parallel executions (default 5, max 20)"`
	MaxOutputBytes int               `json:"max_output_bytes,omitempty" jsonschema:"max stdout/stderr bytes per machine (default 16384)"`
}

// BatchExecItem holds one machine's outcome inside a BatchExecResult.
type BatchExecItem struct {
	Target string           `json:"target"`
	Result RemoteExecResult `json:"result,omitempty"`
	Error  string           `json:"error,omitempty"`
}

// BatchExecResult aggregates concurrent command outcomes across machines.
type BatchExecResult struct {
	Total      int             `json:"total"`
	Succeeded  int             `json:"succeeded"`
	Failed     int             `json:"failed"`
	DurationMs int64           `json:"duration_ms"`
	Results    []BatchExecItem `json:"results"`
}

// ReadRemoteFileRequest reads a slice of lines from a text file on a machine.
type ReadRemoteFileRequest struct {
	Machine   string `json:"machine" jsonschema:"target machine alias, name, short hostname, or 'local'"`
	Path      string `json:"path" jsonschema:"file path on the target machine (absolute or relative to workspace/home; ~ is expanded)"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"1-based starting line number (default 1)"`
	Limit     int    `json:"limit,omitempty" jsonschema:"maximum number of lines to return (default 200, max 1000)"`
}

// ListRemoteDirRequest lists entries in a directory on a machine.
type ListRemoteDirRequest struct {
	Machine string `json:"machine" jsonschema:"target machine alias, name, short hostname, or 'local'"`
	Path    string `json:"path,omitempty" jsonschema:"directory path on the target machine (default: the machine's workspace or home; ~ is expanded)"`
	Limit   int    `json:"limit,omitempty" jsonschema:"maximum number of entries to return (default 200, max 1000)"`
}

type listMachinesArgs struct {
	OnlineOnly bool   `json:"online_only,omitempty" jsonschema:"when true, return only machines that are currently online"`
	Tag        string `json:"tag,omitempty" jsonschema:"optional tag filter (only show machines carrying this tag)"`
}

type prepareArgs struct {
	Names []string `json:"names" jsonschema:"one skill name whose account-bound credentials are needed"`
}

// All tools only read local skill files.
var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(bool)}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// New builds the MCP server: skill tools plus optional multi-machine and setup tools.
func (s *Service) New(version string) *mcp.Server {
	instr := "Centralized skill library of the user and their teams: many more skills than the ones installed in this agent. " +
		"Before starting a specialised task (benchmarking, profiling, deployment, internal tools and platforms, " +
		"team workflows), call search_skills with the task description; if a result fits, call get_skill and follow its instructions."
	if s.ListMachines != nil || s.RunOnMachine != nil {
		instr += " Multi-machine control: when the user wants to inspect, run commands on, transfer files to/from, or monitor long-running " +
			"tasks on another machine, call list_machines first to discover available hosts, tags, and live GPU/CPU/RAM/disk resources; " +
			"use read_remote_file / list_remote_dir for read-only inspection, run_on_machine for a single host, run_on_machines for concurrent batch commands, " +
			"remote_job (start/status/logs/list/stop) for long-running background jobs, and copy_between_machines for file transfers."
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "hearth", Version: version}, &mcp.ServerOptions{Instructions: instr})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_skills",
		Annotations: readOnly,
		Description: "Find skills (task-specific instructions and scripts) relevant to a task, in the user's library and " +
			"the skills their teams share (more than the ones installed here). " +
			"Call this before specialised work such as benchmarking, profiling, deployment or internal tooling.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, a searchArgs) (*mcp.CallToolResult, any, error) {
		ix, err := s.Index()
		if err != nil {
			return nil, nil, err
		}
		limit := a.Limit
		if limit <= 0 || limit > 20 {
			limit = 5
		}
		res := ix.Search(a.Query, limit)
		if s.RemoteSearch != nil {
			for _, r := range s.RemoteSearch(a.Query, limit) {
				if _, local := ix.Get(r.Name); local {
					continue // the local / linked copy wins
				}
				s.remember(r.Skill)
				res = append(res, r)
			}
		}
		if len(res) == 0 {
			return text("No matching skill. Proceed without one, or call list_skills to browse."), nil, nil
		}
		var b strings.Builder
		for i, r := range res {
			fmt.Fprintf(&b, "%d. %s (score %.2f, %s)\n   %s\n", i+1, r.Name, r.Score, r.Source, oneLine(r.Description))
		}
		b.WriteString("\nCall get_skill with the name to load one.")
		return text(b.String()), nil, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_skill",
		Annotations: readOnly,
		Description: "Load a skill's full SKILL.md, its directory and its other files (paths relative to that directory, readable or runnable).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, a getArgs) (*mcp.CallToolResult, any, error) {
		ix, err := s.Index()
		if err != nil {
			return nil, nil, err
		}
		sk, ok := ix.Get(a.Name)
		if !ok {
			s.mu.Lock()
			sk, ok = s.hits[a.Name]
			s.mu.Unlock()
		}
		if !ok {
			return text(fmt.Sprintf("No skill named %q. Use search_skills or list_skills.", a.Name)), nil, nil
		}
		if sk.Dir == "" && s.Fetch != nil {
			// Shared skill not installed here: download it on demand.
			if sk.Dir, err = s.Fetch(sk); err != nil {
				return nil, nil, fmt.Errorf("fetch %s: %w", sk.Name, err)
			}
		}
		body, err := os.ReadFile(filepath.Join(sk.Dir, "SKILL.md"))
		if err != nil {
			return nil, nil, err
		}
		s.recordUse(sk.Name)
		var b strings.Builder
		fmt.Fprintf(&b, "Skill directory: %s\n", sk.Dir)
		if files := listFiles(sk.Dir, 200); len(files) > 0 {
			b.WriteString("Files:\n")
			for _, f := range files {
				b.WriteString("  " + f + "\n")
			}
		}
		b.WriteString("\n--- SKILL.md ---\n")
		b.Write(body)
		return text(b.String()), nil, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_skills",
		Annotations: readOnly,
		Description: "List every available skill with a one-line description, including the teams' shared skills.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ listArgs) (*mcp.CallToolResult, any, error) {
		ix, err := s.Index()
		if err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		line := func(sk search.Skill, from string) {
			d := []rune(oneLine(sk.Description))
			if len(d) > 100 {
				d = append(d[:99], '…')
			}
			fmt.Fprintf(&b, "- %s%s: %s\n", sk.Name, from, string(d))
		}
		for _, sk := range ix.Skills() {
			line(sk, "")
		}
		for _, sk := range s.teamSkills() {
			if _, local := ix.Get(sk.Name); !local {
				s.remember(sk)
				line(sk, " ["+sk.Source+"]")
			}
		}
		return text(b.String()), nil, nil
	})
	if s.ListMachines != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "list_machines",
			Annotations: readOnly,
			Description: "List machines in the user's Hearth account with their alias, online status, tags, live GPU/CPU/RAM/disk resources, SSH reachability (direct or relay), hardware (OS/arch/GPU), and workspace path.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a listMachinesArgs) (*mcp.CallToolResult, any, error) {
			out, err := s.ListMachines(ctx, a.OnlineOnly, a.Tag)
			if err != nil {
				return nil, nil, err
			}
			return text(out), nil, nil
		})
	}
	if s.RunOnMachine != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name: "run_on_machine",
			Description: "Run a shell command synchronously on another Hearth machine over SSH (direct or relay automatically) " +
				"and return exit code, duration, stdout, and stderr. For long-running tasks (>60s, training, builds, servers), use remote_job instead.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a RemoteExecRequest) (*mcp.CallToolResult, any, error) {
			res, err := s.RunOnMachine(ctx, a)
			if err != nil {
				return nil, nil, err
			}
			return text(formatExecResult(res)), nil, nil
		})
	}
	if s.RunOnMachines != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name: "run_on_machines",
			Description: "Run one shell command concurrently across multiple Hearth machines (selected by machines list, tag, or all=true) " +
				"with bounded concurrency and aggregated per-machine exit codes and output.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a BatchExecRequest) (*mcp.CallToolResult, any, error) {
			res, err := s.RunOnMachines(ctx, a)
			if err != nil {
				return nil, nil, err
			}
			return text(formatBatchExecResult(res)), nil, nil
		})
	}
	if s.ReadRemoteFile != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "read_remote_file",
			Annotations: readOnly,
			Description: "Read a line range from a text file on a remote (or local) Hearth machine without running arbitrary shell commands. Returns numbered lines and total line count.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a ReadRemoteFileRequest) (*mcp.CallToolResult, any, error) {
			out, err := s.ReadRemoteFile(ctx, a)
			if err != nil {
				return nil, nil, err
			}
			return text(out), nil, nil
		})
	}
	if s.ListRemoteDir != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "list_remote_dir",
			Annotations: readOnly,
			Description: "List files and directories inside a path on a remote (or local) Hearth machine (type, size, modified time, name).",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a ListRemoteDirRequest) (*mcp.CallToolResult, any, error) {
			out, err := s.ListRemoteDir(ctx, a)
			if err != nil {
				return nil, nil, err
			}
			return text(out), nil, nil
		})
	}
	if s.RemoteJob != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name: "remote_job",
			Description: "Start and manage detached background jobs on a remote Hearth machine (survives SSH disconnect). " +
				"Actions: start (launch command and return job_id), status (running/exited + tail), logs (read log tail or from offset_bytes), list (all jobs on machine), stop (terminate job).",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a RemoteJobRequest) (*mcp.CallToolResult, any, error) {
			out, err := s.RemoteJob(ctx, a)
			if err != nil {
				return nil, nil, err
			}
			return text(out), nil, nil
		})
	}
	if s.CopyBetweenMachines != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name: "copy_between_machines",
			Description: "Copy files or directories between this machine and another Hearth machine (or between two remote machines) " +
				"using parallel resumable transfer (same syntax as `hearth cp`: [machine:]source [machine:]target).",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, a CopyRequest) (*mcp.CallToolResult, any, error) {
			out, err := s.CopyBetweenMachines(ctx, a)
			if err != nil {
				return nil, nil, err
			}
			return text(out), nil, nil
		})
	}
	if s.PrepareCredentials != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name: "prepare_credentials",
			Description: "Prepare the credentials the account owner has bound to one skill on this machine before running it, e.g. when its script " +
				"reports a missing credentials/token/key file. Machines restore credentials only on demand: this writes the files " +
				"the user keeps end-to-end encrypted (mode 0600, removed after 12 hours) and returns their paths. It never " +
				"returns the values: do not read, print or copy the files.",
		}, func(_ context.Context, _ *mcp.CallToolRequest, a prepareArgs) (*mcp.CallToolResult, any, error) {
			out, err := s.PrepareCredentials(a.Names)
			if err != nil {
				result := text(strings.TrimSpace(out + "\n" + err.Error()))
				result.IsError = true
				return result, nil, nil
			}
			return text(out), nil, nil
		})
	}
	return srv
}

func formatExecResult(r RemoteExecResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "machine: %s", r.Machine)
	if r.Route != "" {
		fmt.Fprintf(&b, " (route: %s)", r.Route)
	}
	b.WriteByte('\n')
	if r.Cwd != "" {
		fmt.Fprintf(&b, "cwd: %s\n", r.Cwd)
	}
	fmt.Fprintf(&b, "exit_code: %d (duration: %dms)", r.ExitCode, r.DurationMs)
	if r.TimedOut {
		b.WriteString(" [timed_out: true]")
	}
	b.WriteByte('\n')
	if r.Stdout != "" {
		b.WriteString("\n--- stdout ---\n")
		b.WriteString(r.Stdout)
		if !strings.HasSuffix(r.Stdout, "\n") {
			b.WriteByte('\n')
		}
		if r.StdoutTruncated {
			b.WriteString("[stdout truncated]\n")
		}
	}
	if r.Stderr != "" {
		b.WriteString("\n--- stderr ---\n")
		b.WriteString(r.Stderr)
		if !strings.HasSuffix(r.Stderr, "\n") {
			b.WriteByte('\n')
		}
		if r.StderrTruncated {
			b.WriteString("[stderr truncated]\n")
		}
	}
	if r.Stdout == "" && r.Stderr == "" {
		b.WriteString("(no output)\n")
	}
	return b.String()
}

func formatBatchExecResult(b BatchExecResult) string {
	var out strings.Builder
	fmt.Fprintf(&out, "batch: %d/%d succeeded, %d failed (duration: %dms)\n", b.Succeeded, b.Total, b.Failed, b.DurationMs)
	for _, item := range b.Results {
		name := item.Result.Machine
		if name == "" {
			name = item.Target
		}
		if item.Error != "" {
			fmt.Fprintf(&out, "\n=== %s [error] ===\n%s\n", name, item.Error)
			continue
		}
		route := item.Result.Route
		if route == "" {
			route = "-"
		}
		extra := ""
		if item.Result.TimedOut {
			extra = ", timed_out"
		}
		fmt.Fprintf(&out, "\n=== %s (route: %s, exit: %d, %dms%s) ===\n", name, route, item.Result.ExitCode, item.Result.DurationMs, extra)
		if item.Result.Stdout != "" {
			out.WriteString(item.Result.Stdout)
			if !strings.HasSuffix(item.Result.Stdout, "\n") {
				out.WriteByte('\n')
			}
			if item.Result.StdoutTruncated {
				out.WriteString("[stdout truncated]\n")
			}
		}
		if item.Result.Stderr != "" {
			out.WriteString("--- stderr ---\n")
			out.WriteString(item.Result.Stderr)
			if !strings.HasSuffix(item.Result.Stderr, "\n") {
				out.WriteByte('\n')
			}
			if item.Result.StderrTruncated {
				out.WriteString("[stderr truncated]\n")
			}
		}
		if item.Result.Stdout == "" && item.Result.Stderr == "" {
			out.WriteString("(no output)\n")
		}
	}
	return out.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func listFiles(dir string, max int) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(out) >= max {
			return filepath.SkipAll
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") && p != dir {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() != "SKILL.md" {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}
