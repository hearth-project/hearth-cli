package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hearth-project/hearth-cli/internal/paths"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
)

// Secret is a decrypted credential. RestoreTo makes it a file secret that
// `secret restore` (and `setup`) writes back with mode 0600.
type Secret struct {
	Name      string `json:"name"`
	Value     []byte `json:"value"`
	RestoreTo string `json:"restore_to,omitempty"` // "~/..." or absolute
	UpdatedAt int64  `json:"updated_at"`
}

var secretNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var envNameRE = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// IsEnvName reports whether a secret can be injected as an env variable.
func IsEnvName(n string) bool { return envNameRE.MatchString(n) }

// sealOverhead is what SealSecret adds to a payload (XChaCha20-Poly1305
// nonce and tag).
const sealOverhead = 24 + 16

// maxSealedSecret is the largest ciphertext the server accepts.
const maxSealedSecret = api.MaxSecretBytes + 1024

// secretFits reports whether s can be stored as one secret. The value is
// base64 inside the encrypted JSON payload, so the largest value is about
// 48 KiB, below the raw MaxSecretBytes limit.
func secretFits(s Secret) bool {
	if len(s.Value) == 0 || len(s.Value) > api.MaxSecretBytes-1024 {
		return false
	}
	if s.UpdatedAt == 0 {
		s.UpdatedAt = time.Now().Unix()
	}
	p, err := json.Marshal(s)
	return err == nil && len(p)+sealOverhead <= maxSealedSecret
}

func (a *API) Secrets() ([]api.Secret, error) {
	var r []api.Secret
	_, err := a.do("GET", "/v1/secrets", nil, nil, nil, &r)
	return r, err
}

func (a *API) PutSecret(id string, ct []byte) error {
	_, err := a.do("PUT", "/v1/secrets/"+url.PathEscape(id), api.PutSecretRequest{Ciphertext: ct}, nil, nil, nil)
	return err
}

func (a *API) DeleteSecret(id string) error {
	_, err := a.do("DELETE", "/v1/secrets/"+url.PathEscape(id), nil, nil, nil, nil)
	return err
}

// SetSecret encrypts and uploads a secret.
func (e *Engine) SetSecret(s Secret) error {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return ErrWorkerScope
	}
	if !secretNameRE.MatchString(s.Name) {
		return fmt.Errorf("invalid secret name %q", s.Name)
	}
	if len(s.Value) == 0 || len(s.Value) > api.MaxSecretBytes-1024 {
		return fmt.Errorf("secret value must be 1..%d bytes", api.MaxSecretBytes-1024)
	}
	if s.RestoreTo != "" && !paths.Portable(s.RestoreTo) && !strings.HasPrefix(s.RestoreTo, libRestorePrefix) {
		return errors.New("--restore-to must be absolute or start with ~/, ${HOME}/ or ${WORKSPACE}/")
	}
	s.UpdatedAt = time.Now().Unix()
	payload, err := json.Marshal(s)
	if err != nil {
		return err
	}
	id := e.Vault.SecretID(s.Name)
	ct, err := e.Vault.SealSecret(id, payload)
	if err != nil {
		return err
	}
	if len(ct) > maxSealedSecret {
		return fmt.Errorf("secret %s is too large: %d bytes encrypted, the server accepts at most %d (values up to about 48 KiB fit)", s.Name, len(ct), maxSealedSecret)
	}
	meta, err := e.sealMetadata(id, secretMetadata(s))
	if err != nil {
		return err
	}
	_, err = e.API.do("PUT", "/v1/secrets/"+id+"/indexed", api.PutSecretRequest{Ciphertext: ct, Metadata: meta}, nil, nil, nil)
	if StatusOf(err) == 404 || StatusOf(err) == 405 {
		err = e.API.PutSecret(id, ct)
	}
	if StatusOf(err) == http.StatusInsufficientStorage {
		return fmt.Errorf("the account holds the maximum of %d secrets; list them with hearth secret list and delete unused ones with hearth secret rm <name> (%w)", api.MaxSecretsPerUser, err)
	}
	return err
}

// Secrets downloads and decrypts every secret, sorted by name.
func (e *Engine) Secrets() ([]Secret, error) {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return nil, ErrWorkerScope
	}
	raw, err := e.API.Secrets()
	if err != nil {
		return nil, err
	}
	out := make([]Secret, 0, len(raw))
	for _, r := range raw {
		s, err := e.openSecret(r)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (e *Engine) openSecret(r api.Secret) (Secret, error) {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return Secret{}, ErrWorkerScope
	}
	pt, err := e.Vault.OpenSecret(r.ID, r.Ciphertext)
	if err != nil {
		return Secret{}, fmt.Errorf("decrypt credential: %w", err)
	}
	var s Secret
	if err := json.Unmarshal(pt, &s); err != nil {
		return Secret{}, err
	}
	if e.Vault.SecretID(s.Name) != r.ID {
		return Secret{}, errors.New("secret name does not match its id")
	}
	return s, nil
}

func (e *Engine) rawSecret(id string) (api.Secret, error) {
	var r api.Secret
	_, err := e.API.do("GET", "/v1/secrets/"+id, nil, nil, nil, &r)
	if err == nil && r.ID != id {
		return r, errors.New("unexpected credential id")
	}
	return r, err
}

// Secret fetches a single credential. Older servers only support the list route.
func (e *Engine) Secret(name string) (Secret, error) {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return Secret{}, ErrWorkerScope
	}
	id := e.Vault.SecretID(name)
	r, err := e.rawSecret(id)
	if StatusOf(err) == 405 {
		rows, listErr := e.API.Secrets()
		if listErr != nil {
			return Secret{}, listErr
		}
		for _, candidate := range rows {
			if candidate.ID == id {
				return e.openSecret(candidate)
			}
		}
		return Secret{}, &HTTPError{Status: 404}
	}
	if err != nil {
		return Secret{}, err
	}
	return e.openSecret(r)
}

// DeleteSecret removes a secret on the server.
func (e *Engine) DeleteSecret(name string) error {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return ErrWorkerScope
	}
	err := e.API.DeleteSecret(e.Vault.SecretID(name))
	if StatusOf(err) == 404 {
		return fmt.Errorf("no secret named %q", name)
	}
	return err
}

// ExpandHome resolves a leading "~/".
func ExpandHome(p string) string { return paths.Expand(p) }

// RestoreResult reports one file secret.
type SecretRestore struct {
	Name, Path, Action string // written, unchanged, skipped
}

// RestoreSecretFiles writes file secrets to their paths (mode 0600). A
// different existing file is kept unless force is set.
func (e *Engine) RestoreSecretFiles(force bool) ([]SecretRestore, error) {
	return e.restoreSecretFiles(force, nil)
}

// RestoreSecretFilesNamed writes the named file secrets only (an on-demand
// machine restores what the user asks for).
func (e *Engine) RestoreSecretFilesNamed(force bool, names []string) ([]SecretRestore, error) {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	return e.restoreSecretFiles(force, want)
}

func (e *Engine) restoreSecretFiles(force bool, only map[string]bool) ([]SecretRestore, error) {
	all, err := e.Secrets()
	if err != nil {
		return nil, err
	}
	var out []SecretRestore
	for _, s := range all {
		if s.RestoreTo == "" || strings.HasPrefix(s.RestoreTo, libRestorePrefix) {
			continue // library credential files: written with their skill
		}
		if only != nil && !only[s.Name] {
			continue
		}
		p := ExpandHome(s.RestoreTo)
		r := SecretRestore{Name: s.Name, Path: p}
		cur, err := os.ReadFile(p)
		switch {
		case err == nil && bytes.Equal(cur, s.Value):
			r.Action = "unchanged"
		case err == nil && !force:
			r.Action = "skipped (exists with different content; use --force)"
		default:
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return out, err
			}
			if err := writeFileAtomic(p, s.Value, 0o600); err != nil {
				return out, err
			}
			r.Action = "written"
		}
		out = append(out, r)
	}
	return out, nil
}

// SecretEnv returns NAME=value pairs for env-style secrets without a file path.
func (e *Engine) SecretEnv() ([]string, error) {
	all, err := e.Secrets()
	if err != nil {
		return nil, err
	}
	var env []string
	for _, s := range all {
		if s.RestoreTo == "" && IsEnvName(s.Name) && !bytes.ContainsAny(s.Value, "\x00\n") {
			env = append(env, s.Name+"="+string(s.Value))
		}
	}
	return env, nil
}
