package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func testApp(t *testing.T) *app {
	cfg := Config{ID: "test", Sensor: "0xab", Name: "thermo"}
	a := &app{db: testDB(t), config: []Config{cfg}, cards: []*Card{{Config: cfg}}, changed: make(chan struct{}), pending: make(map[string]chan string)}
	check(t, a.receive("bridge/devices", []byte(`[{"ieee_address":"0xab","friendly_name":"floor","definition":{"exposes":[{"type":"climate","features":[{"property":"local_temperature","access":1},{"property":"system_mode","access":7,"values":["off","heat"]},{"property":"occupied_heating_setpoint","access":7,"value_min":8,"value_max":28,"value_step":0.5}]}]}}]`), true, 1))
	return a
}
func TestThermostat(t *testing.T) {
	a := testApp(t)
	msg := []byte(`{"local_temperature":21.1123,"occupied_heating_setpoint":24.5,"system_mode":"heat","running_state":"idle"}`)
	check(t, a.receive("floor", msg, true, 5))
	check(t, a.receive("floor", msg, false, 10))
	check(t, a.receive("floor", msg, false, 11))
	c := a.cards[0]
	if *c.Enabled != true || *c.Active != false || *c.Target != 24.5 || *c.Value != 21.1123 {
		t.Fatal(c)
	}
	for _, v := range []float64{7, 29, 23.2} {
		if k, _ := c.command(Command{Target: &v}); k != "" {
			t.Fatal(v)
		}
	}
	target := 23.5
	if k, v := c.command(Command{Target: &target}); k != "occupied_heating_setpoint" || v != target {
		t.Fatal(k, v)
	}
	check(t, a.receive("floor", []byte(`{"running_state":"heat"}`), false, 12))
	check(t, a.receive("floor/availability", []byte(`{"state":"offline"}`), false, 13))
	if k, _ := c.command(Command{Target: &target}); k != "" {
		t.Fatal(k)
	}
	h, err := readHistory(a.db, "test", 0, 14)
	check(t, err)
	if len(h.Points) != 2 || len(h.Events) != 3 || h.Events[2][1] != -1 {
		t.Fatal(h)
	}
}
func TestControlGuard(t *testing.T) {
	a := testApp(t)
	for _, tc := range []struct {
		write  bool
		origin string
		want   int
	}{{false, "", 403}, {true, "https://outside.invalid", 403}, {true, "", 422}} {
		a.write = tc.write
		req := httptest.NewRequest("POST", "/api/control", strings.NewReader(`{"ID":"test","Target":500}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LightHA", "1")
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}

func TestRestoreAfterCrash(t *testing.T) {
	a := testApp(t)
	msg := []byte(`{"local_temperature":21,"running_state":"heat"}`)
	for _, ts := range []int64{1000, 2000} {
		check(t, a.receive("floor", msg, false, ts))
	}
	cards := []*Card{{Config: a.config[0]}}
	check(t, restore(a.db, cards))
	h, err := readHistory(a.db, "test", 0, 3000)
	check(t, err)
	if *cards[0].Value != 21 || cards[0].Updated != 2000 || len(h.Events) != 2 || h.Events[1] != [2]int64{2000, -1} {
		t.Fatal(h)
	}
}

func TestRetainedBeforeDirectory(t *testing.T) {
	a := testApp(t)
	a.disconnect()
	check(t, a.receive("floor", []byte(`{"temperature":22.4}`), true, 1))
	check(t, a.receive("bridge/devices", []byte(`[{"ieee_address":"0xab","friendly_name":"floor"}]`), true, 2))
	if a.cards[0].Value == nil || *a.cards[0].Value != 22.4 || a.cards[0].Updated != 0 {
		t.Fatal(a.cards[0])
	}
	h, err := readHistory(a.db, "test", 0, 10)
	check(t, err)
	if len(h.Points) != 0 {
		t.Fatal("retained replay inserted historical point")
	}
}

func TestHeatingStatusBetweenTransitions(t *testing.T) {
	a := testApp(t)
	c := a.cards[0]
	const later int64 = 4 * 60 * 60 * 1000
	send := func(ts int64, raw string) { t.Helper(); check(t, a.receive("floor", []byte(raw), false, ts)) }
	send(1, `{"system_mode":"heat","running_state":"heat"}`)
	send(later, `{"system_mode":"heat","local_temperature":21}`)
	if c.Active == nil || !*c.Active || c.ActiveAt != 1 {
		t.Fatalf("unchanged heating lost or timestamp refreshed: %+v", c)
	}
	send(later+1, `{"running_state":"idle"}`)
	if c.Active == nil || *c.Active {
		t.Fatal("idle did not clear heating")
	}
	send(later+2, `{"running_state":"heat"}`)
	send(later+3, `{"system_mode":"off"}`)
	send(later+4, `{"system_mode":"heat"}`)
	if c.Active != nil && *c.Active {
		t.Fatal("previous heating cycle leaked after power on")
	}
	send(later+5, `{"running_state":"heat"}`)
	send(later+6, `{"running_state":null}`)
	if c.Active != nil {
		t.Fatal("unknown running_state still shows heating")
	}
	send(later+7, `{"running_state":"heat"}`)
	check(t, a.receive("floor/availability", []byte("offline"), false, later+8))
	if c.Active != nil || c.Enabled != nil {
		t.Fatal("offline still shows heating")
	}
}

func TestHeatingSnapshotAndPowerFreshness(t *testing.T) {
	a := testApp(t)
	check(t, a.receive("floor", []byte(`{"system_mode":"heat","running_state":"heat"}`), true, 1))
	c := a.cards[0]
	if c.Active == nil || !*c.Active || c.ActiveAt != 0 || c.powerTime != 0 {
		t.Fatal("expected display-only retained heating")
	}
	h, err := readHistory(a.db, c.ID, 0, 10)
	check(t, err)
	if len(h.Events) != 0 {
		t.Fatal("retained heating recorded")
	}
	a, _ = mockHome(t)
	a.inventory = true
	c = a.cards[0]
	data := []byte(`{"state":"ON","power":1500}`)
	check(t, a.receive("switch", data, true, 1))
	if c.Watts == nil || *c.Watts != 1500 || c.WattTime != 0 {
		t.Fatal("expected cached power")
	}
	if _, err := reading("power_w", *c, 2); err == "" {
		t.Fatal("rule trusted retained power")
	}
	check(t, a.receive("switch", data, false, 3))
	check(t, a.receive("switch", []byte(`{"state":"ON"}`), false, 14400000))
	if c.Watts == nil || *c.Watts != 1500 {
		t.Fatal("repeated ON lost last known power")
	}
	if _, err := reading("power_w", *c, 14400000); err == "" {
		t.Fatal("repeated ON refreshed power for rules")
	}
	check(t, a.receive("switch", []byte(`{"power":0}`), false, 14400001))
	if c.Watts == nil || *c.Watts != 0 {
		t.Fatal("zero power ignored")
	}
	a.disconnect()
	if c.Watts != nil || c.Enabled != nil {
		t.Fatal("offline power retained")
	}
}
