package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hearth-project/hearth-cli/internal/search"
)

func addSkill(t *testing.T, dir, name, desc string) {
	t.Helper()
	d := filepath.Join(dir, name)
	os.MkdirAll(filepath.Join(d, "scripts"), 0o755)
	os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\ndescription: "+desc+"\n---\nSteps for "+name+"\n"), 0o644)
	os.WriteFile(filepath.Join(d, "scripts", "run.sh"), []byte("echo\n"), 0o755)
}

func TestMCPToolsEndToEnd(t *testing.T) {
	project, lib := t.TempDir(), t.TempDir()
	addSkill(t, lib, "benchmark", "library benchmark skill: load test throughput")
	addSkill(t, project, "benchmark", "project benchmark skill: load test throughput")
	addSkill(t, lib, "icafe", "manage icafe cards")
	usage := filepath.Join(t.TempDir(), "usage.jsonl")
	svc := &Service{Sources: []Source{{"project", project}, {"library", lib}}, UsageLog: usage}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := svc.New("test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	call := func(name string, args map[string]any) string {
		t.Helper()
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || r.IsError {
			t.Fatalf("%s: %v %+v", name, err, r)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	out := call("search_skills", map[string]any{"query": "压测 load test throughput"})
	if !strings.HasPrefix(out, "1. benchmark") || !strings.Contains(out, "project benchmark skill") {
		t.Fatalf("search (project should shadow library):\n%s", out)
	}
	out = call("get_skill", map[string]any{"name": "icafe"})
	if !strings.Contains(out, "Steps for icafe") || !strings.Contains(out, "scripts/run.sh") {
		t.Fatalf("get_skill:\n%s", out)
	}
	if out = call("get_skill", map[string]any{"name": "nope"}); !strings.Contains(out, "No skill named") {
		t.Fatalf("missing skill: %s", out)
	}
	if out = call("list_skills", map[string]any{}); strings.Count(out, "\n- ")+1 != 2 {
		t.Fatalf("list_skills:\n%s", out)
	}
	// Index picks up new skills without restarting.
	addSkill(t, lib, "popo", "deploy static pages")
	if out = call("search_skills", map[string]any{"query": "deploy static pages"}); !strings.Contains(out, "popo") {
		t.Fatalf("new skill not indexed:\n%s", out)
	}
	if b, _ := os.ReadFile(usage); !strings.Contains(string(b), `"skill":"icafe"`) {
		t.Fatalf("usage not recorded: %q", b)
	}
}

func TestMCPSetupTools(t *testing.T) {
	svc := &Service{Sources: []Source{{"library", t.TempDir()}},
		PrepareCredentials: func(names []string) (string, error) {
			return "bos: /x/skills/bos/assets/credentials written\n", nil
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := svc.New("test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 4 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "prepare_credentials", Arguments: map[string]any{"names": []string{"bos"}}})
	if err != nil || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "assets/credentials written") {
		t.Fatalf("prepare_credentials: %v %+v", err, r)
	}
}

// Team skills not installed here show in list_skills and load on get_skill.
func TestMCPTeamSkills(t *testing.T) {
	lib, fetched := t.TempDir(), t.TempDir()
	addSkill(t, lib, "benchmark", "local benchmark")
	addSkill(t, fetched, "profiler", "team profiler")
	svc := &Service{Sources: []Source{{"library", lib}},
		TeamList: func() []search.Skill {
			p := search.NewSkill("profiler", "team profiler", "", "infer (not linked)")
			p.Ref = "infer:profiler"
			return []search.Skill{search.NewSkill("benchmark", "team copy", "", "infer (not linked)"), p}
		},
		Fetch: func(sk search.Skill) (string, error) { return filepath.Join(fetched, sk.Name), nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := svc.New("test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) string {
		t.Helper()
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || r.IsError {
			t.Fatalf("%s: %v %+v", name, err, r)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}
	out := call("list_skills", map[string]any{})
	if !strings.Contains(out, "- profiler [infer (not linked)]") || strings.Contains(out, "team copy") {
		t.Fatalf("list_skills:\n%s", out)
	}
	if out = call("get_skill", map[string]any{"name": "profiler"}); !strings.Contains(out, "Steps for profiler") {
		t.Fatalf("get_skill team:\n%s", out)
	}
}

func TestMCPMultiMachineTools(t *testing.T) {
	var gotExec RemoteExecRequest
	var gotBatch BatchExecRequest
	var gotJob RemoteJobRequest
	var gotCopy CopyRequest
	var gotRead ReadRemoteFileRequest
	var gotList ListRemoteDirRequest
	var gotTag string
	svc := &Service{
		Sources: []Source{{"library", t.TempDir()}},
		ListMachines: func(_ context.Context, onlineOnly bool, tag string) (string, error) {
			gotTag = tag
			if onlineOnly {
				return "gpu-a  online  tags:gpu  ssh:direct\n", nil
			}
			return "gpu-a  online  tags:gpu  ssh:direct\nlaptop  offline\n", nil
		},
		RunOnMachine: func(_ context.Context, req RemoteExecRequest) (RemoteExecResult, error) {
			gotExec = req
			return RemoteExecResult{
				Machine:    req.Machine,
				Route:      "relay",
				Cwd:        "/work",
				ExitCode:   0,
				DurationMs: 42,
				Stdout:     "NVIDIA GeForce RTX 4090\n",
			}, nil
		},
		RunOnMachines: func(_ context.Context, req BatchExecRequest) (BatchExecResult, error) {
			gotBatch = req
			return BatchExecResult{
				Total:      2,
				Succeeded:  1,
				Failed:     1,
				DurationMs: 120,
				Results: []BatchExecItem{
					{Target: "gpu-a", Result: RemoteExecResult{Machine: "gpu-a", Route: "direct", ExitCode: 0, DurationMs: 50, Stdout: "ok\n"}},
					{Target: "gpu-b", Error: "offline"},
				},
			}, nil
		},
		RemoteJob: func(_ context.Context, req RemoteJobRequest) (string, error) {
			gotJob = req
			return "job_id: train-1\nstatus: running\n", nil
		},
		ReadRemoteFile: func(_ context.Context, req ReadRemoteFileRequest) (string, error) {
			gotRead = req
			return "1: hello\n2: world\n", nil
		},
		ListRemoteDir: func(_ context.Context, req ListRemoteDirRequest) (string, error) {
			gotList = req
			return "d  -  2026-01-01  src\nf  12  2026-01-01  README.md\n", nil
		},
		CopyBetweenMachines: func(_ context.Context, req CopyRequest) (string, error) {
			gotCopy = req
			return "copied ./a -> gpu-a:/tmp/a\n", nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := svc.New("test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 10 {
		t.Fatalf("tools: %d %v", len(tools.Tools), err)
	}
	call := func(name string, args map[string]any) string {
		t.Helper()
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || r.IsError {
			t.Fatalf("%s: %v %+v", name, err, r)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}

	out := call("list_machines", map[string]any{"online_only": true, "tag": "gpu"})
	if gotTag != "gpu" || !strings.Contains(out, "gpu-a") || strings.Contains(out, "laptop") {
		t.Fatalf("list_machines: tag=%q out=%s", gotTag, out)
	}
	out = call("run_on_machine", map[string]any{
		"machine":     "gpu-a",
		"command":     "nvidia-smi -L",
		"cwd":         "/work",
		"timeout_sec": 30,
		"env":         map[string]any{"CUDA_VISIBLE_DEVICES": "0"},
	})
	if gotExec.Machine != "gpu-a" || gotExec.Env["CUDA_VISIBLE_DEVICES"] != "0" || !strings.Contains(out, "NVIDIA GeForce RTX 4090") || !strings.Contains(out, "route: relay") {
		t.Fatalf("run_on_machine: %+v\n%s", gotExec, out)
	}
	out = call("run_on_machines", map[string]any{
		"machines":    []string{"gpu-a", "gpu-b"},
		"command":     "uptime",
		"concurrency": 2,
	})
	if len(gotBatch.Machines) != 2 || gotBatch.Concurrency != 2 || !strings.Contains(out, "1/2 succeeded, 1 failed") || !strings.Contains(out, "=== gpu-b [error] ===") {
		t.Fatalf("run_on_machines: %+v\n%s", gotBatch, out)
	}
	out = call("read_remote_file", map[string]any{
		"machine":    "gpu-a",
		"path":       "/work/train.log",
		"start_line": 1,
		"limit":      50,
	})
	if gotRead.Machine != "gpu-a" || gotRead.Path != "/work/train.log" || !strings.Contains(out, "1: hello") {
		t.Fatalf("read_remote_file: %+v\n%s", gotRead, out)
	}
	out = call("list_remote_dir", map[string]any{
		"machine": "gpu-a",
		"path":    "/work",
		"limit":   100,
	})
	if gotList.Machine != "gpu-a" || gotList.Path != "/work" || !strings.Contains(out, "README.md") {
		t.Fatalf("list_remote_dir: %+v\n%s", gotList, out)
	}
	out = call("remote_job", map[string]any{
		"machine": "gpu-a",
		"action":  "start",
		"job_id":  "train-1",
		"command": "python train.py",
	})
	if gotJob.Action != "start" || gotJob.JobID != "train-1" || !strings.Contains(out, "train-1") {
		t.Fatalf("remote_job: %+v\n%s", gotJob, out)
	}
	out = call("copy_between_machines", map[string]any{
		"source": "./a",
		"target": "gpu-a:/tmp/a",
		"force":  true,
	})
	if gotCopy.Source != "./a" || gotCopy.Target != "gpu-a:/tmp/a" || !gotCopy.Force || !strings.Contains(out, "copied") {
		t.Fatalf("copy_between_machines: %+v\n%s", gotCopy, out)
	}
}
