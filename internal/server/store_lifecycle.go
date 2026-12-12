package server

const (
	pgGCLock          = 0x61676763 // "aggc"
	pgEphemeralGCLock = 0x61676567 // "ageg"
)

// gcStats summarises one GC pass.
type gcStats struct {
	Expired, Deleted, TombstonesPurged int64
	DevicesRemoved                     int64
	users                              []int64  // whose devices were removed (auth cache)
	devices                            []string // removed device IDs (relay disconnect)
}

// runEphemeralGC reaps stale ephemeral devices whose last_seen is older than
// now - idle_ttl_secs. Non-ephemeral devices (ephemeral = 0) are never touched.
func (s *store) runEphemeralGC(now int64) (int64, []int64, []string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, nil, nil, err
	}
	defer tx.Rollback()
	if s.d == postgresDialect {
		var got bool
		if err := tx.QueryRow(`SELECT pg_try_advisory_xact_lock(?)`, pgEphemeralGCLock).Scan(&got); err != nil || !got {
			return 0, nil, nil, err
		}
	}
	rows, err := tx.Query(`SELECT id, user_id FROM devices WHERE ephemeral = 1 AND idle_ttl_secs > 0 AND last_seen < ? - idle_ttl_secs`, now)
	if err != nil {
		return 0, nil, nil, err
	}
	var devIDs []string
	seenUsers := map[int64]struct{}{}
	var users []int64
	for rows.Next() {
		var did string
		var uid int64
		if err := rows.Scan(&did, &uid); err != nil {
			rows.Close()
			return 0, nil, nil, err
		}
		devIDs = append(devIDs, did)
		if _, ok := seenUsers[uid]; !ok {
			seenUsers[uid] = struct{}{}
			users = append(users, uid)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, nil, err
	}
	if len(devIDs) == 0 {
		return 0, nil, nil, nil
	}
	if _, err := tx.Exec(`DELETE FROM tokens WHERE device_id IN (SELECT id FROM devices WHERE ephemeral = 1 AND idle_ttl_secs > 0 AND last_seen < ? - idle_ttl_secs)`, now); err != nil {
		return 0, nil, nil, err
	}
	res, err := tx.Exec(`DELETE FROM devices WHERE ephemeral = 1 AND idle_ttl_secs > 0 AND last_seen < ? - idle_ttl_secs`, now)
	if err != nil {
		return 0, nil, nil, err
	}
	removed, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, nil, nil, err
	}
	return removed, users, devIDs, nil
}

// runGC removes stale devices not seen for deviceTTL and flushes pending blob deletes.
func (s *store) runGC(now, _, _, _, deviceTTL int64) (gcStats, error) {
	var st gcStats
	tx, err := s.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	if s.d == postgresDialect {
		// Several instances share the database: one GC pass at a time.
		var got bool
		if err := tx.QueryRow(`SELECT pg_try_advisory_xact_lock(?)`, pgGCLock).Scan(&got); err != nil || !got {
			return st, err
		}
	}

	// Machines offline for more than deviceTTL (offline, reclaimed, revoked)
	// are forgotten: their row, health report and logins. A machine that comes
	// back logs in again. Both last_seen and offline_at must be older than cut
	// so a gracefully stopped device is kept for the full deviceTTL after it
	// signed off.
	if deviceTTL > 0 {
		cut := now - deviceTTL
		rows, err := tx.Query(`SELECT id, user_id FROM devices WHERE last_seen < ? AND offline_at < ?`, cut, cut)
		if err != nil {
			return st, err
		}
		seenUsers := map[int64]struct{}{}
		for rows.Next() {
			var did string
			var uid int64
			if err := rows.Scan(&did, &uid); err != nil {
				rows.Close()
				return st, err
			}
			st.devices = append(st.devices, did)
			if _, ok := seenUsers[uid]; !ok {
				seenUsers[uid] = struct{}{}
				st.users = append(st.users, uid)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return st, err
		}
		if len(st.devices) > 0 {
			if _, err := tx.Exec(`DELETE FROM tokens WHERE device_id IN (SELECT id FROM devices WHERE last_seen < ? AND offline_at < ?)`, cut, cut); err != nil {
				return st, err
			}
			res, err := tx.Exec(`DELETE FROM devices WHERE last_seen < ? AND offline_at < ?`, cut, cut)
			if err != nil {
				return st, err
			}
			st.DevicesRemoved, _ = res.RowsAffected()
		}
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	return st, s.flushDeletes()
}
