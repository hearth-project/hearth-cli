package client

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/library"
)

var tagRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)

// NormalizeTag cleans and validates a machine tag.
func NormalizeTag(s string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	if !tagRE.MatchString(t) {
		return "", fmt.Errorf("invalid tag %q (use 1-64 lowercase letters, digits, ., _, :, -)", s)
	}
	return t, nil
}

// DeviceTags returns the sorted, deduplicated tags for a device by merging
// synced [ssh.tags] entries (matched by device ID, alias, or name) with any
// machine labels reported via $HEARTH_LABELS.
func DeviceTags(home string, d api.Device) []string {
	seen := map[string]bool{}
	add := func(raw string) {
		if t, err := NormalizeTag(raw); err == nil {
			seen[t] = true
		}
	}
	if c, err := UserConfig(home); err == nil && c.SSH != nil && len(c.SSH.Tags) > 0 {
		for _, key := range []string{d.ID, d.Alias, d.Name} {
			if key == "" {
				continue
			}
			for _, t := range c.SSH.Tags[key] {
				add(t)
			}
		}
	}
	if f, ok := d.Machine["facts"].(map[string]any); ok {
		switch labels := f["labels"].(type) {
		case []any:
			for _, l := range labels {
				if s, ok := l.(string); ok {
					add(s)
				}
			}
		case []string:
			for _, s := range labels {
				add(s)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// HasTag reports whether a device carries the given tag (case-insensitive).
func HasTag(home string, d api.Device, tag string) bool {
	want, err := NormalizeTag(tag)
	if err != nil {
		return false
	}
	return slices.Contains(DeviceTags(home, d), want)
}

// SetDeviceTags replaces the configured tags for deviceID in [ssh.tags].
// Passing an empty slice removes the device's entry.
func SetDeviceTags(home, deviceID string, tags []string) ([]string, error) {
	defer lockLibrary(home)()
	return setDeviceTagsLocked(home, deviceID, tags)
}

func setDeviceTagsLocked(home, deviceID string, tags []string) ([]string, error) {
	clean, err := normalizeTagList(tags)
	if err != nil {
		return nil, err
	}
	c, err := UserConfig(home)
	if err != nil {
		return nil, err
	}
	if c.SSH == nil {
		c.SSH = &library.SSHConfig{}
	}
	if c.SSH.Tags == nil {
		c.SSH.Tags = map[string][]string{}
	}
	if len(clean) == 0 {
		delete(c.SSH.Tags, deviceID)
	} else {
		c.SSH.Tags[deviceID] = clean
	}
	return clean, SaveUserConfig(home, c)
}

// AddDeviceTags merges new tags into deviceID's entry in [ssh.tags].
func AddDeviceTags(home, deviceID string, tags []string) ([]string, error) {
	add, err := normalizeTagList(tags)
	if err != nil {
		return nil, err
	}
	defer lockLibrary(home)()
	c, err := UserConfig(home)
	if err != nil {
		return nil, err
	}
	var cur []string
	if c.SSH != nil {
		cur = append(cur, c.SSH.Tags[deviceID]...)
	}
	cur = append(cur, add...)
	return setDeviceTagsLocked(home, deviceID, cur)
}

// RemoveDeviceTags removes tags from deviceID's entry in [ssh.tags].
func RemoveDeviceTags(home, deviceID string, tags []string) ([]string, error) {
	rm, err := normalizeTagList(tags)
	if err != nil {
		return nil, err
	}
	rmSet := map[string]bool{}
	for _, t := range rm {
		rmSet[t] = true
	}
	defer lockLibrary(home)()
	c, err := UserConfig(home)
	if err != nil {
		return nil, err
	}
	var keep []string
	if c.SSH != nil {
		for _, t := range c.SSH.Tags[deviceID] {
			if norm, err := NormalizeTag(t); err == nil && !rmSet[norm] {
				keep = append(keep, norm)
			}
		}
	}
	return setDeviceTagsLocked(home, deviceID, keep)
}

func normalizeTagList(tags []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, raw := range tags {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			t, err := NormalizeTag(part)
			if err != nil {
				return nil, err
			}
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}
