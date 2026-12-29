package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mockHome(t *testing.T) (*app, *engine) {
	t.Helper()
	dir := t.TempDir()
	a := &app{db: testDB(t), connected: true, bridge: true, changed: make(chan struct{}), cards: []*Card{{Config: Config{ID: "boiler", Name: "Бойлер", Temperature: "temperature", Power: "state", On: "ON", Off: "OFF"}, sensor: "tank", control: "switch", CanPower: true}}}
	check(t, attachJournal(a.db, filepath.Join(t.TempDir(), "journal.db")))
	for _, name := range []string{"boiler-evening.yaml", "boiler-check.yaml", "boiler-off.yaml"} {
		b, err := os.ReadFile(filepath.Join("examples", "automations", name))
		check(t, err)
		check(t, os.WriteFile(filepath.Join(dir, name), b, 0600))
	}
	e, err := newEngine(a, dir, "Europe/Moscow", true)
	check(t, err)
	for _, r := range e.rules {
		if r.problem != "" || r.Enabled {
			t.Fatalf("%+v", r)
		}
	}
	return a, e
}
func TestEveningAndRestart(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-evening.yaml"
	check(t, e.toggle(id, true))
	now := atTime(time.Now().In(e.loc), "19:00")
	check(t, a.receive("tank", []byte(`{"temperature":22}`), false, now.UnixMilli()))
	check(t, a.receive("switch", []byte(`{"state":"OFF","power":0}`), false, now.UnixMilli()))
	e.tick(context.Background(), now)
	due := now.Add(12 * time.Minute)
	if e.rules[id].Planned != due.UnixMilli() {
		t.Fatal(e.rules[id])
	}
	e, err := newEngine(a, e.dir, "Europe/Moscow", true)
	check(t, err)
	e.tick(context.Background(), due.Add(-time.Second))
	if e.rules[id].Planned != due.UnixMilli() {
		t.Fatal("plan lost")
	}
	e.tick(context.Background(), due)
	e.tick(context.Background(), due.Add(time.Second))
	r := e.rules[id]
	if len(r.Runs) != 2 || r.Planned != 0 || !strings.Contains(r.Runs[0].Message, "Симуляция") {
		t.Fatal(r)
	}
}
func TestScheduledThreshold(t *testing.T) {
	for _, v := range []string{"44.9", "45", "51"} {
		a, e := mockHome(t)
		check(t, e.toggle("boiler-check.yaml", true))
		now := time.Date(2026, 12, 29, 21, 45, 0, 0, e.loc)
		check(t, a.receive("tank", []byte(`{"temperature":`+v+`}`), false, now.UnixMilli()))
		check(t, a.receive("switch", []byte(`{"state":"OFF"}`), false, now.UnixMilli()))
		for _, delta := range []time.Duration{-time.Second, 0, time.Second, time.Minute} {
			e.tick(context.Background(), now.Add(delta))
		}
		r := e.rules["boiler-check.yaml"]
		if len(r.Runs) != 1 || strings.Contains(r.Runs[0].Message, "Включить") != (v == "44.9") {
			t.Fatal(v, r)
		}
	}
}
func simulatedCommands(r *rule) int {
	count := 0
	for _, run := range r.Runs {
		if strings.HasPrefix(run.Message, "Симуляция") {
			count++
		}
	}
	return count
}

func TestZeroPower(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	check(t, e.toggle(id, true))
	r := e.rules[id]
	start := time.Now()
	for _, s := range []struct {
		m    int
		body string
	}{{0, `{"state":"ON","power":0}`}, {4, `{"power":10}`}, {5, `{"power":0}`}, {7, `{"power":null}`}, {8, `{"power":0}`}, {10, `{"power":0}`}, {11, `{"power":0}`}, {12, `{"power":0}`}, {15, `{"power":0}`}, {20, `{"power":0}`}} {
		now := start.Add(time.Duration(s.m) * time.Minute)
		check(t, a.receive("switch", []byte(s.body), false, now.UnixMilli()))
		e.tick(context.Background(), now)
		if len(r.Runs) != s.m/5+1 || simulatedCommands(r) != s.m/15 {
			t.Fatal(s, r)
		}
	}
}
func TestReloadIsolation(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-check.yaml"
	check(t, e.toggle(id, true))
	file := filepath.Join(e.dir, id)
	good := e.rules[id].Source
	check(t, os.WriteFile(file, []byte(good+"bad_field: true\n"), 0600))
	check(t, os.WriteFile(filepath.Join(e.dir, "new.yaml"), []byte("bad: ["), 0600))
	e.reload()
	for range 2 {
		if !e.rules[id].Enabled || e.rules[id].problem == "" || e.rules[id].Source != good || e.rules["new.yaml"].Source != "" || e.rules["boiler-off.yaml"].problem != "" {
			t.Fatal(e.rules)
		}
		var err error
		e, err = newEngine(a, e.dir, "Europe/Moscow", true)
		check(t, err)
	}
	check(t, os.WriteFile(file, []byte(strings.ReplaceAll(good, "21:45", "21:50")), 0600))
	e.reload()
	if !e.rules[id].Enabled || e.rules[id].problem != "" || e.rules[id].cfg.Schedule[0].Time != "21:50" {
		t.Fatal(e.rules[id])
	}
	check(t, os.Remove(file))
	e.reload()
	if e.rules[id] != nil {
		t.Fatal("file still active")
	}
}
func TestNoStaleStart(t *testing.T) {
	a, e := mockHome(t)
	check(t, e.toggle("boiler-evening.yaml", true))
	now := time.Date(2026, 12, 29, 19, 0, 0, 0, e.loc)
	for _, retained := range []bool{false, true} {
		check(t, a.receive("tank", []byte(`{"temperature":21}`), retained, now.Add(-time.Hour).UnixMilli()))
		e.tick(context.Background(), now)
		if e.rules["boiler-evening.yaml"].Planned != 0 {
			t.Fatal("planned on stale input")
		}
	}
}

func TestManualCancelAndNextDay(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-evening.yaml"
	check(t, e.toggle(id, true))
	now := time.Date(2026, 12, 29, 19, 0, 0, 0, e.loc)
	input := func() {
		check(t, a.receive("tank", []byte(`{"temperature":22}`), false, now.UnixMilli()))
		check(t, a.receive("switch", []byte(`{"state":"OFF"}`), false, now.UnixMilli()))
		e.tick(context.Background(), now)
	}
	input()
	e.manual("boiler", now.Add(time.Minute))
	e.tick(context.Background(), now.Add(12*time.Minute))
	if e.rules[id].Planned != 0 || !strings.Contains(e.rules[id].Runs[0].Message, "вручную") {
		t.Fatal(e.rules[id])
	}
	now = now.AddDate(0, 0, 1)
	input()
	if e.rules[id].Planned != now.Add(12*time.Minute).UnixMilli() {
		t.Fatal("missing next day")
	}
	// A restart after a full day of downtime must not execute yesterday's plan.
	now = now.AddDate(0, 0, 1)
	input()
	if e.rules[id].Planned != now.Add(12*time.Minute).UnixMilli() {
		t.Fatal("replayed yesterday")
	}
	check(t, e.toggle(id, false))
	if e.rules[id].Planned != 0 {
		t.Fatal("disable must cancel pending start")
	}
}

func TestHeatingLimits(t *testing.T) {
	for _, test := range []struct {
		temperature string
		want        string
	}{{"20", "Симуляция"}, {"50", "достигнута"}, {"58", "достигнута"}} {
		a, e := mockHome(t)
		check(t, e.toggle("boiler-evening.yaml", true))
		now := time.Date(2026, 12, 29, 19, 0, 0, 0, e.loc)
		check(t, a.receive("tank", []byte(`{"temperature":`+test.temperature+`}`), false, now.UnixMilli()))
		check(t, a.receive("switch", []byte(`{"state":"OFF"}`), false, now.UnixMilli()))
		e.tick(context.Background(), now)
		r := e.rules["boiler-evening.yaml"]
		if len(r.Runs) != 1 || !strings.Contains(r.Runs[0].Message+r.Runs[0].Result.Reason, test.want) {
			t.Fatal(test, r)
		}
	}
}

func TestStateCheckInterval(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	file := filepath.Join(e.dir, id)
	original := e.rules[id].Source
	change := func(d string) {
		check(t, os.WriteFile(file, []byte(strings.Replace(original, "check_interval: 5m", "check_interval: "+d, 1)), 0600))
		e.reload()
	}
	check(t, e.toggle(id, true))
	change("10m")
	start := time.Now()
	for _, m := range []int{0, 5, 9, 10, 11, 12, 20} {
		now := start.Add(time.Duration(m) * time.Minute)
		body := `{"state":"ON","power":0}`
		if m == 11 {
			body = `{"state":"OFF","power":0}`
		}
		check(t, a.receive("switch", []byte(body), false, now.UnixMilli()))
		e.tick(context.Background(), now)
		if got := simulatedCommands(e.rules[id]); got != m/10 || len(e.rules[id].Runs) != m/10+1 {
			t.Fatalf("minute %d: %d decisions", m, got)
		}
	}
	change("0s")
	if e.rules[id].problem == "" || *e.rules[id].cfg.CheckInterval != 10*time.Minute {
		t.Fatal("invalid interval replaced valid rule")
	}
	change("5m")
	if e.rules[id].problem != "" || !e.rules[id].nextCheck.IsZero() {
		t.Fatal("timer not reset")
	}
	legacy := strings.Replace(original, "check_interval: 5m\n", "", 1)
	cfg, err := decodeConfig(legacy, e.names)
	check(t, err)
	if cfg.CheckInterval != nil {
		t.Fatal("unexpected legacy interval")
	}
}

func TestCheckTimes(t *testing.T) {
	a, e := mockHome(t)
	const off = "boiler-off.yaml"
	for id := range e.rules {
		check(t, e.toggle(id, true))
	}
	now := time.Date(2026, 12, 31, 18, 59, 0, 0, e.loc)
	check(t, a.receive("tank", []byte(`{"temperature":22}`), false, now.UnixMilli()))
	check(t, a.receive("switch", []byte(`{"state":"OFF","power":0}`), false, now.UnixMilli()))
	tick := func(at time.Time) { e.tick(context.Background(), at) }
	tick(now)
	tick(now.Add(time.Second))
	state := e.rules[off]
	if len(state.Runs) != 1 || state.LastCheck != now.UnixMilli() || !state.checkDue(now).Equal(now.Add(5*time.Minute)) {
		t.Fatal(state)
	}
	check(t, e.toggle(off, false))
	if !state.checkDue(now).IsZero() || state.LastCheck != now.UnixMilli() {
		t.Fatal(state)
	}
	heat := e.rules["boiler-evening.yaml"]
	calc := now.Add(time.Minute)
	if heat.LastCheck != 0 || !heat.checkDue(now).Equal(calc) {
		t.Fatal(heat)
	}
	tick(calc)
	tick(calc.Add(5 * time.Minute))
	due := calc.Add(12 * time.Minute)
	if heat.LastCheck != calc.UnixMilli() || !heat.checkDue(calc).Equal(due) {
		t.Fatal(heat)
	}
	tick(due)
	if heat.LastCheck != due.UnixMilli() || !heat.checkDue(due).Equal(calc.AddDate(0, 0, 1)) {
		t.Fatal(heat)
	}
	scheduled := e.rules["boiler-check.yaml"]
	at := atTime(now, "21:45")
	if scheduled.LastCheck != 0 || !scheduled.checkDue(now).Equal(at) {
		t.Fatal(scheduled)
	}
	check(t, a.receive("tank", []byte(`{"temperature":51}`), false, at.UnixMilli()))
	tick(at)
	tick(at.Add(time.Second))
	if scheduled.LastCheck != at.UnixMilli() || !scheduled.checkDue(at).Equal(at.AddDate(0, 0, 1)) {
		t.Fatal(scheduled)
	}
	restored, err := newEngine(a, e.dir, "Europe/Moscow", true)
	check(t, err)
	if restored.rules[off].LastCheck != now.UnixMilli() || restored.rules["boiler-check.yaml"].LastCheck != at.UnixMilli() {
		t.Fatal("missing last check after restart")
	}
}

func TestLastResultSnapshot(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	check(t, e.toggle(id, true))
	now := time.Now()
	step := func(minute int, body string) *checkResult {
		at := now.Add(time.Duration(minute) * time.Minute)
		check(t, a.receive("switch", []byte(body), false, at.UnixMilli()))
		e.tick(context.Background(), at)
		return e.rules[id].LastResult
	}
	first := step(0, `{"state":"ON","power":1200}`)
	if !strings.Contains(first.Reason, "0 с из 5 мин") || !strings.Contains(first.Readings[1], "1200 Вт") {
		t.Fatal(first)
	}
	if step(4, `{"power":0}`) != first || !strings.Contains(first.Readings[1], "1200 Вт") {
		t.Fatal("MQTT changed the previous result")
	}
	short := step(5, `{"power":0}`)
	if !strings.Contains(short.Reason, "1 мин из 3 мин") {
		t.Fatal(short)
	}
	loaded, err := e.load(id)
	check(t, err)
	if len(loaded.Runs) != 2 || loaded.Runs[1].Result.Reason != first.Reason || !strings.Contains(loaded.Runs[1].Result.Readings[1], "1200 Вт") || loaded.Runs[0].Result.Reason != short.Reason {
		t.Fatal(loaded.Runs)
	}
	if loaded.LastResult.Reason != short.Reason || loaded.LastCheck != e.rules[id].LastCheck {
		t.Fatal(loaded)
	}
	missing := step(10, `{"power":null}`)
	if !strings.Contains(missing.Reason, "Нет свежей мощности") || strings.Contains(missing.Readings[1], "0 Вт") {
		t.Fatal(missing)
	}
}

func TestLastResultSchedule(t *testing.T) {
	for _, tc := range []struct {
		temperature, outcome, reason string
		dry, failed                  bool
	}{
		{"45", "Не сработала", "ниже 45 °C", true, false},
		{"44", "Симуляция", "Все условия выполнены", true, false},
		{"44", "только для чтения", "Все условия выполнены", false, true},
	} {
		a, e := mockHome(t)
		const id = "boiler-check.yaml"
		e.dry = tc.dry
		check(t, e.toggle(id, true))
		now := time.Date(2026, 12, 29, 21, 45, 0, 0, e.loc)
		check(t, a.receive("tank", []byte(`{"temperature":`+tc.temperature+`}`), false, now.UnixMilli()))
		check(t, a.receive("switch", []byte(`{"state":"OFF"}`), false, now.UnixMilli()))
		e.tick(context.Background(), now)
		r := e.rules[id].LastResult
		if runs := e.rules[id].Runs; len(runs) != 1 || runs[0].Result != r || runs[0].Failed != tc.failed {
			t.Fatal(runs)
		}
		if !strings.Contains(r.Outcome, tc.outcome) || r.Failed != tc.failed || !strings.Contains(r.Reason, tc.reason) || !strings.Contains(r.Readings[0], tc.temperature+" °C") {
			t.Fatal(r)
		}
	}
}

func TestCheckJournalRetention(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	check(t, e.toggle(id, true))
	r := e.rules[id]
	r.cfg.CheckInterval = nil
	start := time.Now().Truncate(time.Minute)
	check(t, a.receive("switch", []byte(`{"state":"OFF","power":0}`), false, start.UnixMilli()))
	for i := 0; i <= 60; i++ {
		e.tick(context.Background(), start.Add(time.Duration(i)*time.Second))
		if i == 59 {
			saved, err := e.load(id)
			check(t, err)
			if len(saved.Runs) != 1 || saved.LastCheck != start.UnixMilli() {
				t.Fatal("routine checks wrote to SQLite before the next minute")
			}
		}
	}
	saved, err := e.load(id)
	check(t, err)
	if len(saved.Runs) != 30 {
		t.Fatal(len(saved.Runs))
	}
	for i, run := range saved.Runs {
		if run.At != start.Add(time.Duration(60-i)*time.Second).UnixMilli() || run.Result == nil || run.Result.Reason == "" || len(run.Result.Readings) != 2 {
			t.Fatal(i, run)
		}
	}
}

func TestCheckJournalDoesNotMoveLatch(t *testing.T) {
	a, e := mockHome(t)
	const id = "boiler-off.yaml"
	check(t, e.toggle(id, true))
	r := e.rules[id]
	start := time.Now()
	for _, m := range []int{0, 5, 10, 15} {
		at := start.Add(time.Duration(m) * time.Minute)
		check(t, a.receive("switch", []byte(`{"state":"ON","power":0}`), false, at.UnixMilli()))
		e.tick(context.Background(), at)
	}
	if len(r.Runs) != 4 || simulatedCommands(r) != 1 || r.LatchedAt != start.Add(5*time.Minute).UnixMilli() {
		t.Fatal(r.Runs)
	}
	// A new power cycle between two checks must allow firing again.
	check(t, a.receive("switch", []byte(`{"power":100}`), false, start.Add(16*time.Minute).UnixMilli()))
	check(t, a.receive("switch", []byte(`{"power":0}`), false, start.Add(17*time.Minute).UnixMilli()))
	e.tick(context.Background(), start.Add(20*time.Minute))
	if simulatedCommands(r) != 2 || len(r.Runs) != 5 {
		t.Fatal(r.Runs)
	}
}
