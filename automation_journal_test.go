package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestJournalWeekAndCursor(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	r := e.rules[id]
	now := time.Now()
	cut := now.Add(-journalRetention)
	r.event(cut.Add(-time.Millisecond), "expired")
	r.event(cut, "boundary")
	for i := 0; i < 64; i++ {
		r.event(now, "same timestamp")
		if i == 42 {
			check(t, e.save(id, r))
		}
	}
	first, err := e.page(id, r, 0, now)
	check(t, err)
	if !first.HasMore || len(first.Runs) != 30 || first.Runs[0].Seq != 66 {
		t.Fatal(first)
	}
	r.event(now, "new event")
	check(t, e.save(id, r))
	check(t, e.pruneJournal(now))
	var n int
	check(t, a.db.QueryRow("SELECT count(*) FROM journal.runs WHERE rule=?", id).Scan(&n))
	if n != 66 {
		t.Fatal(n)
	}
	restored, err := e.load(id)
	check(t, err)
	if len(restored.Runs) != 30 || restored.Runs[0].Seq != 67 || restored.olderAt == 0 {
		t.Fatal(restored)
	}
	all := first.Runs
	for more := first.HasMore; more; {
		page, err := e.page(id, restored, all[len(all)-1].Seq, now)
		check(t, err)
		if len(page.Runs) == 0 || len(page.Runs) > 30 {
			t.Fatal(page)
		}
		all = append(all, page.Runs...)
		more = page.HasMore
	}
	if len(all) != 65 || all[64].Message != "boundary" {
		t.Fatal(len(all))
	}
	for i, run := range all {
		if run.Seq != int64(66-i) {
			t.Fatal(i, run)
		}
	}
	_, err = a.db.Exec("DELETE FROM automations WHERE id=?", id)
	check(t, err)
	check(t, a.db.QueryRow("SELECT count(*) FROM journal.runs WHERE rule=?", id).Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}

func TestJournalUpgrade(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	now := time.Now().UnixMilli()
	old := map[string]any{"Source": e.rules[id].Source, "Enabled": true, "LastCheck": now, "LastResult": checkResult{Reason: "saved"}, "Runs": []runEntry{{At: now, Message: "new"}, {At: now - 1, Message: "old"}}}
	b, err := json.Marshal(old)
	check(t, err)
	_, err = a.db.Exec("UPDATE automations SET state=? WHERE id=?", b, id)
	check(t, err)
	for i := 0; i < 2; i++ {
		r, err := e.load(id)
		check(t, err)
		if !r.Enabled || len(r.Runs) != 2 || r.RunSeq != 2 || r.Runs[1].Message != "old" || r.Runs[0].Result.Reason != "saved" {
			t.Fatal(r)
		}
	}
}

func TestJournalFiveMinuteWeek(t *testing.T) {
	_, e := mockHome(t)
	const id = "boiler-off.yaml"
	r := e.rules[id]
	now := time.Now()
	for i := 2015; i >= 0; i-- {
		r.event(now.Add(-time.Duration(i)*5*time.Minute), "check")
		if len(r.pending) == 60 {
			check(t, e.save(id, r))
		}
	}
	for _, v := range e.list()["Rules"].([]ruleView) {
		if v.ID == id && (!v.HasMore || len(v.Runs) != 30 || v.Runs[0].Seq != 2016) {
			t.Fatal(v)
		}
	}
	before := int64(0)
	want := int64(2016)
	for i := 1; i <= 68; i++ {
		page, err := e.page(id, r, before, now)
		check(t, err)
		if page.HasMore != (i < 68) || len(page.Runs) != min(30, int(want)) {
			t.Fatal(i, len(page.Runs))
		}
		for _, run := range page.Runs {
			if run.Seq != want {
				t.Fatal(i, run.Seq, want)
			}
			before = run.Seq
			want--
		}
	}
	if want != 0 {
		t.Fatal(want)
	}
}
