package library

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Finding is a likely secret found before upload.
type Finding struct {
	File string
	Line int
	Rule string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.Rule) }

var secretRules = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private key", regexp.MustCompile(`-----BEGIN ([A-Z]+ )?PRIVATE KEY-----`)},
	{"AWS access key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(ghp|gho|ghs|ghu)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{40,}`)},
	{"OpenAI-style API key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{32,}`)},
	{"Slack token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
	{"bearer token", regexp.MustCompile(`(?i)\bauthorization:\s*bearer\s+[A-Za-z0-9._~+/=-]{20,}`)},
	// key = value with a concrete-looking value (not a placeholder).
	{"credential assignment", regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api[_-]?key|access[_-]?key)\b["']?\s*[:=]\s*["']?([A-Za-z0-9+/_.=-]{16,})`)},
	// Cloud CLI credential files: `ak = ...` / `sk = ...` (BOS, OSS, COS),
	// aws_secret_access_key, client_secret.
	{"access key pair", regexp.MustCompile(`(?i)^\s*["']?(ak|sk|access_?key_?id|secret_?access_?key|aws_secret_access_key|client_?secret)["']?\s*[:=]\s*["']?([A-Za-z0-9+/_.=-]{16,})`)},
}

// credentialName: files whose name says they hold a credential, whatever
// their content (binary keystores included).
func credentialName(name string) bool {
	n := strings.ToLower(name)
	switch n {
	case "credentials", "credentials.json", "credentials.ini", ".netrc", "netrc", "auth.json", "token", "token.json", ".git-credentials":
		return true
	}
	for _, suf := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore"} {
		if strings.HasSuffix(n, suf) {
			return true
		}
	}
	return strings.HasPrefix(n, "id_rsa") || strings.HasPrefix(n, "id_ed25519") || strings.HasPrefix(n, "id_ecdsa")
}

// ScanSecrets looks for likely credentials in text files under root. A line
// containing "hearth:allow-secret" is ignored (for documented examples).
func ScanSecrets(root string) ([]Finding, error) {
	return ScanSecretsExcluding(root)
}

// ScanSecretsExcluding behaves like ScanSecrets while skipping the given
// top-level directories directly under root.
func ScanSecretsExcluding(root string, skipTopDirs ...string) ([]Finding, error) {
	var out []Finding
	skip := make(map[string]bool, len(skipTopDirs))
	for _, name := range skipTopDirs {
		if name != "" {
			skip[name] = true
		}
	}
	// A skill (or the skills dir): files only the owner may read are
	// credentials by intent. Elsewhere in the library (config, profiles)
	// Hearth itself writes 0600 files.
	_, err := os.Stat(filepath.Join(root, "SKILL.md"))
	skillTree := err == nil || filepath.Base(root) == "skills"
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if p != root {
				if strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				if len(skip) > 0 && filepath.Dir(p) == root && skip[d.Name()] {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		// By name, or private by intent (only the owner may read it). Mode
		// alone is not enough: Hearth restores ordinary files as 0600, so a
		// source file or asset must not become a credential just because
		// of the permissions it got from another machine.
		inSkill := skillTree || strings.HasPrefix(filepath.ToSlash(rel), "skills/")
		// SKILL.md is the skill's own text: judged by content only (tools
		// such as codex-mixin install theirs owner-only).
		private := false
		if inSkill && d.Name() != "SKILL.md" {
			if info, err := d.Info(); err == nil && info.Mode().Perm()&0o077 == 0 {
				private = !ordinarySkillFile(p, d.Name())
			}
		}
		if credentialName(d.Name()) || private {
			out = append(out, Finding{File: rel, Rule: "credential file"})
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.IndexByte(b, 0) >= 0 {
			return nil // binary
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for n := 1; sc.Scan(); n++ {
			// ${secret:NAME} references are the intended way to mention a secret.
			line := secretRef.ReplaceAllString(sc.Text(), "${}")
			if strings.Contains(line, "hearth:allow-secret") {
				continue
			}
			for _, r := range secretRules {
				idx := r.re.FindStringSubmatchIndex(line)
				if idx == nil {
					continue
				}
				vs, ve := idx[len(idx)-2], idx[len(idx)-1]
				if placeholder(line[vs:ve]) || codeExpr(line, ve) {
					continue
				}
				out = append(out, Finding{File: rel, Line: n, Rule: r.name})
				break
			}
		}
		return nil
	})
	return out, err
}

// ordinarySkillFile recognizes source and assets that can be owner-only after
// restoration. Media must match its filename extension.
func ordinarySkillFile(path, name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".py", ".sh", ".bash", ".zsh", ".fish", ".js", ".mjs", ".cjs", ".ts",
		".tsx", ".go", ".rs", ".java", ".kt", ".c", ".h", ".cc", ".cpp", ".hpp",
		".cs", ".rb", ".pl", ".php", ".lua", ".r", ".swift", ".html", ".css",
		".scss", ".xml", ".svg", ".sql", ".md", ".mdx", ".txt", ".yaml", ".yml", ".json",
		".jsonl", ".pyc", ".pyo", ".ipynb":
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	switch ext {
	case ".png", ".webp", ".wav":
		var header [512]byte
		n, _ := io.ReadFull(f, header[:])
		mime := http.DetectContentType(header[:n])
		return ext == ".png" && mime == "image/png" ||
			ext == ".webp" && mime == "image/webp" ||
			ext == ".wav" && mime == "audio/wave"
	}
	var b [2]byte
	n, _ := io.ReadFull(f, b[:])
	return n == 2 && b[0] == '#' && b[1] == '!'
}

// codeExpr reports whether the matched value is followed by a call or
// attribute access, i.e. `token = get_token(...)` rather than a literal.
func codeExpr(line string, end int) bool {
	rest := strings.TrimLeft(line[end:], " ")
	return strings.HasPrefix(rest, "(") || strings.HasPrefix(rest, "[")
}

var secretRef = regexp.MustCompile(`\$\{secret:[^}]*\}`)

// placeholder filters obvious non-secrets such as env var references.
func placeholder(v string) bool {
	l := strings.ToLower(v)
	for _, s := range []string{"your", "example", "xxxx", "placeholder", "changeme", "redacted", "<", "${", "$("} {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

// SecretInText reports whether a line of text looks like it holds a
// credential (the rules ScanSecrets uses), e.g. before it is indexed.
func SecretInText(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		line = secretRef.ReplaceAllString(line, "${}")
		if strings.Contains(line, "hearth:allow-secret") {
			continue
		}
		for _, r := range secretRules {
			idx := r.re.FindStringSubmatchIndex(line)
			if idx == nil {
				continue
			}
			vs, ve := idx[len(idx)-2], idx[len(idx)-1]
			if vs >= 0 && (placeholder(line[vs:ve]) || codeExpr(line, ve)) {
				continue
			}
			return true
		}
	}
	return false
}
