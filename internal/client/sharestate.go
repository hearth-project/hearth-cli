package client

import (
	"path/filepath"
)

// shareState is this machine's memory of what it last published to a
// team. Auto-sharing may replace only that copy: another machine or member
// may have a different version in the team, and that must not be
// overwritten every 20 minutes (the two copies would ping-pong forever).
type shareState struct {
	// Published maps "team/type/name" to the local SHA-256 this machine last
	// published, or observed locally right after adopting the team's copy.
	Published map[string]string `json:"published"`
	// AdoptedTeam maps "team/type/name" to the server team SHA-256 that was
	// adopted when the local filesystem could not preserve the exact bundle
	// hash (for example, a mount that ignores chmod). When local sum matches
	// Published[key] and teamSum matches AdoptedTeam[key], the copy is already
	// up to date with that team version.
	AdoptedTeam map[string]string `json:"adopted_team,omitempty"`
}

func shareStatePath(home string) string { return filepath.Join(home, "share-state.json") }

func loadShareState(home string) shareState {
	st := shareState{Published: map[string]string{}, AdoptedTeam: map[string]string{}}
	_ = loadJSON(shareStatePath(home), &st)
	if st.Published == nil {
		st.Published = map[string]string{}
	}
	if st.AdoptedTeam == nil {
		st.AdoptedTeam = map[string]string{}
	}
	return st
}

func shareKey(team, typ, name string) string { return team + "/" + typ + "/" + name }

func (st *shareState) set(team, typ, name, sum string) bool {
	key := shareKey(team, typ, name)
	changed := false
	if st.Published[key] != sum {
		st.Published[key] = sum
		changed = true
	}
	if _, ok := st.AdoptedTeam[key]; ok {
		delete(st.AdoptedTeam, key)
		changed = true
	}
	return changed
}

func (st *shareState) setAdopted(team, typ, name, localSum, teamSum string) bool {
	if localSum == "" || localSum == teamSum {
		return st.set(team, typ, name, teamSum)
	}
	key := shareKey(team, typ, name)
	changed := false
	if st.Published[key] != localSum {
		st.Published[key] = localSum
		changed = true
	}
	if st.AdoptedTeam[key] != teamSum {
		st.AdoptedTeam[key] = teamSum
		changed = true
	}
	return changed
}

func (st *shareState) get(team, typ, name string) string {
	return st.Published[shareKey(team, typ, name)]
}

func (st *shareState) adoptedTeam(team, typ, name string) string {
	return st.AdoptedTeam[shareKey(team, typ, name)]
}

func (st *shareState) save(home string) error {
	return saveJSON(shareStatePath(home), st)
}
