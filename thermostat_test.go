package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func bedroomSchedule(t *testing.T) ruleConfig {
	t.Helper()
	cfg, err := decodeConfig(automationExample(t, "thermostat-bedroom"), map[string]string{"bedroom": "Спальня"})
	check(t, err)
	return cfg
}
func TestWeeklySchedule(t *testing.T) {
	cfg := bedroomSchedule(t)
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	for day := 0; day < 7; day++ {
		for hhmm, want := range map[string]int{"05:59": 18, "06:00": 22, "09:59": 22, "10:00": 16, "16:59": 16, "17:00": 22, "22:59": 22, "23:00": 18} {
			slot, _ := cfg.Weekly.current(atTime(now.AddDate(0, 0, day), hhmm))
			if slot.Temperature != want {
				t.Fatal(day, hhmm, slot)
			}
		}
	}
	cfg.Weekly.Sunday[3].Temperature = 15
	if slot, _ := cfg.Weekly.current(now); slot.Temperature != 15 {
		t.Fatal(slot)
	}
	src := automationExample(t, "thermostat-bedroom")
	for _, change := range [][2]string{{"17:00", "10:00"}, {"17:00", "24:00"}, {"temperature: 22", "temperature: 46"}, {"sunday: *daily", "sunday: []"}, {"5m", "5s"}, {"type: thermostat", "type: thermostat\ntime_start: invalid"}} {
		if _, err := decodeConfig(strings.Replace(src, change[0], change[1], 1), map[string]string{"bedroom": "Спальня"}); err == nil {
			t.Fatal(change)
		}
	}
}

func TestMoesWire(t *testing.T) {
	p := bedroomSchedule(t).Weekly.encode()
	for _, bht := range []bool{false, true} {
		raw := p.fields(bht)
		if len(raw) != 36 || bht && (raw["weekdays_p1_hour"] != 6 || raw["sunday_p4_temperature"] != 18) || !bht && (raw["0"] != 6 || raw["47"] != 18) {
			t.Fatal(raw)
		}
		data, err := json.Marshal(raw)
		check(t, err)
		var m map[string]any
		check(t, json.Unmarshal(data, &m))
		if got := parseProgram(m, bht); got == nil || *got != p {
			t.Fatal(m)
		}
		delete(m, programKey(2, bht))
		if parseProgram(m, bht) != nil {
			t.Fatal("accepted incomplete program")
		}
		var s thermostatState
		s.bht = bht
		s.observe(map[string]any{"schedule_mode": "manual", "preset": "hold"}, false, 10)
		if s.mode != "manual" {
			t.Fatal(s)
		}
		s.observe(map[string]any{"schedule_mode": "auto", "preset": "program"}, true, 11)
		if s.mode != "auto" || s.modeAt != 0 {
			t.Fatal(s)
		}
	}
	zone := time.FixedZone("local", 3*3600)
	for _, epoch := range []string{"1970", "2000"} {
		year := 1970
		if epoch == "2000" {
			year = 2000
		}
		body := maintenance{epoch: epoch, zone: zone}.clock(time.Date(year, 1, 1, 0, 0, 1, 0, time.UTC))
		b, err := json.Marshal(body)
		check(t, err)
		if !strings.Contains(string(b), `"payload":[0,0,0,1,0,0,42,49]`) || !strings.Contains(string(b), "mcuSyncTime") {
			t.Fatal(string(b))
		}
	}
}
func scheduledCard(t *testing.T, now time.Time) Card {
	on, target := true, 22.
	at := now.UnixMilli()
	program := bedroomSchedule(t).Weekly.encode()
	return Card{Config: Config{ID: "bedroom", Name: "Спальня", Min: 5, Max: 35, Step: 1}, Enabled: &on, powerTime: at, control: "bedroom", Target: &target, targetAt: at, thermo: thermostatState{compatible: true, writable: true, mode: "auto", modeAt: at, program: &program, programAt: at}}
}

func TestScheduleRepair(t *testing.T) {
	now := time.Date(2026, 1, 5, 6, 5, 0, 0, time.UTC)
	cfg := bedroomSchedule(t)
	decide := func(c Card, at time.Time, day string, attempt int64, wantFire, wantProgram bool) {
		t.Helper()
		r := rule{cfg: cfg, savedRule: savedRule{ClockDay: day, ProgramAttempt: attempt}}
		fire, _ := r.decide(at, map[string]Card{"bedroom": c})
		if fire != wantFire || (r.request.maintenance.program != nil) != wantProgram || r.LastResult.Reason == "" {
			t.Fatalf("fire %v program %v result %+v", fire, r.request.maintenance.program, r.LastResult)
		}
	}
	day := now.Format(time.DateOnly)
	c := scheduledCard(t, now)
	decide(c, now, "", 0, true, false)
	decide(c, now, day, 0, false, false)
	*c.Target = 18
	decide(c, now, day, 0, true, true)
	decide(c, now, day, now.Add(-30*time.Minute).UnixMilli(), false, false)
	c.thermo.mode = "manual"
	decide(c, now, day, 0, false, false)
	decide(c, now, "", 0, true, false)
	c.thermo.mode = "auto"
	c.thermo.modeAt = 0
	decide(c, now, day, 0, false, false)
	c.thermo.modeAt = now.UnixMilli()
	*c.Enabled = false
	decide(c, now, day, 0, false, false)
	*c.Enabled = true
	c.targetAt = 0
	decide(c, now, day, 0, false, false)
	c.thermo.program[2] = 16
	decide(c, now, day, 0, true, true)
	c.thermo.writable = false
	decide(c, now, day, 0, false, false)
	c.controlOffline = true
	decide(c, now, "", 0, false, false)
	early := now.Add(-4 * time.Minute)
	c = scheduledCard(t, early)
	*c.Target = 18
	decide(c, early, day, 0, false, false)
}
func TestScheduleDryRestart(t *testing.T) {
	a, e := mockHome(t)
	now := atTime(time.Now().In(e.loc), "07:00")
	c := scheduledCard(t, now)
	a.cards = append(a.cards, &c)
	const id = "thermostat-bedroom.yaml"
	check(t, os.WriteFile(filepath.Join(e.dir, id), []byte(automationExample(t, "thermostat-bedroom")), 0600))
	var err error
	for i := 0; i < 2; i++ {
		e, err = newEngine(a, e.dir, e.loc.String(), false)
		check(t, err)
		check(t, e.toggle(id, true))
		e.tick(context.Background(), now.Add(time.Duration(i)*5*time.Minute))
		if r := e.rules[id]; r.Count != 1 || simulatedCommands(r) != 1 {
			t.Fatal(r.LastResult)
		}
	}
	now = now.AddDate(0, 0, 1)
	c = scheduledCard(t, now)
	e.tick(context.Background(), now)
	if r := e.rules[id]; r.ClockDay != now.Format(time.DateOnly) || !strings.Contains(r.LastResult.Outcome, "Симуляция") {
		t.Fatal(r.LastResult)
	}
}

func TestManualDuringClockUpdate(t *testing.T) {
	a, _ := mockHome(t)
	now := time.Now()
	card := scheduledCard(t, now)
	card.Power = "system_mode"
	card.On = "heat"
	card.Off = "off"
	a.cards = []*Card{&card}
	a.pending = map[string]chan string{}
	a.write = true
	client := &clockClient{a: a}
	a.client = client
	p := bedroomSchedule(t).Weekly.encode()
	cmd := Command{ID: card.ID, maintenance: &maintenance{epoch: "2000", zone: time.UTC, program: &p}}
	code, _ := a.send(context.Background(), cmd)
	if code != 409 || client.count != 1 || card.thermo.mode != "manual" {
		t.Fatalf("manual change ignored: %d publications %d", code, client.count)
	}
}

type clockClient struct {
	mqtt.Client
	a     *app
	count int
}

func (c *clockClient) IsConnectionOpen() bool { return true }
func (c *clockClient) Publish(topic string, qos byte, retain bool, payload any) mqtt.Token {
	c.count++
	if topic != "/bedroom/set" || retain || !strings.Contains(string(payload.([]byte)), "mcuSyncTime") {
		panic("unexpected command")
	}
	if err := c.a.receive("bedroom", []byte(`{"schedule_mode":"manual"}`), false, time.Now().UnixMilli()); err != nil {
		panic(err)
	}
	return confirmToken{}
}
