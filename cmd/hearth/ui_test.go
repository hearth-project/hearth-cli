package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestDisplayWidth(t *testing.T) {
	if got := dispWidth("ab千帆"); got != 6 {
		t.Fatalf("dispWidth = %d, want 6", got)
	}
	if got := truncW("千帆的压测工具可以看到吗", 9); dispWidth(got) > 9 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncW = %q (%d columns)", got, dispWidth(got))
	}
	if got := truncW("short", 9); got != "short" {
		t.Fatalf("truncW short = %q", got)
	}
}

func TestTableAlignsWideText(t *testing.T) {
	tb := &table{}
	tb.add("中文标题", "x")
	tb.add("ab", "y")
	var b bytes.Buffer
	tb.write(&b)
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if dispWidth(lines[0][:strings.LastIndex(lines[0], "x")]) != dispWidth(lines[1][:strings.LastIndex(lines[1], "y")]) {
		t.Fatalf("columns not aligned:\n%s", b.String())
	}
}

func TestShortHost(t *testing.T) {
	for in, want := range map[string]string{"gpu-01.dc.example.com": "gpu-01", "10.0.0.1": "10.0.0.1", "laptop": "laptop"} {
		if got := shortHost(in); got != want {
			t.Errorf("shortHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParsePick(t *testing.T) {
	idx, mode, err := parsePick("1 3, 5-6\n", 8)
	if err != nil || mode != "pick" || !reflect.DeepEqual(idx, []int{0, 2, 4, 5}) {
		t.Fatalf("parsePick = %v %q %v", idx, mode, err)
	}
	for in, want := range map[string]string{"": "default", "a": "all", "q": "cancel"} {
		if _, mode, _ := parsePick(in, 3); mode != want {
			t.Errorf("parsePick(%q) mode %q, want %q", in, mode, want)
		}
	}
	for _, bad := range []string{"0", "9", "x", "3-1"} {
		if _, _, err := parsePick(bad, 8); err == nil {
			t.Errorf("parsePick(%q) accepted", bad)
		}
	}
}
