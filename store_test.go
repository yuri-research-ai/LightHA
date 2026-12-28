package main

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openStore(filepath.Join(t.TempDir(), "history.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}
func TestHistory(t *testing.T) {
	db := testDB(t)
	now := time.Date(2028, 5, 31, 9, 0, 0, 0, time.UTC)
	cut := monthsBefore(now, 3)
	if cut.Day() != 29 || cut.Month() != time.February {
		t.Fatal(cut)
	}
	old := monthsBefore(now, 37).UnixMilli()
	recent := cut.UnixMilli()
	for _, p := range [][2]int64{{old, 10}, {old + 100, 10}, {old + 1800000, 40}, {recent - 1, 13}, {recent, 17}, {recent, 17}, {recent + 2, 18}} {
		_, err := db.Exec("INSERT INTO samples VALUES('t',?,?)", p[0], p[1])
		check(t, err)
	}
	for range 2 {
		check(t, compact(db, now))
	}
	h, err := readHistory(db, "t", old, now.UnixMilli())
	check(t, err)
	if len(h.Points) != 5 || h.Points[0][1] != float64(20) || h.Points[0][2] != int64(3600000) || h.Points[0][5] != int64(3) || h.Points[1][2] != int64(900000) || len(h.Points[2]) != 2 || h.Points[3][0] != recent {
		t.Fatal(h)
	}
}
func TestCompactRollback(t *testing.T) {
	db := testDB(t)
	_, err := db.Exec("INSERT INTO samples VALUES('t',1000,1);CREATE TRIGGER fail BEFORE DELETE ON samples BEGIN SELECT raise(ABORT,'fail');END;")
	check(t, err)
	if compact(db, time.Now()) == nil {
		t.Fatal("expected failure")
	}
	h, err := readHistory(db, "t", 0, 2000)
	check(t, err)
	if len(h.Points) != 1 || len(h.Points[0]) != 2 {
		t.Fatal(h)
	}
}
func TestTransitionsAndCarry(t *testing.T) {
	db := testDB(t)
	for i, v := range []int{1, 1, 1, 0, -1, 1} {
		check(t, eventDB(db, "x", int64(i), v))
	}
	h, err := readHistory(db, "x", 2, 4)
	check(t, err)
	if len(h.Events) != 3 || h.Events[0][0] != 0 || h.Events[2][1] != -1 {
		t.Fatal(h)
	}
}
