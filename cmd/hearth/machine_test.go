package main

import "testing"

func TestFilterEnvDropsRetiredToolChecks(t *testing.T) {
	legacy := map[string]any{
		"status": "warn",
		"problems": []any{
			map[string]any{"code": "missing", "level": "warn", "tool": "codex-mixin"},
			map[string]any{"code": "missing", "level": "warn", "tool": "codex"},
			map[string]any{"code": "outdated", "level": "warn", "tool": "claude", "have": "2.1.322", "latest": "2.1.336"},
			map[string]any{"code": "integration", "level": "warn", "tool": "claude"},
			map[string]any{"code": "node", "level": "warn", "tool": "node", "have": "18.0.0"},
			map[string]any{"code": "steps", "level": "warn", "behind": float64(1)},
			map[string]any{"code": "no_login", "level": "error", "tool": "codex"},
			map[string]any{"code": "bypass", "level": "error", "tool": "codex"},
			map[string]any{"code": "unreachable", "level": "error", "tool": "codex"},
		},
	}
	st, probs := filterEnv(legacy)
	if st != "ok" || len(probs) != 0 {
		t.Fatalf("expected ok with no problems, got status=%q probs=%+v", st, probs)
	}
	if got := envSummary(legacy); got != "ok" {
		t.Fatalf("envSummary = %q, want ok", got)
	}

	mixed := map[string]any{
		"status": "error",
		"problems": []any{
			map[string]any{"code": "missing", "level": "warn", "tool": "codex"},
			map[string]any{"code": "ssh_down", "level": "error", "tool": "ssh", "detail": "sshd not running"},
		},
	}
	st, probs = filterEnv(mixed)
	if st != "error" || len(probs) != 1 || probs[0]["code"] != "ssh_down" {
		t.Fatalf("expected ssh_down error only, got status=%q probs=%+v", st, probs)
	}
	if got := envSummary(mixed); got != "remote ssh does not work: sshd not running" {
		t.Fatalf("envSummary = %q", got)
	}
}

func TestMachineTagHasNoPushFlag(t *testing.T) {
	cmd, _, err := machineCmd().Find([]string{"tag"})
	if err != nil {
		t.Fatalf("find machine tag: %v", err)
	}
	f := cmd.Flags().Lookup("no-push")
	if f == nil {
		t.Fatal("machine tag missing --no-push flag")
	}
	if f.DefValue != "false" {
		t.Fatalf("--no-push default = %q, want false", f.DefValue)
	}
}
