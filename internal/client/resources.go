package client

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hearth-project/hearth-cli/internal/paths"
)

// GPUMetric is a lightweight point-in-time snapshot of one GPU.
type GPUMetric struct {
	Index      int    `json:"index"`
	Name       string `json:"name,omitempty"`
	UtilPct    int    `json:"util_pct"`
	MemUsedMB  int    `json:"mem_used_mb"`
	MemTotalMB int    `json:"mem_total_mb"`
}

// ResourceSnapshot captures dynamic host resource utilization for heartbeats
// and multi-machine scheduling decisions. Never contains secrets or user data.
type ResourceSnapshot struct {
	CPUCores    int         `json:"cpu_cores,omitempty"`
	Load1       float64     `json:"load1,omitempty"`
	MemTotalMB  int64       `json:"mem_total_mb,omitempty"`
	MemAvailMB  int64       `json:"mem_avail_mb,omitempty"`
	DiskPath    string      `json:"disk_path,omitempty"`
	DiskTotalGB float64     `json:"disk_total_gb,omitempty"`
	DiskFreeGB  float64     `json:"disk_free_gb,omitempty"`
	GPUs        []GPUMetric `json:"gpus,omitempty"`
	SampledAt   int64       `json:"sampled_at,omitempty"`
}

// resourceCmd runs a short-lived local probe command (replaced in tests).
var resourceCmd = func(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

// SampleResources collects a lightweight CPU/RAM/disk/GPU snapshot for this
// machine. All probes are best-effort and bounded by short timeouts.
func SampleResources(home string) *ResourceSnapshot {
	snap := &ResourceSnapshot{
		CPUCores:  runtime.NumCPU(),
		SampledAt: time.Now().Unix(),
	}
	snap.Load1 = sampleLoad1()
	snap.MemTotalMB, snap.MemAvailMB = sampleMemoryMB()

	diskPath := WorkspaceOf(home)
	if diskPath == "" || (paths.BackgroundTCCGuarded() && paths.ResolvesToTCCProtectedPath(diskPath)) {
		diskPath, _ = os.UserHomeDir()
	}
	if diskPath == "" {
		diskPath = "/"
	}
	if totalGB, freeGB, ok := sampleDiskGB(diskPath); ok {
		snap.DiskPath = diskPath
		snap.DiskTotalGB = totalGB
		snap.DiskFreeGB = freeGB
	}

	if out, err := resourceCmd("nvidia-smi", "--query-gpu=index,name,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits"); err == nil {
		snap.GPUs = parseNvidiaSMI(string(out))
	}
	return snap
}

func sampleLoad1() float64 {
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/loadavg"); err == nil {
			return parseLoadAvg(string(b))
		}
	}
	if runtime.GOOS == "darwin" {
		if out, err := resourceCmd("sysctl", "-n", "vm.loadavg"); err == nil {
			return parseLoadAvg(string(out))
		}
	}
	return 0
}

func parseLoadAvg(s string) float64 {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func sampleMemoryMB() (totalMB, availMB int64) {
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/meminfo"); err == nil {
			return parseLinuxMeminfo(string(b))
		}
	}
	if runtime.GOOS == "darwin" {
		if out, err := resourceCmd("sysctl", "-n", "hw.memsize"); err == nil {
			if bytesVal, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil && bytesVal > 0 {
				totalMB = bytesVal / (1024 * 1024)
			}
		}
		if out, err := resourceCmd("vm_stat"); err == nil {
			availMB = parseDarwinVMStatAvailMB(string(out))
		}
	}
	return totalMB, availMB
}

func parseLinuxMeminfo(s string) (totalMB, availMB int64) {
	var totalKB, availKB, freeKB, buffersKB, cachedKB int64
	hasAvail := false
	for _, line := range strings.Split(s, "\n") {
		k, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		val, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(k) {
		case "MemTotal":
			totalKB = val
		case "MemAvailable":
			availKB = val
			hasAvail = true
		case "MemFree":
			freeKB = val
		case "Buffers":
			buffersKB = val
		case "Cached":
			cachedKB = val
		}
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	return totalKB / 1024, availKB / 1024
}

func parseDarwinVMStatAvailMB(s string) int64 {
	var pageSize int64 = 4096
	var freePages, inactivePages, speculativePages int64
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "page size of") {
			for _, f := range strings.Fields(line) {
				if n, err := strconv.ParseInt(f, 10, 64); err == nil && n > 0 {
					pageSize = n
					break
				}
			}
			continue
		}
		k, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), "."), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Pages free":
			freePages = n
		case "Pages inactive":
			inactivePages = n
		case "Pages speculative":
			speculativePages = n
		}
	}
	return (freePages + inactivePages + speculativePages) * pageSize / (1024 * 1024)
}

func sampleDiskGB(path string) (totalGB, freeGB float64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	bsize := float64(st.Bsize)
	if bsize <= 0 {
		return 0, 0, false
	}
	const gb = 1024 * 1024 * 1024
	total := float64(st.Blocks) * bsize / gb
	free := float64(st.Bavail) * bsize / gb
	return math.Round(total*10) / 10, math.Round(free*10) / 10, true
}

func parseNvidiaSMI(out string) []GPUMetric {
	var gpus []GPUMetric
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 5 {
			continue
		}
		idx, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		name := strings.TrimSpace(parts[1])
		util, err2 := strconv.Atoi(strings.TrimSpace(parts[2]))
		used, err3 := strconv.Atoi(strings.TrimSpace(parts[3]))
		total, err4 := strconv.Atoi(strings.TrimSpace(parts[4]))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		gpus = append(gpus, GPUMetric{
			Index:      idx,
			Name:       name,
			UtilPct:    util,
			MemUsedMB:  used,
			MemTotalMB: total,
		})
	}
	return gpus
}

// FormatResourceMap renders a health["resources"] map (from JSON API responses)
// into a compact single-line summary for CLI tables and MCP output.
func FormatResourceMap(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return ""
	}
	num := func(k string) float64 {
		v, _ := m[k].(float64)
		return v
	}
	var parts []string
	if gpus, ok := m["gpus"].([]any); ok && len(gpus) > 0 {
		var utilSum, usedMB, totalMB float64
		for _, g := range gpus {
			gm, _ := g.(map[string]any)
			if gm == nil {
				continue
			}
			if u, ok := gm["util_pct"].(float64); ok {
				utilSum += u
			}
			if u, ok := gm["mem_used_mb"].(float64); ok {
				usedMB += u
			}
			if t, ok := gm["mem_total_mb"].(float64); ok {
				totalMB += t
			}
		}
		avgUtil := int(math.Round(utilSum / float64(len(gpus))))
		parts = append(parts, fmt.Sprintf("gpu:%d@%d%%(%.0f/%.0fGB)", len(gpus), avgUtil, usedMB/1024, totalMB/1024))
	}
	if cores := int(num("cpu_cores")); cores > 0 {
		if l1 := num("load1"); l1 > 0 {
			parts = append(parts, fmt.Sprintf("cpu:%dc/%.1f", cores, l1))
		} else {
			parts = append(parts, fmt.Sprintf("cpu:%dc", cores))
		}
	}
	if totalMB := num("mem_total_mb"); totalMB > 0 {
		availMB := num("mem_avail_mb")
		parts = append(parts, fmt.Sprintf("mem:%.0f/%.0fGB", availMB/1024, totalMB/1024))
	}
	if freeGB := num("disk_free_gb"); freeGB > 0 {
		parts = append(parts, fmt.Sprintf("disk:%.0fGB", freeGB))
	}
	return strings.Join(parts, " ")
}

// FormatResources renders a typed ResourceSnapshot using the same format as FormatResourceMap.
func FormatResources(s *ResourceSnapshot) string {
	if s == nil {
		return ""
	}
	var parts []string
	if len(s.GPUs) > 0 {
		var utilSum, usedMB, totalMB int
		for _, g := range s.GPUs {
			utilSum += g.UtilPct
			usedMB += g.MemUsedMB
			totalMB += g.MemTotalMB
		}
		avgUtil := int(math.Round(float64(utilSum) / float64(len(s.GPUs))))
		parts = append(parts, fmt.Sprintf("gpu:%d@%d%%(%.0f/%.0fGB)", len(s.GPUs), avgUtil, float64(usedMB)/1024, float64(totalMB)/1024))
	}
	if s.CPUCores > 0 {
		if s.Load1 > 0 {
			parts = append(parts, fmt.Sprintf("cpu:%dc/%.1f", s.CPUCores, s.Load1))
		} else {
			parts = append(parts, fmt.Sprintf("cpu:%dc", s.CPUCores))
		}
	}
	if s.MemTotalMB > 0 {
		parts = append(parts, fmt.Sprintf("mem:%.0f/%.0fGB", float64(s.MemAvailMB)/1024, float64(s.MemTotalMB)/1024))
	}
	if s.DiskFreeGB > 0 {
		parts = append(parts, fmt.Sprintf("disk:%.0fGB", s.DiskFreeGB))
	}
	return strings.Join(parts, " ")
}
