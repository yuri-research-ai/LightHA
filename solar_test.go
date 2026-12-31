package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type sunTransport func(*http.Request) (*http.Response, error)

func (f sunTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLimassolDaylight(t *testing.T) {
	now := time.Date(2026, 12, 30, 0, 30, 0, 0, cyprus)
	body := `{"status":"OK","results":{"sunrise":"2026-12-30T04:54:25+00:00","sunset":"2026-12-30T14:46:10+00:00"}}`
	client := &http.Client{Transport: sunTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("date") != "2026-12-30" || req.URL.Host != "api.sunrise-sunset.org" {
			t.Fatal(req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	day, err := fetchSun(context.Background(), client, now.UTC())
	check(t, err)
	if !day.remote || day.rise.Hour() != 6 || day.set.Hour() != 16 || !day.daytime(day.rise) || day.daytime(day.set) || day.next(day.set.Add(-time.Minute), 15*time.Minute) != day.set {
		t.Fatal(day)
	}
	body = strings.ReplaceAll(body, "12-30", "12-29")
	if _, err := fetchSun(context.Background(), client, now); err == nil {
		t.Fatal("accepted wrong date")
	}
	summer := localSun(time.Date(2026, 6, 21, 0, 0, 0, 0, cyprus))
	if summer.rise.Hour() != 5 || summer.set.Hour() != 20 {
		t.Fatal(summer)
	}
}

type solarClient struct {
	mqtt.Client
	a    *app
	mu   sync.Mutex
	sent map[string]int
}

func (c *solarClient) IsConnectionOpen() bool { return true }
func (c *solarClient) Publish(topic string, qos byte, retain bool, payload any) mqtt.Token {
	zone := strings.TrimSuffix(strings.TrimPrefix(topic, "/"), "/set")
	c.mu.Lock()
	c.sent[zone]++
	c.mu.Unlock()
	if err := c.a.receive(zone, payload.([]byte), retain, time.Now().UnixMilli()); err != nil {
		panic(err)
	}
	return confirmToken{}
}

const solarFile = "solar-guard.yaml"

func solarHome(t *testing.T, dry bool) (*app, *engine, *solarClient) {
	t.Helper()
	a, base := mockHome(t)
	a.write = true
	a.pending = map[string]chan string{}
	client := &solarClient{a: a, sent: map[string]int{}}
	a.client = client
	a.cards = append(a.cards, &Card{Config: Config{ID: "outside", Name: "Outside", Temperature: "temperature"}, sensor: "outside"})
	for _, id := range []string{"living1", "living2", "living3", "kitchen", "bedroom", "bathroom"} {
		a.cards = append(a.cards, &Card{Config: Config{ID: id, Name: id, Power: "system_mode", On: "heat", Off: "off"}, control: id, sensor: id, CanPower: true, thermo: thermostatState{compatible: true, canAuto: true, bht: id == "bedroom", mode: "manual"}})
	}
	yaml := automationExample(t, "solar-guard")
	if !dry {
		yaml = strings.Replace(yaml, "dry_run: true", "dry_run: false", 1)
	}
	check(t, os.WriteFile(filepath.Join(base.dir, solarFile), []byte(yaml), 0600))
	e, err := newEngine(a, base.dir, "Asia/Nicosia", false)
	check(t, err)
	check(t, e.toggle(solarFile, true))
	return a, e, client
}

func TestSolarDryRunAndRate(t *testing.T) {
	a, e, client := solarHome(t, true)
	cfg := e.rules[solarFile].cfg
	for _, pair := range [][2]string{{"15m", "0s"}, {"1.5", ".nan"}, {"living2", "living1"}, {"living3", "unknown"}, {"living2", "boiler"}, {"solar_guard", "state"}, {"outside", "missing"}} {
		if _, err := decodeConfig(strings.Replace(automationExample(t, "solar-guard"), pair[0], pair[1], 1), e.names); err == nil {
			t.Fatal(pair)
		}
	}
	now := localSun(time.Now()).rise
	tick := func(at time.Time) { e.tick(context.Background(), at); e.workers.Wait() }
	tick(now.Add(-time.Minute))
	r := e.rules[solarFile]
	if r.LastCheck != 0 || !r.nextCheck.Equal(now) {
		t.Fatal(r)
	}
	check(t, a.receive("outside", []byte(`{"temperature":10}`), false, now.Add(-50*time.Minute).UnixMilli()))
	check(t, a.receive("outside", []byte(`{"temperature":11.25}`), false, now.UnixMilli()))
	tick(now)
	if r.Solar.Active || !strings.Contains(r.LastResult.Reason, "=") {
		t.Fatal(r.LastResult)
	}
	check(t, a.receive("outside", []byte(`{"temperature":12}`), false, now.Add(14*time.Minute).UnixMilli()))
	tick(now.Add(14 * time.Minute))
	if len(r.Runs) != 1 {
		t.Fatal("early check")
	}
	tick(now.Add(*cfg.CheckInterval))
	if !r.Solar.Active || len(r.LastResult.Readings) != 4 || !strings.Contains(r.LastResult.Outcome, "Симуляция") {
		t.Fatal(r.LastResult)
	}
	tick(now.Add(60 * time.Minute))
	if !r.Solar.Active || r.LastResult.Outcome != "Проверка отложена" {
		t.Fatal(r.LastResult)
	}
	tick(localSun(now).set)
	if r.Solar.Active || !strings.Contains(r.LastResult.Outcome, "Auto") || len(client.sent) != 0 {
		t.Fatal(r.LastResult, client.sent)
	}
}

func TestSolarLiveRestoreAndRestart(t *testing.T) {
	a, e, client := solarHome(t, false)
	now := atTime(time.Now().In(cyprus), "12:00")
	check(t, a.receive("outside", []byte(`{"temperature":10}`), false, now.Add(-time.Hour).UnixMilli()))
	check(t, a.receive("outside", []byte(`{"temperature":12}`), false, now.UnixMilli()))
	check(t, a.receive("living2", []byte(`{"system_mode":"off"}`), false, now.UnixMilli()))
	tick := func(at time.Time) { e.tick(context.Background(), at); e.workers.Wait() }
	tick(now)
	r := e.rules[solarFile]
	if !r.Solar.Active || r.LastResult.Failed || len(client.sent) != 6 || client.sent["switch"] != 1 || client.sent["living2"] != 0 {
		t.Fatal(r.LastResult, client.sent)
	}
	var err error
	e, err = newEngine(a, e.dir, "Asia/Nicosia", false)
	check(t, err)
	r = e.rules[solarFile]
	on := true
	follower := ruleConfig{Type: "reassert", Action: &ruleAction{Device: "living3", Power: &on}}
	if e.solarBlock(now, follower, Command{ID: "living3", Power: &on}) == "" {
		t.Fatal("follower can undo shutdown")
	}
	check(t, a.receive("outside", []byte(`{"temperature":11}`), false, now.Add(-45*time.Minute).UnixMilli()))
	check(t, a.receive("outside", []byte(`{"temperature":12}`), false, now.Add(15*time.Minute).UnixMilli()))
	last := a.cards[len(a.cards)-1]
	last.controlOffline = true
	tick(now.Add(15 * time.Minute))
	if r.Solar.Active || !r.LastResult.Failed || len(r.Solar.Restore) != 1 || r.Solar.Restore[0] != last.ID {
		t.Fatal(r.Solar, r.LastResult, client.sent)
	}
	last.controlOffline = false
	tick(now.Add(16 * time.Minute))
	if r.LastResult.Failed || len(r.Solar.Restore) != 0 || client.sent["switch"] != 1 || client.sent["living1"] != 2 || client.sent["living2"] != 1 {
		t.Fatal(r.Solar, r.LastResult, client.sent)
	}
	for _, c := range a.cards[2:] {
		if c.Enabled == nil || !*c.Enabled || c.thermo.mode != "auto" {
			t.Fatal(c.ID, c.thermo.mode)
		}
	}
	tick(localSun(now).set)
	if client.sent["switch"] != 1 || client.sent["living1"] != 2 {
		t.Fatal("unexpected repeat")
	}
}

func TestSolarSunsetWithoutData(t *testing.T) {
	a, e, client := solarHome(t, false)
	now := time.Now().In(cyprus)
	d := localSun(now)
	r := e.rules[solarFile]
	ctx := context.Background()
	check(t, a.receive("outside", []byte(`{"temperature":20}`), false, d.rise.UnixMilli()))
	e.tick(ctx, d.rise)
	if r.Solar.Active || r.LastResult.Reason != "Нет измерения час назад" {
		t.Fatal(r.LastResult)
	}
	r.Solar = solarState{Active: true, Day: now.Format(time.DateOnly)}
	r.nextCheck = d.set
	a.connected = false
	e.tick(ctx, d.set)
	if !r.Solar.Active || len(client.sent) != 0 {
		t.Fatal("offline release")
	}
	a.connected = true
	e.tick(ctx, d.set.Add(time.Minute))
	e.workers.Wait()
	if r.Solar.Active || len(client.sent) != 6 || client.sent["switch"] != 0 || r.LastResult.Failed {
		t.Fatal(r.LastResult, client.sent)
	}
}

func TestSolarNoLiveRestoreFromSimulation(t *testing.T) {
	_, e, c := solarHome(t, false)
	r := e.rules[solarFile]
	r.Simulated = true
	r.Solar = solarState{Active: true}
	e.tick(context.Background(), localSun(time.Now()).set)
	e.workers.Wait()
	if r.Solar.Active || len(c.sent) > 0 {
		t.Fatal(r.Solar, c.sent)
	}
}

func TestSolarControlsAndRetries(t *testing.T) {
	a, e, client := solarHome(t, false)
	r := e.rules[solarFile]
	ctx := context.Background()
	now := time.Now().In(cyprus)
	r.Solar = solarState{Active: true, Day: now.Format(time.DateOnly)}
	gate := ruleConfig{Type: "state", Action: &ruleAction{Device: "kitchen"}}
	on, off := true, false
	if e.solarBlock(now, gate, Command{ID: "kitchen", Power: &on}) == "" || e.solarBlock(now, gate, Command{ID: "kitchen", Power: &off}) != "" {
		t.Fatal("wrong gate policy")
	}
	r.cfg.DryRun = true
	if e.solarBlock(now, gate, Command{ID: "kitchen", Power: &on}) != "" {
		t.Fatal("dry run blocked other rules")
	}
	r.cfg.DryRun = false
	a.cards[2].thermo.canAuto = false
	sunset := localSun(now).set
	for i := range 5 {
		e.tick(ctx, sunset.Add(time.Duration(i)*time.Minute))
		e.workers.Wait()
	}
	if len(r.Runs) != 3 || len(r.Solar.Restore) != 0 || !r.LastResult.Failed || len(client.sent) != 5 {
		t.Fatal(r.Solar, r.LastResult, client.sent)
	}
}
