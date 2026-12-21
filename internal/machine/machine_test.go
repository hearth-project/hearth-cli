package machine

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestNormalizeGPU(t *testing.T) {
	for in, want := range map[string]string{
		"NVIDIA GeForce RTX 4090":       "rtx4090",
		"NVIDIA GeForce RTX 4080 SUPER": "rtx4080",
		"NVIDIA GeForce RTX 5090":       "rtx5090",
		"NVIDIA GeForce RTX 3090 Ti":    "rtx3090",
		"NVIDIA RTX 4070":               "rtx4070",
		"NVIDIA GeForce RTX 4060":       "rtx4060",
		"Custom Vendor GPU":             "custom-vendor-gpu",
	} {
		if got := NormalizeGPU(in); got != want {
			t.Errorf("%s: %q want %q", in, got, want)
		}
	}
}

func TestDetect(t *testing.T) {
	old := Detector
	defer func() { Detector = old }()
	Detector = func(string, ...string) ([]byte, error) {
		return []byte("NVIDIA GeForce RTX 4090\nNVIDIA GeForce RTX 4090\n"), nil
	}
	t.Setenv("HEARTH_LABELS", "prod, cluster-a")
	f := Detect()
	if f.GPU != "rtx4090" || f.GPUCount != 2 || len(f.Labels) != 2 || f.Labels[1] != "cluster-a" {
		t.Fatalf("%+v", f)
	}
	Detector = func(string, ...string) ([]byte, error) { return nil, errors.New("no nvidia-smi") }
	t.Setenv("HEARTH_MACHINE", `{"os":"darwin","arch":"arm64","gpu":"none"}`)
	if f := Detect(); f.OS != "darwin" || f.Arch != "aarch64" || f.GPU != "" {
		t.Fatalf("override %+v", f)
	}
	t.Setenv("HEARTH_MACHINE", `{"os":"linux","arch":"amd64"}`)
	if f := Detect(); f.OS != "linux" || f.Arch != "x86_64" || f.GPU != "" {
		t.Fatalf("linux override %+v", f)
	}
}

func TestMatching(t *testing.T) {
	rtx4090 := Facts{OS: "linux", Arch: "x86_64", GPU: "rtx4090", Hostname: "gpu-17", Labels: []string{"prod"}}
	rtx5090 := Facts{OS: "linux", Arch: "aarch64", GPU: "rtx5090"}
	mac := Facts{OS: "darwin", Arch: "aarch64", GPU: "apple"}
	cpu := Facts{OS: "linux", Arch: "x86_64"}
	cases := []struct {
		m    map[string]string
		want [4]bool // rtx4090, rtx5090, mac, cpu
	}{
		{map[string]string{"gpu": "rtx4090,rtx4080"}, [4]bool{true, false, false, false}},
		{map[string]string{"arch": "arm64"}, [4]bool{false, true, true, false}},
		{map[string]string{"os": "mac"}, [4]bool{false, false, true, false}},
		{map[string]string{"os": "linux", "gpu": "!none"}, [4]bool{true, true, false, false}},
		{map[string]string{"gpu": "none"}, [4]bool{false, false, false, true}},
		{map[string]string{"gpu": "rtx5*,rtx3*"}, [4]bool{false, true, false, false}},
		{map[string]string{"hostname": "gpu-*", "label": "prod"}, [4]bool{true, false, false, false}},
		{map[string]string{"os": "!darwin"}, [4]bool{true, true, false, true}},
		{nil, [4]bool{}},
	}
	for _, c := range cases {
		for i, f := range []Facts{rtx4090, rtx5090, mac, cpu} {
			if got := f.Matches(Profile{Name: "x", Match: c.m}); got != c.want[i] {
				t.Errorf("%v on %+v: %v", c.m, f, got)
			}
		}
	}
}

func TestFileRoundTripAndActive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "machines.toml")
	f := &File{}
	f.Set(Profile{Name: "rtx4090", Match: map[string]string{"gpu": "rtx4090"}, Workspace: "/mnt/ssd/$USER"})
	f.Set(Profile{Name: "mac", Match: map[string]string{"os": "darwin"}, Workspace: "~/work"})
	f.Set(Profile{Name: "special"})
	if err := f.Save(p); err != nil {
		t.Fatal(err)
	}
	g, err := Load(p)
	if err != nil || len(g.Profiles) != 3 || g.Profiles[0].Workspace != "/mnt/ssd/$USER" {
		t.Fatalf("%+v %v", g, err)
	}
	facts := Facts{OS: "linux", GPU: "rtx4090"}
	if n := Names(g.Active(facts, nil)); len(n) != 1 || n[0] != "rtx4090" {
		t.Fatal(n)
	}
	if n := Names(g.Active(facts, []string{"special", "rtx4090"})); len(n) != 2 || n[0] != "special" {
		t.Fatal(n)
	}
	bad := &File{Profiles: []Profile{{Name: "x", Match: map[string]string{"gpus": "rtx4090"}}}}
	if bad.Validate() == nil {
		t.Fatal("unknown key accepted")
	}
	if s := Suggest(Facts{OS: "linux", Arch: "x86_64", GPU: "rtx4090", GPUCount: 4, GPUName: "NVIDIA GeForce RTX 4090"}); s.Name != "rtx4090" || s.Match["gpu"] != "rtx4090" {
		t.Fatalf("%+v", s)
	}
	if s := Suggest(Facts{OS: "darwin", Arch: "aarch64", GPU: "apple"}); s.Name != "mac" {
		t.Fatalf("%+v", s)
	}
	if s := Suggest(Facts{OS: "linux", Arch: "aarch64"}); s.Name != "linux-aarch64" || !(Facts{OS: "linux", Arch: "aarch64"}).Matches(s) {
		t.Fatalf("%+v", s)
	}
}
