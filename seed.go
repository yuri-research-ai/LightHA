package main

import (
	"database/sql"
	"lightha/internal/demo"
	"time"
)

func seed(db *sql.DB, cards []*Card, now time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec("INSERT OR IGNORE INTO meta VALUES('seed','1')")
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil
	}
	stmt, err := tx.Prepare("INSERT INTO samples VALUES(?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, c := range cards {
		prev := -1
		for t := now.AddDate(0, -4, 0); t.Before(now); t = t.Add(10 * time.Minute) {
			v, active := demo.Reading(i, t)
			if _, err = stmt.Exec(c.ID, t.UnixMilli(), v); err != nil {
				return err
			}
			if i == 1 || i == 2 {
				continue
			}
			if i == 0 {
				active = t.Unix()%21600 < 2700
			}
			state := 0
			if active {
				state = 1
			}
			if state != prev {
				if err = event(tx, c.ID, t.UnixMilli(), state); err != nil {
					return err
				}
				prev = state
			}
		}
	}
	return tx.Commit()
}
