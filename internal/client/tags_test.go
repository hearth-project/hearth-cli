package client

import (
	"slices"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/api"
)

func TestDeviceTagsLifecycle(t *testing.T) {
	home := t.TempDir()
	dev := api.Device{
		ID:    "dev-1",
		Name:  "gpu-box-01",
		Alias: "gpu-a",
		Machine: map[string]any{
			"facts": map[string]any{
				"labels": []any{"cluster-a", "H800"},
			},
		},
	}

	// Initially picks up $HEARTH_LABELS from facts.
	got := DeviceTags(home, dev)
	if !slices.Equal(got, []string{"cluster-a", "h800"}) {
		t.Fatalf("initial tags = %v, want [cluster-a h800]", got)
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
