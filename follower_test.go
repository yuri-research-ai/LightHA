package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func followerFixture(t *testing.T, now time.Time) (ruleConfig, map[string]Card) {
	t.Helper()
	cfg, err := decodeConfig(automationExample(t, "t3-mirror"), map[string]string{"living2": "T2", "living3": "T3"})
	check(t, err)
	cards := map[string]Card{}
	for _, id := range []string{"living2", "living3"} {
		on, active := true, id == "living2"
		cards[id] = Card{Config: Config{ID: id, Name: id, Running: "running_state", Setpoint: "occupied_heating_setpoint", Power: "system_mode", On: "heat", Off: "off", Min: 8, Max: 28, Step: 0.5}, Active: &active, Enabled: &on, ActiveAt: now.UnixMilli(), powerTime: now.UnixMilli(), CanPower: true, CanSet: true, control: id, thermo: thermostatState{compatible: true, mode: "manual"}}
	}
	return cfg, cards
}
func TestFollowHeating(t *testing.T) {
	now := time.Now()
	cfg, cards := followerFixture(t, now)
	if *cfg.CheckInterval != time.Minute || !cfg.DryRun || !cfg.followsHeating() {
		t.Fatal(cfg)
	}
	r := rule{cfg: cfg}
	for _, tc := range []struct {
		master, follower bool
		mode             string
		target           float64
	}{
		{true, true, "", 0}, {false, false, "", 0}, {false, true, "off", 8}, {true, false, "heat", 28},
	} {
		*cards["living2"].Active = tc.master
		*cards["living3"].Active = tc.follower
		fire, _ := r.decide(now, cards)
		if fire != (tc.mode != "") || len(r.LastResult.Readings) != 3 || r.LastResult.Reason == "" {
			t.Fatal(tc, r.LastResult)
		}
		if !fire {
			continue
		}
		dst, src := cards["living3"], cards["living2"]
		fields := dst.fields(r.request)
		if len(fields) != 2 || fields[dst.Power] != tc.mode || fields[dst.Setpoint] != tc.target {
			t.Fatal(fields)
		}
		if !r.request.current([]*Card{&src, &dst}, now.UnixMilli()) {
			t.Fatal("valid snapshot rejected")
		}
		*src.Active = !tc.master
		if r.request.current([]*Card{&src, &dst}, now.UnixMilli()) {
			t.Fatal("master changed before publish")
		}
	}
}
func TestFollowHeatingGuards(t *testing.T) {
	now := time.Now()
	cfg, cards := followerFixture(t, now)
	r := rule{cfg: cfg}
	for _, id := range []string{"living2", "living3"} {
		good := cards[id]
		for _, change := range []func(*Card){
			func(c *Card) { c.Active = nil },
			func(c *Card) { c.ActiveAt = 0 },
			func(c *Card) { c.ActiveAt -= 3600000 },
			func(c *Card) { c.controlOffline = true },
			func(c *Card) { c.Running = "" },
		} {
			bad := good
			change(&bad)
			cards[id] = bad
			if fire, _ := r.decide(now, cards); fire || r.LastResult.Outcome != "Проверка отложена" {
				t.Fatal(id, r.LastResult)
			}
		}
		cards[id] = good
	}
	dst := cards["living3"]
	*dst.Enabled = false
	dst.Active = nil
	cards["living3"] = dst
	if fire, _ := r.decide(now, cards); !fire || !*r.request.Power {
		t.Fatal("cannot start from off", r.LastResult)
	}
	dst.CanSet = false
	cards["living3"] = dst
	if fire, _ := r.decide(now, cards); fire {
		t.Fatal("partial command")
	}
}
func TestFollowerIntervalPauseAndSchedule(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	_, cards := followerFixture(t, now)
	a, e := mockHome(t)
	e.dry = false
	for id, c := range cards {
		a.cards = append(a.cards, &c)
		e.names[id] = c.Name
	}
	const file = "t3-mirror.yaml"
	check(t, os.WriteFile(filepath.Join(e.dir, file), []byte(automationExample(t, "t3-mirror")), 0600))
	e.reload()
	check(t, e.toggle(file, true))
	r := e.rules[file]
	tick := func(sec int) { e.tick(context.Background(), now.Add(time.Duration(sec)*time.Second)) }
	tick(0)
	tick(59)
	if r.Count != 1 || simulatedCommands(r) != 1 {
		t.Fatal(r.LastResult)
	}
	tick(60)
	if r.Count != 2 {
		t.Fatal(r.Count)
	}
	r.Pause = now.Add(3 * time.Minute).UnixMilli()
	tick(120)
	if r.Count != 2 {
		t.Fatal("pause ignored")
	}
	tick(180)
	if r.Count != 3 {
		t.Fatal("resume failed")
	}
	program, err := decodeConfig(automationExample(t, "thermostat-living3"), e.names)
	check(t, err)
	if !e.effectiveConfig(program).following {
		t.Fatal("schedule would correct follower target")
	}
	program.DryRun = false
	if e.effectiveConfig(program).following {
		t.Fatal("dry rule changed live schedule")
	}
	r.cfg.DryRun = false
	if !e.effectiveConfig(program).following {
		t.Fatal("live schedule conflict")
	}
	check(t, e.toggle(file, false))
	if e.effectiveConfig(program).following {
		t.Fatal("schedule did not resume")
	}
}
func TestFollowHeatingValidation(t *testing.T) {
	source := automationExample(t, "t3-mirror")
	for _, bad := range []string{strings.Replace(source, "master: living2", "", 1), strings.Replace(source, "living2", "living3", 1), source + "  power: true\n", source + "  setpoint: master\n", source + "  copy_power: true\n", strings.Replace(source, "reassert", "state", 1)} {
		if _, err := decodeConfig(bad, map[string]string{"living2": "T2", "living3": "T3"}); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestFollowHeatingIgnoresProgramTargetOnly(t *testing.T) {
	now := time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC)
	c := scheduledCard(t, now)
	*c.Target = c.Max
	cfg := bedroomSchedule(t)
	cfg.following = true
	r := rule{cfg: cfg, savedRule: savedRule{ClockDay: now.Format(time.DateOnly)}}
	cards := map[string]Card{"bedroom": c}
	if fire, _ := r.decide(now, cards); fire {
		t.Fatal("weekly rule tried to restore its target", r.LastResult)
	}
	*c.calibration = 0
	if fire, _ := r.decide(now, cards); !fire || r.request.maintenance.offset == nil {
		t.Fatal("calibration disabled", r.LastResult)
	}
}
