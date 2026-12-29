package main

import (
	"database/sql"
	"fmt"
	_ "modernc.org/sqlite"
	"time"
)

func openStore(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 PRAGMA journal_mode=WAL;
 PRAGMA busy_timeout=5000;
 PRAGMA temp_store=MEMORY;
 CREATE TABLE IF NOT EXISTS audit(at INTEGER,device TEXT,source TEXT,message TEXT,ok INTEGER);
 CREATE INDEX IF NOT EXISTS audit_time ON audit(at);
 CREATE TABLE IF NOT EXISTS overrides(id TEXT PRIMARY KEY,until INTEGER,stop INTEGER);
 PRAGMA user_version=1;
 CREATE TABLE IF NOT EXISTS samples(id TEXT,t INTEGER,v REAL);
 CREATE INDEX IF NOT EXISTS by_series ON samples(id,t);
 CREATE INDEX IF NOT EXISTS by_time ON samples(t);
 CREATE TABLE IF NOT EXISTS buckets(id TEXT,t INTEGER,width INTEGER,lo REAL,hi REAL,total REAL,n INTEGER,PRIMARY KEY(id,t)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS events(id TEXT,t INTEGER,v INTEGER);
 CREATE INDEX IF NOT EXISTS switches ON events(id,t);
 CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY,v TEXT);
 `)
	return db, err
}

// Subtract calendar months, clamping March 31 etc. to the last valid day.
func monthsBefore(t time.Time, n int) time.Time {
	t = t.UTC()
	first := time.Date(t.Year(), t.Month()-time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
	days := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), days)-1)
}

func compact(db *sql.DB, now time.Time) error {
	// Leave the entire boundary bucket at the finer resolution.
	q := monthsBefore(now, 3).Truncate(15 * time.Minute).UnixMilli()
	h := monthsBefore(now, 36).Truncate(time.Hour).UnixMilli()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, s := range []struct {
		sql string
		cut int64
	}{
		{`INSERT INTO buckets SELECT id,t/900000*900000,900000,min(v),max(v),sum(v),count(*) FROM samples WHERE t<? GROUP BY id,t/900000`, q},
		{"DELETE FROM samples WHERE t<?", q},
		{"DELETE FROM audit WHERE at<?", q},
		{`CREATE TEMP TABLE hours AS SELECT id,t/3600000*3600000 AS ts,min(lo) AS lo,max(hi) AS hi,sum(total) AS total,sum(n) AS n FROM buckets WHERE width=900000 AND t<? GROUP BY id,t/3600000`, h},
		{"DELETE FROM buckets WHERE width=900000 AND t<?", h},
		{"INSERT INTO buckets SELECT id,ts,3600000,lo,hi,total,n FROM hours WHERE ts<?", h},
		{"DROP TABLE hours", 0},
	} {
		var args []any
		if s.cut != 0 {
			args = append(args, s.cut)
		}
		if _, err = tx.Exec(s.sql, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type history struct {
	Points [][]any
	Events [][2]int64
}

func readHistory(db *sql.DB, id string, start, end int64) (history, error) {
	out := history{Points: [][]any{}, Events: [][2]int64{}}
	tx, err := db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT t,total/n,width,lo,hi,n FROM buckets WHERE id=? AND t>=? AND t+width>? AND t<=? ORDER BY t`, id, start-3600000, start, end)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var t, w, n int64
		var v, lo, hi float64
		if err = rows.Scan(&t, &v, &w, &lo, &hi, &n); err != nil {
			rows.Close()
			return out, err
		}
		out.Points = append(out.Points, []any{t, v, w, lo, hi, n})
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows, err = tx.Query("SELECT t,v FROM samples WHERE id=? AND t BETWEEN ? AND ? ORDER BY t,rowid", id, start, end)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var t int64
		var v float64
		if err = rows.Scan(&t, &v); err != nil {
			rows.Close()
			return out, err
		}
		out.Points = append(out.Points, []any{t, v})
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows, err = tx.Query(`SELECT t,v FROM events WHERE id=? AND (t BETWEEN ? AND ? OR rowid=(SELECT rowid FROM events WHERE id=? AND t<? ORDER BY t DESC,rowid DESC LIMIT 1)) ORDER BY t,rowid`, id, start, end, id, start)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var e [2]int64
		if err = rows.Scan(&e[0], &e[1]); err != nil {
			rows.Close()
			return out, err
		}
		out.Events = append(out.Events, e)
	}
	return out, rows.Err()
}

func event(tx *sql.Tx, id string, t int64, v int) error {
	_, err := tx.Exec(`INSERT INTO events SELECT ?,?,? WHERE COALESCE((SELECT v FROM events WHERE id=? ORDER BY t DESC,rowid DESC LIMIT 1),-1)<>?`, id, t, v, id, v)
	if err != nil {
		return fmt.Errorf("event %s: %w", id, err)
	}
	return nil
}

// A crash may prevent a clean offline event. Remember the last observation
// even when its value is unchanged, so downtime is not billed as heating.
func recordActivity(tx *sql.Tx, id string, at int64, value int) error {
	if err := event(tx, id, at, value); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT OR REPLACE INTO meta VALUES(?,?)", "seen:"+id, at)
	return err
}
func restore(db *sql.DB, cards []*Card) error {
	for _, c := range cards {
		var v float64
		err := db.QueryRow("SELECT t,v FROM samples WHERE id=? ORDER BY t DESC,rowid DESC LIMIT 1", c.ID).Scan(&c.Updated, &v)
		if err == nil {
			c.Value = &v
		} else if err != sql.ErrNoRows {
			return err
		}
		var last int64
		err = db.QueryRow("SELECT v FROM meta WHERE k=?", "seen:"+c.ID).Scan(&last)
		if err == sql.ErrNoRows {
			last = time.Now().UnixMilli()
		} else if err != nil {
			return err
		}
		var t int64
		var state int
		err = db.QueryRow("SELECT t,v FROM events WHERE id=? ORDER BY t DESC,rowid DESC LIMIT 1", c.ID).Scan(&t, &state)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if state != -1 {
			if err = eventDB(db, c.ID, max(last, t), -1); err != nil {
				return err
			}
		}
	}
	return nil
}
