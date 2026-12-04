package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hearth-project/hearth-cli/internal/library"
)

// One encrypted record per skill. Replacing its complete list is atomic and
// rotating a referenced secret does not require rebinding it.
const skillBindingPrefix = "hearth.binding."

func usableCredential(s Secret) bool {
	return !strings.HasPrefix(s.Name, "hearth.") && (s.RestoreTo != "" ||
		(IsEnvName(s.Name) && !bytes.ContainsAny(s.Value, "\x00\n")))
}

func (e *Engine) BindSkill(skill string, names []string) error {
	if !library.ValidName(skill) {
		return fmt.Errorf("invalid skill name %q", skill)
	}
	if len(names) == 0 {
		return e.DeleteSecret(skillBindingPrefix + skill)
	}
	names = slices.Clone(names)
	slices.Sort(names)
	names = slices.Compact(names)
	for _, name := range names {
		s, err := e.Secret(name)
		if err != nil {
			return err
		}
		if !usableCredential(s) {
			return fmt.Errorf("%s is not an available file or environment credential", name)
		}
	}
	b, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return e.SetSecret(Secret{Name: skillBindingPrefix + skill, Value: b})
}

// PrepareSkill resolves only the credentials explicitly bound to this skill. Validate all references before creating any files.
func (e *Engine) PrepareSkill(skill string, ttl time.Duration) ([]CredUse, []string, error) {
	return e.prepareSkill(skill, ttl, false)
}

// RunWithSkill holds temporary files until the last overlapping run finishes.
func (e *Engine) RunWithSkill(skill string, run func([]string) error) error {
	uses, env, err := e.prepareSkill(skill, 12*time.Hour, true)
	if err == nil {
		err = run(env)
	}
	paths := map[string]bool{}
	for _, u := range uses {
		if u.Path != "" && (u.Action == "written" || u.Action == "present") {
			paths[u.Path] = true
		}
	}
	if len(paths) > 0 {
		_, cleanErr := removeTempCredentials(e.Home, true, paths, true)
		err = errors.Join(err, cleanErr)
	}
	return err
}

func (e *Engine) prepareSkill(skill string, ttl time.Duration, running bool) ([]CredUse, []string, error) {
	if !library.ValidName(skill) {
		return nil, nil, fmt.Errorf("invalid skill name %q", skill)
	}
	binding, err := e.Secret(skillBindingPrefix + skill)
	if StatusOf(err) == 404 {
		return nil, nil, fmt.Errorf("no credentials bound to %s; the account owner can run hearth secret bind %s <NAME>...", skill, skill)
	}
	if err != nil {
		return nil, nil, err
	}
	var names []string
	if err := json.Unmarshal(binding.Value, &names); err != nil || len(names) == 0 {
		return nil, nil, fmt.Errorf("invalid credential binding for %s", skill)
	}
	slices.Sort(names)
	var files []Secret
	var env []string
	var uses []CredUse
	for _, name := range slices.Compact(names) {
		s, err := e.Secret(name)
		if err != nil {
			return nil, nil, err
		}
		if !usableCredential(s) {
			return nil, nil, fmt.Errorf("credential %s bound to %s is unavailable", name, skill)
		}
		if s.RestoreTo != "" {
			files = append(files, s)
			continue
		}
		env = append(env, name+"="+string(s.Value))
		uses = append(uses, CredUse{Name: name, For: skill, Action: "env"})
	}
	if len(files) > 0 {
		written, err := e.useCredentials(files, nil, ttl, running)
		for i := range written {
			written[i].For = skill
		}
		uses = append(uses, written...)
		if err != nil {
			return uses, nil, err
		}
	}
	return uses, env, nil
}
