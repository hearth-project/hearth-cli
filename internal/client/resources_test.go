package client

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseLoadAvg(t *testing.T) {
	if got := parseLoadAvg("1.42 0.98 0.77 2/412 12345\n"); got != 1.42 {
		t.Fatalf("linux loadavg = %v, want 1.42", got)
	}
	if got := parseLoadAvg("{ 2.35 1.80 1.50 }\n"); got != 2.35 {
		t.Fatalf("darwin loadavg = %v, want 2.35", got)
	}
	if got := parseLoadAvg(""); got != 0 {
		t.Fatalf("empty loadavg = %v, want 0", got)
	}
}

func TestParseLinuxMeminfo(t *testing.T) {
	in := "MemTotal:       131072000 kB\nMemFree:         20480000 kB\nMemAvailable:    65536000 kB\n"
	tot, avail := parseLinuxMeminfo(in)
	if tot != 128000 || avail != 64000 {
		t.Fatalf("got total=%d avail=%d, want 128000/64000", tot, avail)
	}

	// Fallback when MemAvailable is absent.
	in2 := "MemTotal: 10240 kB\nMemFree: 2048 kB\nBuffers: 1024 kB\nCached: 3072 kB\n"
	tot2, avail2 := parseLinuxMeminfo(in2)
	if tot2 != 10 || avail2 != 6 {
		t.Fatalf("fallback got total=%d avail=%d, want 10/6", tot2, avail2)
	}
}

func TestParseDarwinVMStat(t *testing.T) {
	in := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 65536.\nPages active: 10000.\nPages inactive: 32768.\nPages speculative: 32768.\n"
	// (65536 + 32768 + 32768) * 16384 / 1048576 = 131072 * 16384 / 1048576 = 2048 MB
	if got := parseDarwinVMStatAvailMB(in); got != 2048 {
		t.Fatalf("darwin vm_stat avail = %d MB, want 2048", got)
	}
}

func TestParseNvidiaSMI(t *testing.T) {
	in := "0, NVIDIA GeForce RTX 4090, 45, 8192, 24564\n1, NVIDIA GeForce RTX 4090, 55, 16384, 24564\n"
	gpus := parseNvidiaSMI(in)
	if len(gpus) != 2 {
		t.Fatalf("len = %d, want 2", len(gpus))
	}
	if gpus[0].Index != 0 || gpus[0].Name != "NVIDIA GeForce RTX 4090" || gpus[0].UtilPct != 45 || gpus[0].MemUsedMB != 8192 || gpus[0].MemTotalMB != 24564 {
		t.Fatalf("gpu[0] = %+v", gpus[0])
	}
	if gpus[1].Index != 1 || gpus[1].UtilPct != 55 {
		t.Fatalf("gpu[1] = %+v", gpus[1])
	}
}

func TestFormatResourceMapAndStruct(t *testing.T) {
	snap := &ResourceSnapshot{
		CPUCores:    64,
		Load1:       2.5,
		MemTotalMB:  512 * 1024,
		MemAvailMB:  200 * 1024,
		DiskTotalGB: 1000,
		DiskFreeGB:  420,
		GPUs: []GPUMetric{
			{Index: 0, Name: "NVIDIA GeForce RTX 4090", UtilPct: 30, MemUsedMB: 8 * 1024, MemTotalMB: 24 * 1024},
			{Index: 1, Name: "NVIDIA GeForce RTX 4090", UtilPct: 50, MemUsedMB: 16 * 1024, MemTotalMB: 24 * 1024},
		},
	}
	gotStruct := FormatResources(snap)
	b, _ := json.Marshal(snap)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	gotMap := FormatResourceMap(m)
	if gotStruct != gotMap {
		t.Fatalf("FormatResources=%q != FormatResourceMap=%q", gotStruct, gotMap)
	}
	for _, want := range []string{"gpu:2@40%(24/48GB)", "cpu:64c/2.5", "mem:200/512GB", "disk:420GB"} {
		if !strings.Contains(gotMap, want) {
			t.Errorf("summary %q missing %q", gotMap, want)
		}
	}
}

func TestSampleResourcesLive(t *testing.T) {
	orig := resourceCmd
	defer func() { resourceCmd = orig }()
	resourceCmd = func(name string, args ...string) ([]byte, error) {
		if name == "nvidia-smi" {
			return []byte("0, NVIDIA GeForce RTX 4090, 12, 1024, 24564\n"), nil
		}
		return orig(name, args...)
	}
	snap := SampleResources(t.TempDir())
	if snap.CPUCores <= 0 || snap.SampledAt == 0 {
		t.Fatalf("unexpected snap: %+v", snap)
	}
	if len(snap.GPUs) != 1 || snap.GPUs[0].Name != "NVIDIA GeForce RTX 4090" {
		t.Fatalf("unexpected GPUs: %+v", snap.GPUs)
	}
	if snap.DiskTotalGB <= 0 {
		t.Fatalf("expected positive disk total: %+v", snap)
	}
}
