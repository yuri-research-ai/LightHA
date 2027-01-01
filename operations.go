package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type operations struct {
	bursts                   map[string][]time.Time
	baseline                 int64
	token                    string
	started                  time.Time
	path, password           string
	networks                 []netip.Prefix
	devices                  []device
	reports                  map[string]*report
	messages                 int64
	overrides                map[string]override
	timerTried               map[string]time.Time
	loc                      *time.Location
	issue, backup, integrity string
	lastCompact, lastPrune   int64
	alarms                   map[string]string
	tasks                    sync.Mutex
}
type report struct {
	Name, Model, Vendor, IEEE string
	Last, Count               int64
	Battery, LQI              *float64
	Available                 *bool
	Payload                   map[string]any
	Cards                     []string
}
type override struct{ Until, Stop int64 }
type logItem struct {
	At                      int64
	Device, Source, Message string
	OK                      bool
}

func secret(k string) string {
	if path := os.Getenv(k + "_FILE"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			log.Fatal(err)
		}
		if strings.TrimSpace(string(b)) == "" {
			log.Fatalf("empty secret %s", k)
		}
		return strings.TrimSpace(string(b))
	}
	return os.Getenv(k)
}
func (a *app) setup(path string) error {
	o := &a.ops
	o.started = time.Now()
	o.path = path
	o.baseline = fileSize(path)
	if os.Getenv("TELEGRAM_ENABLED") == "1" && !a.demo {
		o.token = secret("TELEGRAM_TOKEN")
		if o.token == "" || os.Getenv("TELEGRAM_CHAT") == "" {
			return fmt.Errorf("Telegram token and chat required")
		}
	}
	o.password = secret("WEB_PASSWORD")
	o.reports = map[string]*report{}
	o.alarms = map[string]string{}
	o.bursts = map[string][]time.Time{}
	o.timerTried = map[string]time.Time{}
	o.overrides = map[string]override{}
	var err error
	if o.loc, err = time.LoadLocation(env("HOME_TZ", "UTC")); err != nil {
		return err
	}
	for _, cidr := range strings.FieldsFunc(os.Getenv("CONTROL_CIDRS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return err
		}
		o.networks = append(o.networks, p)
	}
	rows, err := a.db.Query("SELECT id,until,stop FROM overrides")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var v override
		if err = rows.Scan(&id, &v.Until, &v.Stop); err != nil {
			return err
		}
		o.overrides[id] = v
	}
	return rows.Err()
}
func (a *app) access(w http.ResponseWriter, r *http.Request) bool {
	if pass := a.ops.password; pass != "" {
		user, p, ok := r.BasicAuth()
		if !ok || user != "home" || subtle.ConstantTimeCompare([]byte(p), []byte(pass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="LightHA"`)
			http.Error(w, "authentication required", 401)
			return false
		}
	}
	if r.Method == "POST" {
		if len(a.ops.networks) > 0 {
			addr, _ := netip.ParseAddrPort(r.RemoteAddr)
			allowed := false
			for _, p := range a.ops.networks {
				allowed = allowed || p.Contains(addr.Addr().Unmap())
			}
			if !allowed {
				http.Error(w, "control denied", 403)
				return false
			}
		}
		if r.Header.Get("X-LightHA") != "1" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "invalid request", 403)
			return false
		}
	}
	return true
}
func configs() ([]Config, error) {
	paths := []string{env("CONFIG", "/config/home.json")}
	rooms, err := filepath.Glob(filepath.Join(filepath.Dir(paths[0]), "rooms", "*.json"))
	if err != nil {
		return nil, err
	}
	var all []Config
	valid := regexp.MustCompile("^[a-zA-Z0-9_-]+$")
	ids := map[string]bool{}
	for _, path := range append(paths, rooms...) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var list []Config
		if err = json.Unmarshal(b, &list); err != nil {
			return nil, fmt.Errorf("%s %w", filepath.Base(path), err)
		}
		for _, c := range list {
			if !valid.MatchString(c.ID) || ids[c.ID] || c.Sensor == "" || c.Name == "" || c.FreshMinutes < 0 || c.FreshMinutes > 1440 || c.RatedWatts < 0 || strings.ContainsAny(c.Sensor+c.Control, "+#") || c.AlertMin != nil && c.AlertMax != nil && *c.AlertMin >= *c.AlertMax {
				return nil, fmt.Errorf("invalid card %q", c.ID)
			}
			ids[c.ID] = true
			all = append(all, c)
		}
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("empty configuration")
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Order < all[j].Order })
	return all, nil
}
func validateFiles() error {
	cs, err := configs()
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, c := range cs {
		names[c.ID] = c.Name
	}
	if _, err = time.LoadLocation(env("HOME_TZ", "UTC")); err != nil {
		return err
	}
	dir := env("AUTOMATIONS_DIR", "/config/automations")
	fs, err := os.ReadDir(dir)
	if err != nil && os.Getenv("AUTOMATIONS") == "1" {
		return err
	}
	owners := map[string]string{}
	for _, f := range fs {
		if strings.HasPrefix(f.Name(), ".") || !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".yaml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return err
		}
		if len(b) > 65536 {
			return fmt.Errorf("%s > 64 KiB", f.Name())
		}
		cfg, err := decodeConfig(string(b), names)
		if err == nil {
			err = cfg.claimThermostats(f.Name(), owners)
		}
		if err != nil {
			return fmt.Errorf("%s %w", f.Name(), err)
		}
	}
	return nil
}
func (a *app) readCards() error {
	cs, err := configs()
	if err != nil {
		return err
	}
	if a.rules != nil {
		a.rules.mu.Lock()
		defer a.rules.mu.Unlock()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if reflect.DeepEqual(cs, a.config) {
		return nil
	}
	if len(a.pending) > 0 {
		return fmt.Errorf("ожидание команды")
	}
	old := map[string]*Card{}
	for _, c := range a.cards {
		old[c.ID] = c
	}
	names := map[string]string{}
	var cards []*Card
	for _, c := range cs {
		names[c.ID] = c.Name
		x := old[c.ID]
		changed := x == nil || x.Sensor != c.Sensor || x.Control != c.Control && !(c.Control == "" && x.Control == c.Sensor)
		for _, prev := range a.config {
			if prev.ID == c.ID && (prev.Temperature != c.Temperature || prev.Power != c.Power || prev.WattProperty != c.WattProperty || prev.On != c.On || prev.Off != c.Off || prev.Setpoint != c.Setpoint) {
				changed = true
			}
		}
		if changed {
			if x != nil && a.ops.overrides[c.ID].Stop > 0 {
				return fmt.Errorf("сначала отмените таймер %s", c.ID)
			}
			x = &Card{Config: c}
		}
		cards = append(cards, x)
	}
	for id, v := range a.ops.overrides {
		if len(a.config) > 0 && v.Stop > 0 && names[id] == "" {
			return fmt.Errorf("активен таймер %s", id)
		}
	}
	if a.rules != nil {
		for id, r := range a.rules.rules {
			if r.Source != "" {
				if _, err := decodeConfig(r.Source, names); err != nil {
					return fmt.Errorf("%s %w", id, err)
				}
			}
		}
		a.rules.names = names
	}
	for _, c := range a.cards {
		if names[c.ID] == "" {
			a.gap(c, time.Now().UnixMilli())
		}
	}
	a.config, a.cards = cs, cards
	if a.inventory {
		a.discover(a.ops.devices)
	}
	a.notify()
	return nil
}
func (a *app) observe(topic string, data map[string]any, now int64, retained bool) {
	if a.ops.reports == nil {
		return
	}
	a.ops.messages++
	name := strings.TrimSuffix(topic, "/availability")
	var d *device
	for i := range a.ops.devices {
		if a.ops.devices[i].Name == name {
			d = &a.ops.devices[i]
			break
		}
	}
	if d == nil {
		return
	}
	p := a.ops.reports[name]
	if p == nil {
		p = &report{Name: name}
		a.ops.reports[name] = p
	}
	if !retained {
		p.Count++
		p.Last = now
	}
	if name != topic {
		online := data["state"] == "online"
		if !retained && (p.Available == nil || *p.Available != online) {
			a.audit(now, name, "Доступность", fmt.Sprint(data["state"]), online)
		}
		p.Available = &online
		return
	}
	p.Payload = map[string]any{}
	for k, v := range data {
		if strings.Contains(strings.ToLower(k), "key") || strings.Contains(strings.ToLower(k), "password") || strings.Contains(strings.ToLower(k), "token") {
			continue
		}
		switch v.(type) {
		case string, float64, bool, nil:
			p.Payload[k] = v
		}
	}
	for k, dst := range map[string]**float64{"battery": &p.Battery, "linkquality": &p.LQI} {
		if v, ok := data[k].(float64); ok {
			if !retained && (*dst == nil || **dst != v) {
				if _, err := a.db.Exec("INSERT INTO samples VALUES(?,?,?)", "zigbee:"+name+":"+k, now, v); err != nil {
					log.Print(err)
				}
			}
			*dst = &v
		}
	}
}
func (a *app) audit(at int64, id, source, msg string, ok bool) {
	if a.db == nil {
		return
	}
	if _, err := a.db.Exec("INSERT INTO audit VALUES(?,?,?,?,?)", at, id, source, msg, ok); err != nil {
		log.Print(err)
	}
}
func (a *app) issue(ctx context.Context, c Command, source string, details ...string) (int, string) {
	code, msg := a.send(ctx, c)
	action := c.description()
	if code == 204 {
		action += " · " + c.confirmation()
	} else {
		action += " · " + commandMessage(msg)
	}
	if len(details) > 0 {
		action += " · " + strings.Join(details, " · ")
	}
	a.audit(time.Now().UnixMilli(), c.ID, source, action, code == 204)
	return code, msg
}
func (a *app) logAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	start, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	end, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	if end == 0 {
		end = time.Now().UnixMilli()
	}
	rows, err := a.db.Query("SELECT * FROM audit WHERE at BETWEEN ? AND ? ORDER BY at DESC LIMIT 1000", start, end)
	if err != nil {
		http.Error(w, "audit", 500)
		return
	}
	defer rows.Close()
	logs := []logItem{}
	for rows.Next() {
		var x logItem
		if rows.Scan(&x.At, &x.Device, &x.Source, &x.Message, &x.OK) != nil {
			http.Error(w, "audit", 500)
			return
		}
		logs = append(logs, x)
	}
	reply(w, logs)
}
func fileSize(path string) int64 {
	f, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return f.Size()
}
func (a *app) status(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	o := &a.ops
	devices := []report{}
	for _, d := range o.devices {
		p := report{Name: d.Name}
		if v := o.reports[d.Name]; v != nil {
			p = *v
		}
		p.IEEE, p.Model, p.Vendor = d.IEEE, d.Definition.Model, d.Definition.Vendor
		for _, c := range a.cards {
			if c.sensor == p.Name || c.control == p.Name {
				p.Cards = append(p.Cards, c.Name)
			}
		}
		devices = append(devices, p)
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	data := map[string]any{"Devices": devices, "Inventory": o.devices, "MQTT": a.connected, "Bridge": a.bridge, "Started": o.started.UnixMilli(), "Messages": o.messages, "Memory": mem.Alloc, "Config": a.config, "Overrides": o.overrides, "ConfigError": o.issue, "Integrity": o.integrity, "Backup": o.backup, "Compact": o.lastCompact, "Prune": o.lastPrune, "Alerts": o.alarms, "Go": runtime.Version(), "Version": env("BUILD_VERSION", "dev"), "Commit": os.Getenv("BUILD_COMMIT")}
	if b, ok := debug.ReadBuildInfo(); ok {
		for _, v := range b.Settings {
			if v.Key == "vcs.revision" {
				data["Commit"] = v.Value
			}
		}
	}
	b, _ := json.Marshal(data)
	a.mu.Unlock()
	var result map[string]any
	json.Unmarshal(b, &result)
	for _, path := range []string{o.path, filepath.Join(filepath.Dir(o.path), "automation-journal.db")} {
		result[filepath.Base(path)] = fileSize(path)
		result[filepath.Base(path)+"-wal"] = fileSize(path + "-wal")
	}
	var stat syscall.Statfs_t
	if syscall.Statfs(filepath.Dir(o.path), &stat) == nil {
		result["Free"] = uint64(stat.Bavail) * uint64(stat.Bsize)
	}
	var count int64
	for _, q := range []string{"count(*)", "min(t)", "max(t)"} {
		var n sql.NullInt64
		if a.db.QueryRow("SELECT "+q+" FROM samples").Scan(&n) == nil {
			result[q] = n.Int64
		}
	}
	if a.db.QueryRow("SELECT count(*) FROM buckets").Scan(&count) == nil {
		result["Buckets"] = count
	}
	var growth int64
	a.db.QueryRow("SELECT count(*) FROM samples WHERE t>?", time.Now().Add(-24*time.Hour).UnixMilli()).Scan(&growth)
	result["SamplesDay"] = growth
	result["Growth"] = fileSize(o.path) - o.baseline
	result["RateDay"] = number("DAY_RATE", 0)
	result["RateNight"] = number("NIGHT_RATE", number("DAY_RATE", 0))
	var earliest sql.NullInt64
	a.db.QueryRow("SELECT min(t) FROM buckets").Scan(&earliest)
	if raw, ok := result["min(t)"].(float64); earliest.Valid && (!ok || raw == 0 || int64(raw) > earliest.Int64) {
		result["min(t)"] = earliest.Int64
	}
	reply(w, result)
}
func (a *app) extraRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/system", a.status)
	m.HandleFunc("GET /api/replay", a.replay)
	m.HandleFunc("GET /api/log", a.logAPI)
	m.HandleFunc("GET /api/analysis", a.analysis)
	m.HandleFunc("POST /api/manage", a.manage)
}
