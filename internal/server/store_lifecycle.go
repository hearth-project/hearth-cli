package server

const pgGCLock = 0x61676763 // "aggc"

// gcStats summarises one GC pass.
type gcStats struct {
	Expired, Deleted, TombstonesPurged int64
	DevicesRemoved                     int64
	users                              []int64 // whose devices were removed (auth cache)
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

	// Machines not seen for deviceTTL (offline, reclaimed, revoked) are
	// forgotten: their row, health report and logins. A machine that comes
	// back logs in again.
	if deviceTTL > 0 {
		cut := now - deviceTTL
		rows, err := tx.Query(`SELECT DISTINCT user_id FROM devices WHERE last_seen < ?`, cut)
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var uid int64
			if rows.Scan(&uid) == nil {
				st.users = append(st.users, uid)
			}
		}
		rows.Close()
		if _, err := tx.Exec(`DELETE FROM tokens WHERE device_id IN (SELECT id FROM devices WHERE last_seen < ?)`, cut); err != nil {
			return st, err
		}
		res, err := tx.Exec(`DELETE FROM devices WHERE last_seen < ?`, cut)
		if err != nil {
			return st, err
		}
		st.DevicesRemoved, _ = res.RowsAffected()
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	return st, s.flushDeletes()
}
