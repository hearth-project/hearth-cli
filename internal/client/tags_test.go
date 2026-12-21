package client

import (
	"slices"
	"strings"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/api"
)

func TestNormalizeTag(t *testing.T) {
	tag64 := "job:" + strings.Repeat("a", 60)
	if len(tag64) != 64 {
		t.Fatalf("test setup: len = %d, want 64", len(tag64))
	}
	tag65 := tag64 + "b"

	valid := []struct {
		in   string
		want string
	}{
		{"a", "a"},
		{"0", "0"},
		{"GPU", "gpu"},
		{"  cluster-a  ", "cluster-a"},
		{"job:train-4ad62073", "job:train-4ad62073"},
		{"role:prefill", "role:prefill"},
		{"Role:Decode_01.v2", "role:decode_01.v2"},
		{"ns:sub:key-1", "ns:sub:key-1"},
		{strings.Repeat("x", 33), strings.Repeat("x", 33)},
		{tag64, tag64},
	}
	for _, tc := range valid {
		got, err := NormalizeTag(tc.in)
		if err != nil {
			t.Errorf("NormalizeTag(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		":leading-colon",
		"-leading-dash",
		".leading-dot",
		"_leading-underscore",
		"has space",
		"bad!tag",
		"job/train",
		"user@host",
		tag65,
	}
	for _, in := range invalid {
		if got, err := NormalizeTag(in); err == nil {
			t.Errorf("NormalizeTag(%q) = %q, want error", in, got)
		}
	}
}

func TestDeviceTagsKeyValueAndLongLabels(t *testing.T) {
	home := t.TempDir()
	longJobTag := "job:train-" + strings.Repeat("0", 54) // 64 chars total
	dev := api.Device{
		ID:    "dev-ephemeral-1",
		Name:  "worker-01",
		Alias: "w01",
		Machine: map[string]any{
			"facts": map[string]any{
				"labels": []any{
					"Job:Train-4AD62073",
					"role:prefill",
					longJobTag,
					":invalid-leading-colon",
					"too-long-" + strings.Repeat("z", 60),
				},
			},
		},
	}

	got := DeviceTags(home, dev)
	want := []string{longJobTag, "job:train-4ad62073", "role:prefill"}
	if !slices.Equal(got, want) {
		t.Fatalf("DeviceTags = %v, want %v", got, want)
	}
	for _, tag := range []string{"JOB:TRAIN-4AD62073", "role:prefill", longJobTag} {
		if !HasTag(home, dev, tag) {
			t.Fatalf("HasTag(%q) = false, want true", tag)
		}
	}
	if HasTag(home, dev, ":invalid-leading-colon") {
		t.Fatal("HasTag accepted invalid tag")
	}

	// Persisted [ssh.tags] also accepts key:value tags and merges cleanly.
	saved, err := AddDeviceTags(home, dev.ID, []string{"role:decode,env:staging"})
	if err != nil {
		t.Fatalf("AddDeviceTags: %v", err)
	}
	if !slices.Equal(saved, []string{"env:staging", "role:decode"}) {
		t.Fatalf("saved = %v, want [env:staging role:decode]", saved)
	}
	if !HasTag(home, dev, "env:staging") || !HasTag(home, dev, "role:decode") || !HasTag(home, dev, "role:prefill") {
		t.Fatalf("merged tags missing expected entries: %v", DeviceTags(home, dev))
	}

	// Also verify []string labels in facts work (e.g. in-process structs).
	devStr := api.Device{
		ID: "dev-ephemeral-2",
		Machine: map[string]any{
			"facts": map[string]any{
				"labels": []string{"job:eval-99", "role:worker"},
			},
		},
	}
	if got := DeviceTags(home, devStr); !slices.Equal(got, []string{"job:eval-99", "role:worker"}) {
		t.Fatalf("DeviceTags([]string) = %v, want [job:eval-99 role:worker]", got)
	}
}

func TestDeviceTagsLifecycle(t *testing.T) {
	home := t.TempDir()
	dev := api.Device{
		ID:    "dev-1",
		Name:  "gpu-box-01",
		Alias: "gpu-a",
		Machine: map[string]any{
			"facts": map[string]any{
				"labels": []any{"cluster-a", "RTX4090"},
			},
		},
	}

	// Initially picks up $HEARTH_LABELS from facts.
	got := DeviceTags(home, dev)
	if !slices.Equal(got, []string{"cluster-a", "rtx4090"}) {
		t.Fatalf("initial tags = %v, want [cluster-a rtx4090]", got)
	}

	// Add tags (including comma-separated and mixed case).
	saved, err := AddDeviceTags(home, dev.ID, []string{"Train,GPU", "gpu"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved, []string{"gpu", "train"}) {
		t.Fatalf("saved = %v, want [gpu train]", saved)
	}
	if !HasTag(home, dev, "TRAIN") || !HasTag(home, dev, "cluster-a") {
		t.Fatalf("HasTag failed for device tags %v", DeviceTags(home, dev))
	}

	// Remove one tag.
	after, err := RemoveDeviceTags(home, dev.ID, []string{"train"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(after, []string{"gpu"}) {
		t.Fatalf("after remove = %v, want [gpu]", after)
	}

	// Invalid tag rejected.
	if _, err := AddDeviceTags(home, dev.ID, []string{"bad tag!"}); err == nil {
		t.Fatal("expected error for invalid tag")
	}
}
