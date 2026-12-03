package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
)

func TestSetupAliasDefault(t *testing.T) {
	base := strings.Repeat("a", 80)
	ds := []api.Device{
		{ID: "online", Name: "node-1.example", Online: true},    // generated node-cpu-1
		{ID: "offline", Name: "node-cpu-1-2", Status: "active"}, // raw host name, leave it alone too
		{ID: "other", Alias: "NODE-CPU-1-3"},
		{ID: "revoked", Alias: "node-cpu-1-4", Status: "revoked"},
		{ID: "self", Alias: "node-cpu-1-4", Online: true},
		{ID: "long", Alias: base[:63]},
	}
	if got := setupAliasDefault("node-cpu-1", ds, "self", nil); got != "node-cpu-1-4" {
		t.Fatalf("default = %q", got)
	}
	if got := setupAliasDefault(base, ds, "self", nil); got != base[:61]+"-2" {
		t.Fatalf("long default = %q", got)
	}
}

// Exercise automatic default alias assignment (no interactive prompt), including
// existing collisions and a 409 conflict on submit that retries with the next suffix.
func TestAssignDefaultSetupAlias(t *testing.T) {
	for _, tc := range []struct {
		name             string
		occupied         []api.Device
		firstPUTConflict bool
		want             string
		wantPuts         int
	}{
		{
			name:     "free base",
			occupied: nil,
			want:     "cpu-node",
			wantPuts: 1,
		},
		{
			name:     "already taken",
			occupied: []api.Device{{ID: "other", Alias: "cpu-node", Online: true}},
			want:     "cpu-node-2",
			wantPuts: 1,
		},
		{
			name:             "conflict on submit retries next suffix",
			occupied:         []api.Device{{ID: "other", Alias: "cpu-node", Online: true}},
			firstPUTConflict: true,
			want:             "cpu-node-3",
			wantPuts:         2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			puts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/devices":
					json.NewEncoder(w).Encode(tc.occupied)
				case "PUT /v1/devices/self/alias":
					puts++
					var req struct {
						Alias        string `json:"alias"`
						OnlyIfUnused bool   `json:"only_if_unused"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.OnlyIfUnused {
						t.Errorf("unexpected alias write: %+v %v", req, err)
					}
					if tc.firstPUTConflict && puts == 1 {
						w.WriteHeader(http.StatusConflict)
						return
					}
					if req.Alias != tc.want {
						t.Errorf("wrote alias %q, want %q", req.Alias, tc.want)
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			defer srv.Close()
			e := &client.Engine{Cfg: &client.Config{DeviceID: "self"}, API: client.NewAPI(srv.URL, "", srv.Client())}
			got, err := assignDefaultSetupAlias(e, "cpu-node")
			if err != nil || got != tc.want || puts != tc.wantPuts {
				t.Fatalf("got %q (puts %d, err %v), want %q (puts %d)", got, puts, err, tc.want, tc.wantPuts)
			}
		})
	}
}

// An older server disallows the extra safeguard. Never retry with an
// unguarded PUT: the base is usable as an implicit SSH name, a suffix is not.
func TestAssignDefaultSetupAliasOldServer(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		writes := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" {
				var ds []api.Device
				if conflict {
					ds = append(ds, api.Device{ID: "other", Alias: "cpu-node", Online: true})
				}
				json.NewEncoder(w).Encode(ds)
				return
			}
			writes++
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(api.Error{Error: "invalid JSON body"})
		}))
		e := &client.Engine{Cfg: &client.Config{DeviceID: "self"}, API: client.NewAPI(srv.URL, "", srv.Client())}
		a, err := assignDefaultSetupAlias(e, "cpu-node")
		srv.Close()
		if writes != 1 || (conflict && (err == nil || !strings.Contains(err.Error(), "--alias"))) || (!conflict && (err != nil || a != "cpu-node")) {
			t.Fatalf("conflict %t: alias %q writes %d err %v", conflict, a, writes, err)
		}
	}
}
