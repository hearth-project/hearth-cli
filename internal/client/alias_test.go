package client

import "testing"

func TestMachineAlias(t *testing.T) {
	for _, c := range []struct {
		name  string
		facts map[string]any
		want  string
	}{
		{"edge-gpu-e05-13.example.com", map[string]any{"os": "linux", "arch": "aarch64", "gpu": "rtx4090"}, "edge-gpu-e05-13"},
		{"dc1-gpu-k8s-4090-0399.dc1.example.com", map[string]any{"os": "linux", "arch": "x86_64", "gpu": "rtx4090"}, "dc1-gpu-k8s-4090-0399"},
		{"10.0.0.7", map[string]any{"os": "linux", "arch": "x86_64", "gpu": "rtx4080"}, "10-0-0-7"},
		{"node-rtx4090-12", map[string]any{"os": "linux", "gpu": "rtx4090"}, "node-rtx4090-12"},
		{"MacBook-Pro-2.local", map[string]any{"os": "darwin", "arch": "aarch64", "gpu": "apple"}, "macbook-pro-2"},
		{"build-box", map[string]any{"os": "linux", "arch": "x86_64"}, "build-box"},
		{"pi-3", map[string]any{"os": "linux", "arch": "aarch64"}, "pi-3"},
		{"rtx5090-node-1", map[string]any{"os": "linux", "gpu": "rtx5090"}, "rtx5090-node-1"},
	} {
		if got := MachineAlias(c.name, c.facts); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	a := MachineAliases(t.TempDir(), []string{"aaaaaaaa1", "bbbbbbbb2"}, []string{"x.a", "x.b"}, []map[string]any{{}, {}})
	if a[0] == a[1] {
		t.Fatalf("not unique: %v", a)
	}
}
