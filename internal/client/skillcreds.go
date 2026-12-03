package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/library"
)

// Credentials a skill keeps outside its directory (an auth file in
// ~/.config, a token cache) are declared in its SKILL.md front matter
// (metadata.hearth.credentials, see library.SkillCredentials). Encrypted
// secrets named skill.<skill>.<file> are restored on demand by
// `hearth secret use <skill>` and the MCP tool prepare_credentials.

const skillSecretPrefix = "skill."

// skillOfSecret is the skill a skill.<skill>.<file> secret belongs to.
func skillOfSecret(name string) string {
	rest, ok := strings.CutPrefix(name, skillSecretPrefix)
	if !ok {
		return ""
	}
	s, _, _ := strings.Cut(rest, ".")
	return s
}

// SkillCredentialDecl is one skill's declared credential files.
type SkillCredentialDecl struct {
	Skill string
	Paths []string // as declared
}

// SkillCredentialDecls lists the skills of the library that declare
// credential files.
func (e *Engine) SkillCredentialDecls() []SkillCredentialDecl {
	c, err := (library.Library{Root: LibraryDir(e.Home)}).Load()
	if err != nil {
		return nil
	}
	var out []SkillCredentialDecl
	for _, s := range c.Skills {
		b, err := os.ReadFile(filepath.Join(s.Dir, "SKILL.md"))
		if err != nil {
			continue
		}
		if ps := library.SkillCredentials(b); len(ps) > 0 {
			out = append(out, SkillCredentialDecl{Skill: s.Name, Paths: ps})
		}
	}
	return out
}

// missingSkillCredentials explains, for a skill that declares credential
// files none of which is stored, what to do; "" when it declares none.
func (e *Engine) missingSkillCredentials(skill string) string {
	for _, d := range e.SkillCredentialDecls() {
		if d.Skill == skill {
			return fmt.Sprintf("skill %s needs %s, not stored as a secret yet: store it with `hearth secret set skill.%s.<name> --from-file <path> --to <path>`",
				skill, strings.Join(d.Paths, ", "), skill)
		}
	}
	return ""
}
