package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

const journalPageSize = 30
const journalRetention = 7 * 24 * time.Hour

// openStore pins SQLite to one connection. ATTACH lets the state checkpoint
// and its journal batch share a transaction without copying history into state.
func attachJournal(db *sql.DB, path string) error {
	if _, err := db.Exec("ATTACH DATABASE ? AS journal", path); err != nil {
		return err
	}
	_, err := db.Exec(`
 PRAGMA journal.journal_mode=WAL;
 CREATE TABLE IF NOT EXISTS main.automations(id TEXT PRIMARY KEY, state BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS journal.runs(
 rule TEXT NOT NULL, seq INTEGER NOT NULL, at INTEGER NOT NULL, entry BLOB NOT NULL,
 PRIMARY KEY(rule,seq)) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS journal.by_age ON runs(at);
 CREATE TEMP TRIGGER IF NOT EXISTS remove_rule AFTER DELETE ON main.automations
 BEGIN DELETE FROM runs WHERE rule=OLD.id; END;`)
	return err
}

type journalPage struct {
	Runs    []runEntry
	HasMore bool
	olderAt int64
}

func (e *engine) pruneJournal(now time.Time) error {
	_, err := e.app.db.Exec("DELETE FROM journal.runs WHERE at < ?", now.Add(-journalRetention).UnixMilli())
	return err
}

func (e *engine) save(id string, r *rule) error {
	body, err := json.Marshal(r.savedRule)
	if err != nil {
		return err
	}
	tx, err := e.app.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO automations VALUES(?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state", id, body); err != nil {
		return err
	}
	for _, run := range r.pending {
		b, err := json.Marshal(run)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO journal.runs VALUES(?,?,?,?)", id, run.Seq, run.At, b); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	r.pending = nil
	return nil
}

// Include unflushed checks in cursor order, including when a page crosses
// the last minute boundary. A confirmation may replace an existing sequence.
func (e *engine) page(id string, r *rule, before int64, now time.Time) (journalPage, error) {
	cut := now.Add(-journalRetention).UnixMilli()
	page := journalPage{Runs: []runEntry{}}
	if before == 0 {
		before = r.RunSeq + 1
	}
	for i := len(r.pending) - 1; i >= 0 && len(page.Runs) <= journalPageSize; i-- {
		run := r.pending[i]
		if run.Seq >= before {
			continue
		}
		before = run.Seq
		if run.At >= cut {
			page.Runs = append(page.Runs, run)
		}
	}
	if n := journalPageSize + 1 - len(page.Runs); n > 0 {
		rows, err := e.app.db.Query("SELECT entry FROM journal.runs WHERE rule=? AND seq<? AND at>=? ORDER BY seq DESC LIMIT ?", id, before, cut, n)
		if err != nil {
			return page, err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			var run runEntry
			if err = rows.Scan(&b); err != nil {
				return page, err
			}
			if err = json.Unmarshal(b, &run); err != nil {
				return page, err
			}
			page.Runs = append(page.Runs, run)
		}
		if err = rows.Err(); err != nil {
			return page, err
		}
	}
	if len(page.Runs) > journalPageSize {
		page.olderAt = page.Runs[journalPageSize].At
		page.HasMore = true
		page.Runs = page.Runs[:journalPageSize]
	}
	return page, nil
}

func (e *engine) journal(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	before, err := strconv.ParseInt(q.Get("before"), 10, 64)
	if err != nil || before <= 0 {
		http.Error(w, "invalid cursor", 400)
		return
	}
	id := q.Get("id")
	e.mu.Lock()
	r := e.rules[id]
	if r == nil {
		e.mu.Unlock()
		http.NotFound(w, req)
		return
	}
	page, err := e.page(id, r, before, time.Now())
	e.mu.Unlock()
	if err != nil {
		http.Error(w, "journal unavailable", 500)
		return
	}
	reply(w, page)
}
