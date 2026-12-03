package server

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/server/servertest"
)

// Concurrent writers must keep the same guarantees on every backend
// (SQLite serialises writers; PostgreSQL relies on row locks and CAS).
// Run with HEARTH_TEST_POSTGRES / HEARTH_TEST_S3 to cover them.
func TestConcurrentWriters(t *testing.T) {
	db, blobs := servertest.Backends(t)
	st, err := openStore(t.TempDir(), db, blobs)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	u := userRow{Email: "a@x", KDFParams: "{}", KDFSalt: []byte{1}, AuthSalt: []byte{1}, AuthHash: []byte{1}, EncVaultKey: []byte{1}, EncVaultKeyRecovery: []byte{1}, RecoverySalt: []byte{}, RecoveryHash: []byte{}}
	const n = 16
	run := func(f func(i int) error) []error {
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() { defer wg.Done(); errs[i] = f(i) }()
		}
		wg.Wait()
		return errs
	}
	count := func(errs []error, target error) (ok, match int) {
		for _, e := range errs {
			switch {
			case e == nil:
				ok++
			case target != nil && errors.Is(e, target):
				match++
			default:
				t.Errorf("unexpected error: %v", e)
			}
		}
		return
	}

	// One invite registers exactly one account.
	if err := st.createInvite([]byte("inv"), 1, 1<<40); err != nil {
		t.Fatal(err)
	}
	errs := run(func(i int) error {
		v := u
		v.Email = fmt.Sprintf("u%d@x", i)
		_, err := st.createUser(v, []byte("inv"), 2)
		return err
	})
	if ok, bad := count(errs, errInvite); ok != 1 || bad != n-1 {
		t.Fatalf("invite used %d times", ok)
	}
	uid, err := st.createUser(u, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.createDevice(uid, "d1", "d1", 1); err != nil {
		t.Fatal(err)
	}

	// First library upload: one wins, the others see a conflict.
	errs = run(func(i int) error {
		_, err := st.putLibrary(uid, "d1", 0, []byte(fmt.Sprint(i)), fmt.Sprint(i), 4)
		return err
	})
	if ok, bad := count(errs, errConflict); ok != 1 || bad != n-1 {
		t.Fatalf("library: %d winners", ok)
	}
	lib, err := st.getLibrary(uid)
	if err != nil || lib.Version != 1 {
		t.Fatalf("library %+v %v", lib, err)
	}
	if data, err := st.readObject(lib.Object); err != nil || string(data) != lib.SHA256 {
		t.Fatalf("winner's bundle overwritten: %q vs %q (%v)", data, lib.SHA256, err)
	}

	// Concurrent publishes of one package get distinct versions.
	if err := st.createTeam(uid, "t", 1); err != nil {
		t.Fatal(err)
	}
	tm, err := st.membership(uid, "t", "member")
	if err != nil {
		t.Fatal(err)
	}
	vers := make([]int64, n)
	errs = run(func(i int) error {
		v, _, err := st.publish(tm.ID, uid, "skill", "x", "d", fmt.Sprint(i), []byte(fmt.Sprint(i)), "", 5)
		vers[i] = v
		return err
	})
	count(errs, nil)
	seen := map[int64]bool{}
	for _, v := range vers {
		seen[v] = true
	}
	if len(seen) != n {
		t.Fatalf("versions %v", vers)
	}
	if rev, _ := st.teamRev(tm.ID); rev != n {
		t.Fatalf("team rev %d", rev)
	}
}
