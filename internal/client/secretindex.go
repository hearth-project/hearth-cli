package client

import (
	"encoding/json"
	"errors"
	"sort"

	"github.com/hearth-project/hearth-cli/internal/api"
)

type SecretMetadata struct {
	Name      string `json:"name"`
	RestoreTo string `json:"restore_to,omitempty"`
	Size      int    `json:"size"`
	UpdatedAt int64  `json:"updated_at"`
}

func secretMetadata(s Secret) SecretMetadata {
	return SecretMetadata{Name: s.Name, RestoreTo: s.RestoreTo, Size: len(s.Value), UpdatedAt: s.UpdatedAt}
}

func (e *Engine) sealMetadata(id string, m SecretMetadata) ([]byte, error) {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return nil, ErrWorkerScope
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return e.Vault.SealSecret("metadata/"+id, b)
}

func (e *Engine) ListSecretMetadata() ([]SecretMetadata, error) {
	if e.Vault == nil || e.Cfg.IsWorker() {
		return nil, ErrWorkerScope
	}
	var rows []api.SecretIndexEntry
	_, err := e.API.do("GET", "/v1/secret-index", nil, nil, nil, &rows)
	var out []SecretMetadata
	if StatusOf(err) == 404 || StatusOf(err) == 405 {
		all, err := e.Secrets()
		if err != nil {
			return nil, err
		}
		for _, s := range all {
			out = append(out, secretMetadata(s))
		}
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		var m SecretMetadata
		if len(row.Metadata) > 0 {
			b, err := e.Vault.OpenSecret("metadata/"+row.ID, row.Metadata)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(b, &m); err != nil {
				return nil, err
			}
			if e.Vault.SecretID(m.Name) != row.ID {
				return nil, errors.New("invalid credential metadata")
			}
		} else {
			// Only the account holder can derive metadata for a pre-index record.
			raw, err := e.rawSecret(row.ID)
			if StatusOf(err) == 404 {
				continue
			}
			if err != nil {
				return nil, err
			}
			secret, err := e.openSecret(raw)
			if err != nil {
				return nil, err
			}
			m = secretMetadata(secret)
			sealed, err := e.sealMetadata(row.ID, m)
			if err != nil {
				return nil, err
			}
			_, err = e.API.do("PATCH", "/v1/secrets/"+row.ID+"/indexed", api.PutSecretRequest{Ciphertext: raw.Ciphertext, Metadata: sealed}, nil, nil, nil)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
