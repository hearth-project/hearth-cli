package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsDarwinTCCProtectedPath(t *testing.T) {
	home := "/Users/alice"

	protected := []string{
		"/Users/alice/Documents",
		"/Users/alice/Documents/project",
		"/Users/alice/documents/SubDir/file.txt",
		"~/Documents/report.pdf",
		"/Users/alice/Desktop",
		"/Users/alice/Desktop/notes",
		"~/Desktop",
		"/Users/alice/Downloads",
		"/Users/alice/Downloads/archive.tar.gz",
		"/Users/alice/Movies",
		"/Users/alice/Movies/clip.mov",
		"/Users/alice/Pictures",
		"/Users/alice/Pictures/shot.png",
		"/Users/alice/Music",
		"/Users/alice/Music/track.mp3",
		"/Users/alice/Library/Mobile Documents",
		"/Users/alice/Library/Mobile Documents/com~apple~CloudDocs/doc.md",
		"/Volumes",
		"/Volumes/ExternalSSD",
		"/Volumes/ExternalSSD/repo",
		"/private/Volumes/NAS/share",
	}
	for _, p := range protected {
		if !IsDarwinTCCProtectedPath(p, home) {
			t.Errorf("IsDarwinTCCProtectedPath(%q, %q) = false, want true", p, home)
		}
	}

	allowed := []string{
		"",
		"/Users/alice",
		"/Users/alice/.hearth",
		"/Users/alice/.hearth/library/skills",
		"/Users/alice/.codex",
		"/Users/alice/.codex/skills",
		"/Users/alice/.claude",
		"/Users/alice/.gemini/antigravity",
		"/Users/alice/.agents/skills",
		"/Users/alice/.baidu-cx",
		"/Users/alice/.comate",
		"/Users/alice/Documents2/project",
		"/Users/alice/Desktop-backup",
		"/Users/alice/Library/Caches/hearth",
		"/Users/alice/code/hearth-cli",
		"/tmp/hearth-test",
		"/var/folders/xx/yy/T/test",
		"/Volumes2/disk",
	}
	for _, p := range allowed {
		if IsDarwinTCCProtectedPath(p, home) {
			t.Errorf("IsDarwinTCCProtectedPath(%q, %q) = true, want false", p, home)
		}
	}
}

func TestResolvesToDarwinTCCProtectedPathSymlinkEscape(t *testing.T) {
	fakeHome := t.TempDir()
	codexSkills := filepath.Join(fakeHome, ".codex", "skills")
	if err := os.MkdirAll(codexSkills, 0o755); err != nil {
		t.Fatal(err)
	}

	// Symlink pointing into ~/Documents/secret-skill (target doesn't even need to exist —
	// detection must be purely lexical via Readlink without stat'ing the target!).
	escapeLink := filepath.Join(codexSkills, "escape-skill")
	if err := os.Symlink(filepath.Join(fakeHome, "Documents", "secret-skill"), escapeLink); err != nil {
		t.Fatal(err)
	}
	if !ResolvesToDarwinTCCProtectedPath(escapeLink, fakeHome) {
		t.Fatalf("expected symlink %q -> ~/Documents/... to be classified as TCC-protected", escapeLink)
	}

	// Relative symlink chain: ~/.codex/skills/rel-escape -> ../../Desktop/proj
	relEscape := filepath.Join(codexSkills, "rel-escape")
	if err := os.Symlink(filepath.Join("..", "..", "Desktop", "proj"), relEscape); err != nil {
		t.Fatal(err)
	}
	if !ResolvesToDarwinTCCProtectedPath(relEscape, fakeHome) {
		t.Fatalf("expected relative symlink %q -> ~/Desktop/... to be classified as TCC-protected", relEscape)
	}

	// Safe symlink inside ~/.hearth/library/skills/good -> allowed.
	safeTarget := filepath.Join(fakeHome, ".hearth", "library", "skills", "good")
	if err := os.MkdirAll(safeTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	safeLink := filepath.Join(codexSkills, "good")
	if err := os.Symlink(safeTarget, safeLink); err != nil {
		t.Fatal(err)
	}
	if ResolvesToDarwinTCCProtectedPath(safeLink, fakeHome) {
		t.Fatalf("expected safe symlink %q -> ~/.hearth/... to be allowed", safeLink)
	}
}
