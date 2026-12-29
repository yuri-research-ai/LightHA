package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func featureHome(t *testing.T) (*app, *engine, string) {
	t.Helper()
	a, e := mockHome(t)
	a.rules = e
	var path string
	check(t, a.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path))
	t.Setenv("TELEGRAM_ENABLED", "0")
	t.Setenv("WEB_PASSWORD", "")
	t.Setenv("WEB_PASSWORD_FILE", "")
	t.Setenv("CONTROL_CIDRS", "")
	check(t, a.setup(path))
	return a, e, path
}
func api(t *testing.T, a *app, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-LightHA", "1")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, req)
	return w
}
func TestEnergyAndForecast(t *testing.T) {
	t.Setenv("DAY_RATE", "8")
	t.Setenv("NIGHT_RATE", "2")
	t.Setenv("NIGHT_START", "23")
	t.Setenv("NIGHT_END", "7")
	ts := time.Date(2026, 1, 1, 22, 30, 0, 0, time.UTC).UnixMilli()
	h := history{Events: [][2]int64{{ts - 1, 0}, {ts, 1}, {ts + 3600000, 0}}, Points: [][]any{{ts, 20.0}, {ts + 1800000, 25.0}, {ts + 3600000, 30.0}}}
	e := assess(h, history{}, Config{RatedWatts: 2000}, ts, ts+3600000, time.UTC)
	if !e.Estimated || e.KWh != 2 || e.Cost != 10 || e.Hours != 1 || !e.Cycles[0].Usable || e.Cycles[0].Rate != 6 {
		t.Fatal(e)
	}
	e = assess(h, history{Points: [][]any{{ts, 1000.0}, {ts + 1800000, 0.0}}}, Config{RatedWatts: 2000}, ts, ts+3600000, time.UTC)
	if e.Estimated || e.KWh != 0.5 || e.Cost != 4 || e.Coverage != 1 {
		t.Fatal(e)
	}
	cs := []cycle{{Rate: 4, Usable: true}, {Rate: 5, Usable: true}, {Rate: 8, Usable: true}, {Rate: 10}}
	if v, n := learned(cs, 6); v != 5 || n != 3 {
		t.Fatal(v, n)
	}
	if v, _ := learned(cs[:2], 6); v != 6 {
		t.Fatal(v)
	}
	h.Points[1][1] = 17.0
	if assess(h, history{}, Config{}, ts, ts+3600000, time.UTC).Cycles[0].Usable {
		t.Fatal("draw-off included")
	}
}
func TestRulePolicy(t *testing.T) {
	names := map[string]string{"boiler": "Boiler", "air": "Air"}
	cfg, err := decodeConfig(`name: Test
type: state
check_interval: 5m
days: [1,2]
windows: [{start: "09:00", end: "21:00"}]
cooldown: 30m
timeout: 3s
daily_limit: 2
priority: 1
any: true
conditions:
 - {sensor: air, metric: humidity, below: 40, hysteresis: 3}
 - {sensor: air, metric: temperature, below: 20}
action: {device: boiler, power: true}
`, names)
	check(t, err)
	r := rule{cfg: cfg, savedRule: savedRule{Source: "test", Enabled: true}}
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	if cfg.active(now) || !r.checkDue(now).Equal(now.Add(time.Hour)) {
		t.Fatal(r.checkDue(now))
	}
	at := now.UnixMilli()
	v := 42.0
	temp := 22.0
	cards := map[string]Card{"air": {Humidity: &v, HumidityAt: at, Value: &temp, tempLive: at}}
	if ok, _, _ := r.evaluate(cards, at); ok {
		t.Fatal("threshold")
	}
	r.Latched = true
	if ok, _, _ := r.evaluate(cards, at); !ok {
		t.Fatal("hysteresis")
	}
	if r.block(now, override{Until: at + 1}, nil, cards) != "Ручное управление" {
		t.Fatal("hold")
	}
	r.CountDay = now.Format(time.DateOnly)
	r.Count = 2
	if !strings.Contains(r.block(now, override{}, nil, cards), "лимит") {
		t.Fatal("limit")
	}
	if _, err := decodeConfig("name: test\ntype: state\nprotective: true\naction: {power: true, device: boiler}", names); err == nil {
		t.Fatal("unsafe protective rule")
	}
}
func TestBackupAndOverrides(t *testing.T) {
	a, e, path := featureHome(t)
	a.write = true
	const id = "boiler-off.yaml"
	check(t, e.toggle(id, true))
	now := time.Now()
	check(t, a.setOverride("boiler", override{Until: now.Add(time.Hour).UnixMilli(), Stop: now.Add(time.Hour).UnixMilli()}))
	cfg := filepath.Join(t.TempDir(), "home.json")
	t.Setenv("CONFIG", cfg)
	check(t, os.WriteFile(cfg, []byte(`[{"ID":"boiler","Name":"Тест","Sensor":"tank","Control":"switch","Icon":"boiler"}]`), 0600))
	a.cards = nil // Startup restores timers before reading home.json.
	check(t, a.readCards())
	check(t, a.setup(path))
	if a.ops.overrides["boiler"].Stop == 0 {
		t.Fatal("timer lost")
	}
	check(t, os.WriteFile(cfg, []byte("[]"), 0600))
	if a.readCards() == nil || len(a.cards) != 1 {
		t.Fatal("bad config applied")
	}
	e.tick(context.Background(), now)
	check(t, a.backup(now))
	dir := filepath.Join(filepath.Dir(path), "backups", now.Format(time.DateOnly))
	for file, table := range map[string]string{filepath.Base(path): "automations", "automation-journal.db": "runs"} {
		db, err := sql.Open("sqlite", filepath.Join(dir, file))
		check(t, err)
		var n int
		check(t, db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		db.Close()
		if n == 0 {
			t.Fatal("empty backup", file)
		}
	}
}
func TestReadOnlyReplayAndControl(t *testing.T) {
	a, e, _ := featureHome(t)
	for _, path := range []string{"/api/system", "/api/log", "/api/analysis", "/api/replay?id=boiler-check.yaml&days=7"} {
		w := api(t, a, "GET", path, "")
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if w := api(t, a, "POST", "/api/manage", `{"Op":"preview","ID":"boiler-check.yaml"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "YAML") {
		t.Fatal(w.Body)
	}
	if e.rules["boiler-check.yaml"].LastCheck != 0 {
		t.Fatal("preview mutated state")
	}
	if w := api(t, a, "POST", "/api/manage", `{"Op":"timer","ID":"boiler","Minutes":30}`); w.Code != 403 {
		t.Fatal(w.Code)
	}
	a.ops.password = "test"
	if w := api(t, a, "GET", "/api/system", ""); w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
	if w := api(t, a, "GET", "/health", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
}
func TestSensorValidation(t *testing.T) {
	a, _, _ := featureHome(t)
	at := time.Now().UnixMilli()
	check(t, a.receive("tank", []byte(`{"temperature":300,"humidity":105}`), false, at))
	if a.cards[0].Value != nil || a.cards[0].Humidity != nil {
		t.Fatal("invalid reading accepted")
	}

}

func TestHeatCurveWeights(t *testing.T) {
	var pts [][]any
	var cycles []cycle
	for i := int64(0); i < 3; i++ {
		start := i * 86400000
		pts = append(pts, []any{start, 20.0}, []any{start + 50*60000, 30.0}, []any{start + 120*60000, 40.0})
		cycles = append(cycles, cycle{Start: start, End: start + 120*60000, From: 20, To: 40, Rate: 6, Usable: true})
	}
	curve := heatCurve(pts, cycles, 6)
	if len(curve) != 2 || durationEstimate(25, 45, 6, curve) != 125 || durationEstimate(41, 40, 6, curve) != 0 {
		t.Fatal(curve)
	}
}

func TestReloadAndAlerts(t *testing.T) {
	a, e, _ := featureHome(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "home.json")
	t.Setenv("CONFIG", file)
	check(t, os.WriteFile(file, []byte(`[{"ID":"boiler","Name":"Вода","Sensor":"tank","Control":"switch","Temperature":"temperature","AlertMax":49}]`), 0600))
	check(t, os.Mkdir(filepath.Join(dir, "rooms"), 0700))
	check(t, os.WriteFile(filepath.Join(dir, "rooms", "outside.json"), []byte(`[{"ID":"out","Name":"Улица","Sensor":"outside","Order":-1}]`), 0600))
	check(t, a.readCards())
	a.inventory = true
	a.discover([]device{{Name: "tank"}, {Name: "switch"}, {Name: "outside"}})
	if e.names["boiler"] != "Вода" || a.cards[0].ID != "out" {
		t.Fatal(e.names)
	}
	now := time.Now()
	check(t, a.receive("tank", []byte(`{"temperature":53,"battery":8,"linkquality":54,"password":"hidden"}`), false, now.UnixMilli()))
	alerts := a.alarms(now)
	if alerts["battery:tank"] == "" || alerts["temp:boiler"] == "" || a.ops.reports["tank"].Payload["password"] != nil {
		t.Fatal(alerts)
	}
	check(t, a.receive("tank", []byte(`{"temperature":43,"battery":85}`), false, now.UnixMilli()))
	alerts = a.alarms(now)
	if alerts["battery:tank"] != "" || alerts["temp:boiler"] != "" {
		t.Fatal(alerts)
	}
}

func TestGuardAndMaintenance(t *testing.T) {
	a, _, path := featureHome(t)
	t.Setenv("CONTROL_CIDRS", "127.0.0.1/32")
	check(t, a.setup(path))
	if code := api(t, a, "POST", "/api/manage", `{"ID":"boiler-check.yaml","Op":"preview"}`).Code; code != 403 {
		t.Fatal(code)
	}
	t.Setenv("AUTO_BACKUP", "1")
	a.healthChecks(time.Now())
	if a.ops.integrity != "ok" || strings.HasPrefix(a.ops.backup, "Ошибка") {
		t.Fatal(a.ops.integrity, a.ops.backup)
	}
}

type confirmToken struct{ mqtt.Token }

func (confirmToken) WaitTimeout(time.Duration) bool { return true }
func (confirmToken) Error() error                   { return nil }

type confirmClient struct {
	mqtt.Client
	a    *app
	sent int
}

func (c *confirmClient) IsConnectionOpen() bool { return true }
func (c *confirmClient) Publish(topic string, qos byte, retain bool, payload interface{}) mqtt.Token {
	if topic != "/switch/set" || retain {
		panic("unexpected publication")
	}
	c.sent++
	if err := c.a.receive("switch", payload.([]byte), false, time.Now().UnixMilli()); err != nil {
		panic(err)
	}
	return confirmToken{}
}
func TestTimerExpiryAndLimit(t *testing.T) {
	a, _, path := featureHome(t)
	a.pending = map[string]chan string{}
	client := &confirmClient{a: a}
	a.client = client
	a.write = true
	a.cards[0].Icon = "boiler"
	now := time.Now()
	check(t, a.receive("switch", []byte(`{"state":"OFF"}`), false, now.UnixMilli()))
	w := api(t, a, "POST", "/api/manage", `{"Op":"timer","ID":"boiler","Minutes":30}`)
	if w.Code != 204 || client.sent != 1 || !*a.cards[0].Enabled {
		t.Fatal(w.Code, w.Body)
	}
	check(t, a.setup(path))
	a.timers(context.Background(), now.Add(29*time.Minute))
	if client.sent != 1 {
		t.Fatal("early stop")
	}
	a.timers(context.Background(), now.Add(31*time.Minute))
	a.timers(context.Background(), now.Add(32*time.Minute))
	if client.sent != 2 || *a.cards[0].Enabled || a.ops.overrides["boiler"].Stop != 0 {
		t.Fatal("timer failed")
	}
	off := false
	for i := 1; i <= 12; i++ {
		code, _ := a.send(context.Background(), Command{ID: "boiler", Power: &off})
		if i < 12 && code != 204 || i == 12 && code != 429 {
			t.Fatal(i, code)
		}
	}
}

type mirrorClient struct {
	mqtt.Client
	writes chan string
}

func (m *mirrorClient) IsConnectionOpen() bool { return true }
func (m *mirrorClient) Publish(topic string, qos byte, retain bool, payload interface{}) mqtt.Token {
	if topic != "/living3/set" || retain {
		panic("unexpected climate publication")
	}
	m.writes <- string(payload.([]byte))
	return confirmToken{}
}

func TestQueuedMirror(t *testing.T) {
	a, e := mockHome(t)
	a.pending = map[string]chan string{}
	client := &mirrorClient{writes: make(chan string, 10)}
	a.client = client
	a.write = true
	a.config = []Config{a.cards[0].Config}
	var devices []device
	for _, id := range []string{"living2", "living3"} {
		c := Config{ID: id, Name: id, Sensor: id, Control: id}
		a.cards = append(a.cards, &Card{Config: c})
		a.config = append(a.config, c)
		e.names[id] = id
		d := device{Name: id}
		d.Definition.Exposes = []feature{
			{Property: "local_temperature", Access: 1},
			{Property: "current_heating_setpoint", Access: 7, Min: 5, Max: 35, Step: 0.5},
			{Property: calibrationKey, Access: 7, Min: -10, Max: 10, Step: 0.1},
			{Property: "system_mode", Access: 1, Values: []string{"heat", "off"}},
			{Property: "state", Access: 7, Values: []string{"ON", "OFF"}},
		}
		devices = append(devices, d)
	}
	a.discover(devices)
	if !a.cards[2].CanPower || a.cards[2].Power != "state" {
		t.Fatal(a.cards[2])
	}
	const id = "t3-mirror.yaml"
	src := automationExample(t, "t3-mirror")
	path := filepath.Join(e.dir, id)
	check(t, os.WriteFile(path, []byte(src), 0600))
	e.reload()
	e.dry = false
	check(t, e.toggle(id, true))
	r := e.rules[id]
	now := time.Now().Truncate(time.Second)
	data := []byte(`{"state":"OFF","current_heating_setpoint":22.5,"local_temperature_calibration":-1.5}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); e.workers.Wait() }()
	tick := func(seconds int) { e.tick(ctx, now.Add(time.Duration(seconds)*time.Second)) }
	check(t, a.receive("living2", data, true, now.UnixMilli()))
	tick(0)
	if r.Count != 0 || r.LastResult.Outcome != "Проверка отложена" {
		t.Fatal(r.LastResult)
	}
	check(t, a.receive("living2", data, false, now.UnixMilli()))
	check(t, a.receive("living3", data, false, now.UnixMilli()))
	tick(1)
	tick(2)
	if r.Count != 2 || simulatedCommands(r) != 2 || len(client.writes) != 0 {
		t.Fatal(r.LastResult)
	}
	a.cards[1].targetAt -= 3600000
	tick(3)
	if r.Count != 2 || !strings.Contains(r.LastResult.Reason, "уставка") {
		t.Fatal(r.LastResult)
	}
	a.cards[1].targetAt = now.UnixMilli()
	a.cards[2].calibrationFeature.Access = 1
	tick(4)
	if r.Count != 2 || r.LastResult.Outcome != "Проверка отложена" {
		t.Fatal(r.LastResult)
	}
	a.cards[2].calibrationFeature.Access = 7
	check(t, os.WriteFile(path, []byte(strings.Replace(src, "dry_run: true", "dry_run: false", 1)), 0600))
	e.reload()
	tick(5)
	select {
	case command := <-client.writes:
		var payload map[string]any
		check(t, json.Unmarshal([]byte(command), &payload))
		if len(payload) != 3 || payload["state"] != "OFF" || payload["current_heating_setpoint"] != 22.5 || payload[calibrationKey] != -1.5 {
			t.Fatal(command)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing publication")
	}
	tick(6)
	check(t, a.receive("living3", []byte(`{"state":"OFF","current_heating_setpoint":22.5}`), false, now.UnixMilli()))
	check(t, a.receive("living2", []byte(`{"local_temperature_calibration":null}`), false, now.UnixMilli()))
	e.mu.Lock()
	queued := r.inFlight && r.queued == 1
	e.mu.Unlock()
	if !queued {
		t.Fatal("partial acknowledgement released queue")
	}
	check(t, a.receive("living3", []byte(`{"local_temperature_calibration":-1.5}`), false, now.UnixMilli()))
	e.workers.Wait()
	if r.inFlight || len(client.writes) != 0 || r.queued != 0 || r.LastResult.Outcome != "Проверка отложена" || !strings.Contains(r.Runs[1].Message, "подтверждено") {
		t.Fatal(r.LastResult, r.Runs)
	}
}
