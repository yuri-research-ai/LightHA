package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const multiID = "thermostat-multi.yaml"

func multiSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("examples", multiID))
	check(t, err)
	return string(b)
}

type groupClient struct {
	mqtt.Client
	app              *app
	mu               sync.Mutex
	clocks, programs map[string]int
	silent           string
}

func (c *groupClient) IsConnectionOpen() bool { return true }
func (c *groupClient) Publish(topic string, qos byte, retain bool, payload any) mqtt.Token {
	zone := strings.TrimSuffix(strings.TrimPrefix(topic, "/"), "/set")
	body := payload.([]byte)
	var fields map[string]any
	if retain || json.Unmarshal(body, &fields) != nil {
		panic("bad group publish")
	}
	c.mu.Lock()
	if fields["command"] != nil {
		c.clocks[zone]++
		c.mu.Unlock()
		return confirmToken{}
	}
	if fields["programming_mode"] == nil || fields[calibrationKey] != -4.0 {
		panic("missing program or calibration")
	}
	c.programs[zone]++
	c.mu.Unlock()
	if zone != c.silent {
		if err := c.app.receive(zone, body, false, time.Now().UnixMilli()); err != nil {
			panic(err)
		}
	}
	return confirmToken{}
}

func groupHome(t *testing.T, now time.Time, dry bool) (*engine, *groupClient) {
	t.Helper()
	a, base, _ := featureHome(t)
	a.write = true
	a.pending = map[string]chan string{}
	client := &groupClient{app: a, clocks: map[string]int{}, programs: map[string]int{}}
	a.client = client
	for _, zone := range []string{"living1", "kitchen"} {
		c := scheduledCard(t, now)
		c.ID, c.Name, c.control = zone, zone, zone
		c.FreshMinutes = 180
		*c.Enabled = false
		a.cards = append(a.cards, &c)
	}
	source := multiSource(t)
	if !dry {
		source = strings.Replace(source, "dry_run: true", "dry_run: false\ntimeout: 1s", 1)
	}
	check(t, os.WriteFile(filepath.Join(base.dir, multiID), []byte(source), 0600))
	e, err := newEngine(a, base.dir, "UTC", false)
	check(t, err)
	a.rules = e
	check(t, e.toggle(multiID, true))
	return e, client
}

func TestThermostatGroupIndependentConfirmation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	e, client := groupHome(t, now, false)
	client.silent = "kitchen"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.tick(ctx, now)
	// The healthy unit must finish while the other is still waiting for its ack.
	r := e.rules[multiID]
	deadline := time.Now().Add(900 * time.Millisecond)
	for {
		e.mu.Lock()
		ok := r.progress("living1").Installed == r.cfg.Weekly.encode() && r.syncing["kitchen"] != 0
		e.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("kitchen held up living1")
		}
		time.Sleep(time.Millisecond)
	}
	e.workers.Wait()
	if len(r.Runs) != 2 || !r.Runs[0].Failed || r.Runs[1].Failed || r.LastResult != r.Runs[0].Result || r.progress("kitchen").Installed != (programData{}) {
		t.Fatal(r.Runs)
	}
	for _, run := range r.Runs {
		if run.Result.Readings[0] != run.Device || client.clocks[run.Device] != 1 || client.programs[run.Device] != 1 || r.progress(run.Device).ClockDay != now.Format(time.DateOnly) {
			t.Fatal(run, client.clocks, client.programs)
		}
	}
	again, err := newEngine(e.app, e.dir, "UTC", false)
	check(t, err)
	r = again.rules[multiID]
	if len(r.Runs) != 2 || r.Runs[1].Device != "living1" || r.Runs[1].Failed || !r.Runs[0].Failed {
		t.Fatal(r.Runs)
	}
	again.tick(ctx, now.Add(5*time.Minute))
	again.workers.Wait()
	if client.programs["living1"] != 1 || client.programs["kitchen"] != 1 || !strings.Contains(r.Runs[0].Result.Reason, "раза в час") {
		t.Fatal(r.Runs, client.programs)
	}
}

func TestThermostatGroupLimitsAndReload(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	e, client := groupHome(t, now, false)
	ctx := context.Background()
	tick := func(at time.Time) { e.tick(ctx, at); e.workers.Wait() }
	r := e.rules[multiID]
	good := r.cfg.Weekly.encode()
	kitchen := e.app.cards[2]
	kitchen.thermo.program = &good
	tick(now)
	if client.programs["living1"] != 1 || client.programs["kitchen"] != 0 || client.clocks["kitchen"] != 1 {
		t.Fatal(client.programs, client.clocks)
	}
	kitchen.thermo.program[2] = 19
	tick(now.Add(5 * time.Minute))
	if client.programs["living1"] != 1 || client.programs["kitchen"] != 1 {
		t.Fatal(client.programs)
	}
	// A hot edit must reach both devices without bypassing either write limit.
	changed := strings.Replace(r.Source, "temperature: 22", "temperature: 23", 1)
	check(t, os.WriteFile(filepath.Join(e.dir, multiID), []byte(changed), 0600))
	e.reload()
	tick(now.Add(time.Hour))
	if client.programs["living1"] != 2 || client.programs["kitchen"] != 1 {
		t.Fatal(client.programs)
	}
	tick(now.Add(65 * time.Minute))
	if client.programs["living1"] != 2 || client.programs["kitchen"] != 2 {
		t.Fatal(client.programs)
	}
	for _, id := range r.cfg.Devices {
		if r.progress(id).Installed[2] != 23 {
			t.Fatal(id, r.progress(id))
		}
	}
}

func TestThermostatGroupDryAndPreview(t *testing.T) {
	now := time.Now().UTC()
	e, client := groupHome(t, now, true)
	r := e.rules[multiID]
	response := api(t, e.app, "POST", "/api/manage", `{"Op":"preview","ID":"thermostat-multi.yaml"}`)
	var preview struct{ Results []checkResult }
	check(t, json.Unmarshal(response.Body.Bytes(), &preview))
	if len(preview.Results) != 2 || len(r.Runs) != 0 || len(r.Thermostats) != 0 {
		t.Fatal(response.Body.String())
	}
	e.app.cards[1].powerTime = 0
	e.tick(context.Background(), now)
	if r.progress("living1").ClockDay != "" || r.progress("kitchen").ClockDay == "" || simulatedCommands(r) != 1 {
		t.Fatal(r.Thermostats)
	}
	e.app.cards[1].powerTime = now.UnixMilli()
	e.tick(context.Background(), now.Add(5*time.Minute))
	e.workers.Wait()
	if r.progress("living1").ClockDay == "" || simulatedCommands(r) != 2 || len(client.clocks)+len(client.programs) != 0 {
		t.Fatal(r.Thermostats, client)
	}
}

func TestThermostatGroupValidation(t *testing.T) {
	now := time.Now()
	e, _ := groupHome(t, now, true)
	source := multiSource(t)
	for _, bad := range []string{"devices: []", "devices: [missing]", "devices: [living1, living1]", "devices: [living1]\ndevice: kitchen", "device: kitchen\ndevices: []", ""} {
		if _, err := decodeConfig(strings.Replace(source, "devices: [living1, kitchen]", bad, 1), e.names); err == nil {
			t.Fatal(bad)
		}
	}
	check(t, os.WriteFile(filepath.Join(e.dir, "a-overlap.yaml"), []byte(automationExample(t, "thermostat-kitchen")), 0600))
	e.reload()
	other := e.rules["a-overlap.yaml"]
	if other.Source != "" || !strings.Contains(other.problem, "kitchen") || e.rules[multiID].problem != "" {
		t.Fatal(other.problem)
	}
	config := filepath.Join(t.TempDir(), "home.json")
	check(t, os.WriteFile(config, []byte(`[{"ID":"boiler","Name":"Boiler","Sensor":"tank"},{"ID":"kitchen","Name":"Kitchen","Sensor":"kitchen"},{"ID":"living1","Name":"Living","Sensor":"living1"}]`), 0600))
	t.Setenv("CONFIG", config)
	t.Setenv("AUTOMATIONS_DIR", e.dir)
	if err := validateFiles(); err == nil || !strings.Contains(err.Error(), "kitchen") {
		t.Fatal(err)
	}
	c := e.app.cards[1]
	c.model = "unsupported"
	c.thermo.compatible = false
	e.tick(context.Background(), now)
	r := e.rules[multiID]
	if !r.Runs[1].Failed || r.Runs[0].Failed || simulatedCommands(r) != 1 {
		t.Fatal(r.Runs)
	}
}

func TestThermostatZoneBounds(t *testing.T) {
	now := time.Now()
	a := testApp(t)
	a.config[0].Min, a.config[0].Max = 16, 26
	check(t, a.receive("bridge/devices", []byte(`[{"ieee_address":"0xab","friendly_name":"floor","definition":{"model":"ZHT-002","exposes":[{"property":"schedule_mode","access":3},{"property":"programming_mode","access":3},{"property":"current_heating_setpoint","access":7,"value_min":0,"value_max":50,"value_step":0.5}]}}]`), true, now.UnixMilli()))
	check(t, a.receive("floor", []byte(`{"schedule_mode":"auto","system_mode":"heat"}`), false, now.UnixMilli()))
	c := a.cards[0]
	p := bedroomSchedule(t).Weekly.encode()
	if c.Min != 16 || c.Max != 26 || !c.programReady(now.UnixMilli(), p) {
		t.Fatal(c)
	}
	p[2] = 27
	if c.programReady(now.UnixMilli(), p) {
		t.Fatal("slot exceeded zone maximum")
	}
}

func TestThermostatGroupManualAndPolicy(t *testing.T) {
	now := time.Now().UTC()
	e, _ := groupHome(t, now, true)
	r := e.rules[multiID]
	r.cfg.Cooldown = time.Hour
	r.cfg.DailyLimit = 1
	e.app.ops.overrides["living1"] = override{Until: now.Add(time.Hour).UnixMilli()}
	e.tick(context.Background(), now)
	if r.progress("living1").ProgramAttempt != 0 || r.progress("kitchen").ProgramAttempt == 0 || simulatedCommands(r) != 2 {
		t.Fatal(r.Thermostats, r.Runs)
	}
	if !strings.Contains(r.Runs[1].Message, "Синхронизировать часы") || !strings.Contains(r.Runs[0].Message, "расписание") {
		t.Fatal(r.Runs)
	}
}
