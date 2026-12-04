package client

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/api"
)

type recordRequests struct {
	http.RoundTripper
	paths []string
}

func (r *recordRequests) RoundTrip(req *http.Request) (*http.Response, error) {
	r.paths = append(r.paths, req.Method+" "+req.URL.Path)
	return r.RoundTripper.RoundTrip(req)
}
func TestSecretIndexAndSingleReads(t *testing.T) {
	e := newEnv(t).machine("reader")
	if err := e.SetSecret(Secret{Name: "TOKEN", Value: []byte("fixture")}); err != nil {
		t.Fatal(err)
	}
	hc := *e.API.HC
	rt := &recordRequests{RoundTripper: hc.Transport}
	if rt.RoundTripper == nil {
		rt.RoundTripper = http.DefaultTransport
	}
	hc.Transport = rt
	e.API.HC = &hc
	meta, err := e.ListSecretMetadata()
	if err != nil || len(meta) != 1 || meta[0].Size != 7 || len(rt.paths) != 1 || rt.paths[0] != "GET /v1/secret-index" {
		t.Fatal(meta, rt.paths, err)
	}
	id := e.Vault.SecretID("TOKEN")
	rt.paths = nil
	if _, err := e.Secret("TOKEN"); err != nil || len(rt.paths) != 1 || rt.paths[0] != "GET /v1/secrets/"+id {
		t.Fatal(rt.paths, err)
	}
	// An old client overwrites both value and restore path. Its first list
	// backfills metadata, without ever replacing the underlying value.
	old := Secret{Name: "TOKEN", Value: []byte("new-value"), RestoreTo: "~/tool"}
	raw, _ := json.Marshal(old)
	ct, _ := e.Vault.SealSecret(id, raw)
	if err := e.API.PutSecret(id, ct); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rt.paths = nil
		meta, err = e.ListSecretMetadata()
		if err != nil || len(meta) != 1 || meta[0].Size != 9 || meta[0].RestoreTo != "~/tool" {
			t.Fatal(meta, err)
		}
		if (i == 0 && len(rt.paths) != 3) || (i == 1 && len(rt.paths) != 1) {
			t.Fatal(rt.paths)
		}
	}
	// A stale migration must not attach metadata to a newer legacy write.
	updated := Secret{Name: "TOKEN", Value: []byte("rotated-value")}
	b, _ := json.Marshal(updated)
	next, _ := e.Vault.SealSecret(id, b)
	if err := e.API.PutSecret(id, next); err != nil {
		t.Fatal(err)
	}
	stale, _ := e.sealMetadata(id, secretMetadata(old))
	if _, err := e.API.do("PATCH", "/v1/secrets/"+id+"/indexed", api.PutSecretRequest{Ciphertext: ct, Metadata: stale}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	meta, err = e.ListSecretMetadata()
	if err != nil || len(meta) != 1 || meta[0].Size != len(updated.Value) {
		t.Fatal(meta, err)
	}
}
