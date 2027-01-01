package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Runtime state and the last usable definition are committed together.
type savedRule struct {
	Thermostats                                       map[string]thermostatProgress `json:",omitempty"`
	Solar                                             solarState
	ClockDay                                          string
	ProgramAttempt                                    int64
	Installed                                         programData
	Simulated                                         bool
	Source                                            string
	Enabled                                           bool
	Done                                              string
	Planned                                           int64
	LastCheck                                         int64
	LastResult                                        *checkResult
	Latched                                           bool
	LatchedAt                                         int64
	LatchedPower                                      bool
	RunSeq                                            int64
	Pause, LastFire, LastSuccess, Loaded, TargetUntil int64
	Temporary                                         float64
	Skip                                              bool
	Count                                             int
	CountDay                                          string
}
type runEntry struct {
	Device  string `json:",omitempty"`
	Seq     int64
	At      int64
	Message string
	Failed  bool
	Result  *checkResult `json:",omitempty"`
}
type rule struct {
	syncing  map[string]int64
	inFlight bool
	queued   int
	request  Command
	Runs     []runEntry
	olderAt  int64
	pending  []runEntry
	savedRule
	cfg       ruleConfig
	problem   string
	status    string
	nextCheck time.Time
}
type engine struct {
	sun      sunDay
	sunRetry time.Time
	workers  sync.WaitGroup
	mu       sync.Mutex
	app      *app
	dir      string
	loc      *time.Location
	dry      bool
	rules    map[string]*rule
	names    map[string]string
	problem  string
}

func newEngine(a *app, dir, timezone string, dry bool) (*engine, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, err
	}
	e := &engine{app: a, dir: dir, loc: loc, dry: dry, rules: map[string]*rule{}, names: map[string]string{}}
	for _, c := range a.cards {
		e.names[c.ID] = c.Name
	}
	e.reload()
	return e, nil
}

func (e *engine) load(id string) (*rule, error) {
	r := new(rule)
	var b []byte
	err := e.app.db.QueryRow("SELECT state FROM automations WHERE id=?", id).Scan(&b)
	if err == sql.ErrNoRows {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	legacy := struct {
		*savedRule
		Runs []runEntry
	}{savedRule: &r.savedRule}
	if err = json.Unmarshal(b, &legacy); err != nil {
		return nil, err
	}
	for i := len(legacy.Runs) - 1; i >= 0; i-- {
		r.appendRun(legacy.Runs[i])
	}
	// Older snapshots used the newest event as the latch timestamp.
	if r.Latched && r.LatchedAt == 0 && len(r.Runs) > 0 {
		r.LatchedAt = r.Runs[0].At
	}
	if r.LastResult != nil && len(r.Runs) > 0 && r.Runs[0].At == r.LastCheck && r.Runs[0].Result == nil {
		r.Runs[0].Result = r.LastResult
		r.pending[len(r.pending)-1].Result = r.LastResult
	}
	if len(legacy.Runs) > 0 {
		if err = e.save(id, r); err != nil {
			return nil, err
		}
	}
	page, err := e.page(id, r, 0, time.Now())
	if err != nil {
		return nil, err
	}
	r.Runs, r.olderAt = page.Runs, page.olderAt
	if r.Source != "" {
		r.cfg, err = decodeConfig(r.Source, e.names)
		if err != nil {
			r.savedRule = savedRule{RunSeq: r.RunSeq}
			r.cfg = ruleConfig{}
		}
	}
	return r, nil
}
func (e *engine) signal() {
	e.app.mu.Lock()
	e.app.notify()
	e.app.mu.Unlock()
}
func (e *engine) reload() {
	e.mu.Lock()
	defer e.mu.Unlock()
	files, err := os.ReadDir(e.dir)
	if err != nil {
		e.problem = err.Error()
		return
	}
	e.problem = ""
	if err = e.pruneJournal(time.Now()); err == nil {
		e.app.mu.Lock()
		e.app.ops.lastPrune = time.Now().UnixMilli()
		e.app.mu.Unlock()
	} else {
		e.problem = err.Error()
	}
	seen := map[string]bool{}
	owners := map[string]string{}
	var ids []string
	for _, f := range files {
		id := f.Name()
		if strings.HasPrefix(id, ".") || !strings.HasSuffix(id, ".yaml") || !f.Type().IsRegular() {
			continue
		}
		seen[id] = true
		r := e.rules[id]
		if r == nil {
			r, err = e.load(id)
			if err != nil {
				e.problem = err.Error()
				continue
			}
			e.rules[id] = r
		}
		// Reserve all last-known-good definitions before considering edits.
		if err := r.cfg.claimThermostats(id, owners); err != nil {
			r.Source = ""
			r.cfg = ruleConfig{}
			r.Enabled = false
			r.problem = err.Error()
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		r := e.rules[id]
		path := filepath.Join(e.dir, id)
		info, err := os.Lstat(path)
		if err != nil {
			r.problem = err.Error()
			continue
		}
		if !info.Mode().IsRegular() || info.Size() > 65536 {
			r.problem = "Файл больше 64 КиБ"
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			r.problem = err.Error()
			continue
		}
		if r.Source != "" && string(data) == r.Source {
			r.problem = ""
			continue
		}
		cfg, err := decodeConfig(string(data), e.names)
		if err == nil {
			err = cfg.claimThermostats(id, owners)
		}
		if err != nil {
			r.problem = err.Error()
			continue
		}
		next := rule{cfg: cfg, Runs: r.Runs, olderAt: r.olderAt, pending: r.pending, savedRule: savedRule{Loaded: time.Now().UnixMilli(), Pause: r.Pause, LastFire: r.LastFire, LastSuccess: r.LastSuccess, Count: r.Count, CountDay: r.CountDay, Source: string(data), Enabled: r.Enabled, RunSeq: r.RunSeq, Done: r.Done, LastCheck: r.LastCheck, LastResult: r.LastResult}}
		next.keepThermostats(r)
		if cfg.Type == "solar_guard" && r.cfg.Type == cfg.Type && cfg.DryRun == r.cfg.DryRun {
			next.Solar = r.Solar
			next.Simulated = r.Simulated
		}
		if err = e.save(id, &next); err != nil {
			_ = r.cfg.claimThermostats(id, owners)
			r.problem = err.Error()
			continue
		}
		*r = next
	}
	for id := range e.rules {
		if !seen[id] {
			delete(e.rules, id)
		}
	}
	// Also discard files deleted while the service was stopped.
	rows, err := e.app.db.Query("SELECT id FROM automations")
	if err != nil {
		e.problem = err.Error()
		return
	}
	var removed []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		if !seen[id] {
			removed = append(removed, id)
		}
	}
	rows.Close()
	if err != nil {
		e.problem = err.Error()
		return
	}
	for _, id := range removed {
		if _, err = e.app.db.Exec("DELETE FROM automations WHERE id=?", id); err != nil {
			e.problem = err.Error()
		}
	}
	e.signal()
}
func (r *rule) appendRun(entry runEntry) {
	r.RunSeq++
	entry.Seq = r.RunSeq
	r.pending = append(r.pending, entry)
	r.Runs = append([]runEntry{entry}, r.Runs...)
	if len(r.Runs) > journalPageSize {
		r.olderAt = r.Runs[journalPageSize].At
		r.Runs = r.Runs[:journalPageSize]
	}
}
func (r *rule) event(now time.Time, msg string) {
	r.appendRun(runEntry{At: now.UnixMilli(), Message: msg})
	r.status = msg
}
func (e *engine) toggle(id string, enabled bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.rules[id]
	if r == nil || r.Source == "" {
		return fmt.Errorf("нет рабочей версии")
	}
	if enabled == r.Enabled {
		return nil
	}
	next := *r
	next.Enabled = enabled
	next.queued = 0
	next.Planned = 0
	next.Latched = false
	next.nextCheck = time.Time{}
	next.status = ""
	if err := e.save(id, &next); err != nil {
		return err
	}
	*r = next
	e.signal()
	return nil
}

func (e *engine) manual(device string, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, r := range e.rules {
		if r.cfg.Type != "heat_by_time" || r.cfg.Device != device || r.Planned == 0 {
			continue
		}
		r.Planned = 0
		r.Done = now.In(e.loc).Format(time.DateOnly)
		r.event(now, "План отменён вручную")
		if err := e.save(id, r); err != nil {
			e.problem = err.Error()
		}
	}
}

type ruleView struct {
	SolarGuard                                bool
	Revision                                  string
	Thermostat                                bool
	Heating                                   bool
	Pause, LastSuccess, Loaded                int64
	Count                                     int
	Skip                                      bool
	Conflict, Device                          string
	LastResult                                *checkResult
	ID, Name, Schedule, Action, Error, Status string
	Valid, Enabled, Dry                       bool
	Planned                                   int64
	LastCheck, NextCheck                      int64
	journalPage
}

// A scheduler tick that only waits for a due time isn't a rule check.
func (r *rule) checkDue(now time.Time) time.Time {
	if !r.Enabled || r.Source == "" {
		return time.Time{}
	}
	candidate := now.Add(time.Second)
	if r.nextCheck.After(candidate) {
		candidate = r.nextCheck
	}
	if r.Pause > candidate.UnixMilli() {
		candidate = time.UnixMilli(r.Pause).In(now.Location())
	}
	for d := 0; d <= 8; d++ {
		day := candidate.AddDate(0, 0, d)
		base := atTime(day, "00:00")
		if d == 0 {
			base = candidate
		}
		if r.cfg.Type == "schedule" {
			for _, s := range r.cfg.Schedule {
				at := atTime(day, s.Time)
				if at.Before(base) {
					at = base
				}
				if at.Format("15:04") == s.Time && r.Done != at.Format(time.DateOnly)+" "+s.Time && r.cfg.active(at) {
					return at
				}
			}
			continue
		}
		if r.cfg.Type == "heat_by_time" {
			if r.Done == day.Format(time.DateOnly) {
				continue
			}
			if start := atTime(day, r.cfg.Calculate); start.After(base) {
				base = start
			}
			if r.Planned > base.UnixMilli() {
				base = time.UnixMilli(r.Planned).In(day.Location())
			}
		}
		best := base
		if !r.cfg.active(base) {
			best = time.Time{}
			for _, w := range r.cfg.Windows {
				t := atTime(day, w.Start)
				if t.After(base) && r.cfg.active(t) && (best.IsZero() || t.Before(best)) {
					best = t
				}
			}
		}
		if !best.IsZero() && (r.cfg.Type != "heat_by_time" || best.Before(atTime(day, r.cfg.Ready))) {
			return best
		}
	}
	return time.Time{}
}

func (e *engine) list() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now().In(e.loc)
	// Models are known only after Zigbee2MQTT discovery. Report invalid
	// profiles independently while allowing compatible zones to run.
	unsupported := map[string]string{}
	e.app.mu.Lock()
	for _, card := range e.app.cards {
		if card.model != "" && !card.thermo.compatible {
			unsupported[card.ID] = card.model
		}
	}
	e.app.mu.Unlock()
	rules := []ruleView{}
	cut := now.Add(-journalRetention).UnixMilli()
	for id, r := range e.rules {
		page := journalPage{Runs: r.Runs, HasMore: r.olderAt >= cut}
		for len(page.Runs) > 0 && page.Runs[len(page.Runs)-1].At < cut {
			page.Runs = page.Runs[:len(page.Runs)-1]
		}
		v := ruleView{ID: id, Name: r.cfg.Name, Error: r.problem, Status: r.status, Valid: r.Source != "", Enabled: r.Enabled, Dry: e.dry || r.cfg.DryRun, Planned: r.Planned, journalPage: page}
		if v.Valid {
			visible := e.effectiveConfig(r.cfg)
			if r.TargetUntil > now.UnixMilli() {
				visible.Target = r.Temporary
			}
			v.Schedule, v.Action = visible.describe(e.names)
			v.Schedule = visible.calendar(v.Schedule)
			if r.TargetUntil > now.UnixMilli() {
				v.Action += " (до завтра)"
			}
			v.SolarGuard = r.cfg.Type == "solar_guard"
			v.Thermostat = r.cfg.Type == "thermostat"
			v.Heating = r.cfg.Type == "heat_by_time"
			v.Device = r.cfg.destination()
			if v.SolarGuard {
				v.Device = r.cfg.Sensor
			}
			v.Loaded = r.Loaded
			hash := fnv.New32a()
			hash.Write([]byte(r.Source))
			v.Revision = fmt.Sprintf("%08x", hash.Sum32())
			v.Pause = r.Pause
			v.Skip = r.Skip
			v.LastSuccess = r.LastSuccess
			if r.CountDay == now.Format(time.DateOnly) {
				v.Count = r.Count
			}
			v.Conflict = e.conflict(id, r)
			for _, zone := range r.cfg.thermostats() {
				if model := unsupported[zone]; model != "" {
					v.Conflict += fmt.Sprintf("%s (%s) · Нет совместимого профиля расписания ZHT-002 или BHT-002. ", zone, model)
				}
			}
			v.LastCheck = r.LastCheck
			v.LastResult = r.LastResult
			if due := r.checkDue(now); !due.IsZero() {
				v.NextCheck = due.UnixMilli()
			}
		}
		rules = append(rules, v)
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
	return map[string]any{"Rules": rules, "Timezone": e.loc.String(), "Error": e.problem, "Dry": e.dry, "JournalSince": cut}
}
func (e *engine) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/automations/journal", e.journal)
	mux.HandleFunc("GET /api/automations", func(w http.ResponseWriter, r *http.Request) { reply(w, e.list()) })
	mux.HandleFunc("POST /api/automations", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-LightHA") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		var input struct {
			ID      string
			Enabled *bool
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || input.Enabled == nil {
			http.Error(w, "invalid input", 400)
			return
		}
		if err := e.toggle(input.ID, *input.Enabled); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		w.WriteHeader(204)
	})
}
func fresh(at, now int64) bool {
	return at > 0 && now >= at && now-at <= int64(30*time.Minute/time.Millisecond)
}
func atTime(now time.Time, clock string) time.Time {
	t, _ := time.Parse("15:04", clock)
	return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
}

// Decide only from observed state. One daily plan and one independent
// schedule entry may legitimately address the same relay.
func (r *rule) decide(now time.Time, cards map[string]Card) (fire, changed bool) {
	cfg := r.cfg
	if cfg.Type == "thermostat" {
		return r.thermostatCheck(now, cards)
	}
	on := cfg.on()
	r.request = Command{ID: cfg.destination(), Power: &on}
	if r.TargetUntil > now.UnixMilli() && cfg.Type == "heat_by_time" {
		cfg.Target = r.Temporary
	}
	at, day := now.UnixMilli(), now.Format(time.DateOnly)
	dest := cards[cfg.destination()]
	key := day
	r.status = "Ожидание"
	if cfg.Type == "schedule" {
		key = ""
		for _, s := range cfg.Schedule {
			if s.Time == now.Format("15:04") {
				key = day + " " + s.Time
				break
			}
		}
		if key == "" || r.Done == key {
			return
		}
		r.beginCheck(at, cards)
	}
	if cfg.Type == "heat_by_time" {
		begin, end := atTime(now, cfg.Calculate), atTime(now, cfg.Ready)
		if r.Planned != 0 && r.Planned < begin.UnixMilli() {
			r.Planned = 0
			r.event(now, "Срок предыдущего плана истёк")
			changed = true
		}
		if r.Done == day {
			return
		}
		if now.Before(begin) || !now.Before(end) {
			if r.Planned != 0 {
				r.Planned = 0
				r.event(now, "Время нагрева истекло")
				changed = true
			}
			return
		}
		if dest.Enabled != nil && *dest.Enabled && dest.fresh(dest.powerTime, at) {
			r.beginCheck(at, cards)
			r.LastResult.Reason = "Реле уже включено"
			r.Done = day
			r.Planned = 0
			r.status = "Уже включён"
			return false, true
		}
		if r.Planned > at {
			r.status = "Включение запланировано"
			return
		}
		r.beginCheck(at, cards)
		src := cards[cfg.Sensor]
		if _, problem := reading("temperature", src, at); problem != "" {
			r.waiting(problem)
			return
		}
		if *src.Value >= cfg.Target {
			r.LastResult.Reason = fmt.Sprintf("Цель %g °C уже достигнута", cfg.Target)
			r.Done = day
			r.Planned = 0
			r.status = "Температура уже достигнута"
			return false, true
		}
		r.LastResult.Reason = fmt.Sprintf("Температура ниже %g °C, пора начинать нагрев к %s", cfg.Target, cfg.Ready)
		if r.Planned == 0 {
			minutes := math.Min(1440, (cfg.Target-*src.Value)*cfg.Minutes)
			plan := end.Add(-time.Duration(minutes * float64(time.Minute)))
			if plan.After(now) {
				r.Planned = plan.UnixMilli()
				r.LastResult.Outcome = "Расчёт выполнен"
				r.LastResult.Reason = fmt.Sprintf("Старт в %s · до %g °C нужно %g мин нагрева при %g мин/°C", plan.Format("15:04:05"), cfg.Target, math.Round(minutes*10)/10, cfg.Minutes)
				r.status = fmt.Sprintf("При %g °C включить в %s", *src.Value, plan.Format("15:04:05"))
				return false, true
			}
		}
	}
	if cfg.Type == "state" || cfg.Type == "reassert" {
		r.beginCheck(at, cards)
	}
	if cfg.followsHeating() {
		return r.followHeating(cards, at)
	}
	ok, problem, why := r.evaluate(cards, at)
	if problem != "" {
		r.waiting(problem)
		return
	}
	gate := cfg.Action != nil && cfg.Action.ElsePower != nil
	reason := ""
	if gate {
		q := cfg.Conditions[0]
		if !ok {
			on = *cfg.Action.ElsePower
		}
		op := "<"
		if !ok {
			op = "≥"
		}
		reason = cards[q.Sensor].Name + " " + op + " " + cards[q.SensorBelow].Name
	} else if !ok {
		r.LastResult.Reason = why
		if cfg.Type == "state" || cfg.Type == "reassert" {
			changed = r.Latched
			r.Latched = false
			return
		}
		r.Done = key
		r.status = "Условие не выполнено"
		return false, true
	}
	climate := cfg.Action.climate() || cfg.Type == "reassert"
	matched := false
	if climate {
		problem, matched = r.resolveClimate(cards, at)
		if problem != "" {
			r.waiting(problem)
			return
		}
		if cfg.Type == "reassert" {
			r.LastResult.Reason = "Периодическая перезапись"
			if cfg.Master != "" {
				r.LastResult.Reason += " · мастер " + cards[cfg.Master].Name
			}
			return true, true
		}
	}
	if cfg.Type == "state" && r.Latched {
		// A relay or wattage change can reset a condition between checks.
		newCycle := gate && (r.LatchedPower != on || dest.switched > r.LatchedAt)
		for _, q := range cfg.Conditions {
			c := cards[q.id()]
			if (q.Metric == "" && c.switched > r.LatchedAt) || (q.Metric == "power_w" && c.wattsChanged > r.LatchedAt) {
				newCycle = true
				break
			}
		}
		if !newCycle {
			r.LastResult.Reason = "Уже сработала, условия с тех пор не сбрасывались"
			if gate {
				r.LastResult.Reason = reason + " · " + powerWord(on) + " · уже проверено"
			}
			return
		}
	}
	if !climate && (dest.Enabled == nil || dest.controlOffline || dest.offline || !dest.fresh(dest.powerTime, at)) {
		r.waiting("Ожидание состояния устройства")
		return
	}
	if !climate && !dest.CanPower {
		r.waiting("Управление недоступно")
		return
	}
	if cfg.Type == "state" {
		r.Latched = true
		r.LatchedAt = at
		r.LatchedPower = on
	} else {
		r.Done = key
	}
	r.Planned = 0
	satisfied := matched || !climate && *dest.Enabled == on
	for _, act := range cfg.Additional {
		if x := cards[act.Device].Enabled; x == nil || *x != *act.Power {
			satisfied = false
		}
	}
	if satisfied {
		r.LastResult.Reason = "Реле уже " + relayState(on)
		if climate {
			r.LastResult.Reason = "Настройки термостата уже совпадают"
		}
		if reason != "" {
			r.LastResult.Reason = reason + " · " + r.LastResult.Reason
		}
		r.status = "Уже в нужном состоянии"
		return false, true
	}
	if cfg.Type != "heat_by_time" {
		r.LastResult.Reason = "Все условия выполнены"
		if cfg.Any {
			r.LastResult.Reason = "Выполнено хотя бы одно условие"
		}
		if len(cfg.Conditions) == 0 {
			r.LastResult.Reason = "Наступило время по расписанию"
		}
	}
	if !cfg.Any && !gate {
		for _, q := range cfg.Conditions {
			if q.Above != nil {
				r.LastResult.Reason += fmt.Sprintf(" · %s ≥ %g °C", cards[q.Sensor].Name, *q.Above)
			}
			if q.SensorBelow != "" {
				r.LastResult.Reason += " · " + cards[q.Sensor].Name + " < " + cards[q.SensorBelow].Name
			}
		}
	}
	if reason != "" {
		r.LastResult.Reason = reason
	}
	return true, true
}

func (e *engine) tick(ctx context.Context, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = now.In(e.loc)
	claimed := map[string]string{}
	for _, id := range e.ordered() {
		r := e.rules[id]
		if !r.Enabled || r.Source == "" || r.Pause > now.UnixMilli() || !r.cfg.active(now) {
			continue
		}
		if interval := r.cfg.CheckInterval; interval != nil {
			if now.UnixMilli() < r.nextCheck.UnixMilli() {
				continue
			}
			r.nextCheck = now.Add(*interval)
			if r.cfg.Type == "solar_guard" {
				day := e.daylight(now)
				r.nextCheck = day.next(now, *interval)
				if !day.daytime(now) && !r.Solar.Active && len(r.Solar.Restore) == 0 {
					continue
				}
			}
			if r.cfg.Type == "reassert" {
				r.nextCheck = r.nextCheck.Truncate(time.Second)
			}
		}
		if r.inFlight {
			// Queue triggers, never stale copies of the master. At most ten runs
			// including the active one, matching HA's default queued limit.
			if r.queued < 9 {
				r.queued++
			} else {
				r.status = "Очередь заполнена"
			}
			continue
		}
		e.dispatch(ctx, id, r, now, claimed)
	}
}

// Called with e.mu held. Re-read all devices even for delayed triggers.
func (e *engine) dispatch(ctx context.Context, id string, r *rule, now time.Time, claimed map[string]string) {
	e.app.mu.Lock()
	online := e.app.connected && e.app.bridge
	var holds map[string]override
	if r.cfg.Devices != nil {
		holds = maps.Clone(e.app.ops.overrides)
	}
	hold := e.app.ops.overrides[r.cfg.destination()]
	for _, act := range r.cfg.Additional {
		if v := e.app.ops.overrides[act.Device]; v.Until > hold.Until {
			hold = v
		}
	}
	cards := map[string]Card{}
	for _, c := range e.app.cards {
		cards[c.ID] = *c
		if online && !e.dry && !r.cfg.DryRun && r.cfg.followsHeating() && (c.ID == r.cfg.Master || c.ID == r.cfg.destination()) && !c.offline && !c.controlOffline && c.control != "" {
			if _, valid := c.heatingState(now.Add(*r.cfg.CheckInterval).UnixMilli()); !valid {
				e.app.queueStatus(c.control)
			}
		}
	}
	e.app.mu.Unlock()
	if !online {
		if r.cfg.Type == "solar_guard" {
			r.nextCheck = now.Add(time.Minute)
		}
		r.status = "Нет связи с MQTT"
		return
	}
	if r.cfg.Devices != nil {
		for _, zone := range r.cfg.Devices {
			if r.syncing[zone] == 0 {
				e.dispatchOne(ctx, id, r, now, claimed, cards, holds[zone], zone)
			}
		}
		return
	}
	e.dispatchOne(ctx, id, r, now, claimed, cards, hold, r.cfg.Device)
}

func (e *engine) dispatchOne(ctx context.Context, id string, r *rule, now time.Time, claimed map[string]string, cards map[string]Card, hold override, zone string) {
	next := e.scopedRule(r, zone)
	next.cfg.Minutes = e.heatRate(r, now, cards)
	var fire, changed bool
	if next.cfg.Type == "solar_guard" {
		fire, changed = e.solarCheck(&next, now, cards)
		if fire && next.Skip {
			next.Skip = false
			next.Solar = r.Solar
			next.LastResult.Outcome = "Не сработала"
			next.LastResult.Reason = "Пропуск по запросу"
			next.nextCheck = now.Add(*next.cfg.CheckInterval)
			fire = false
		}
	} else {
		fire, changed = next.decide(now, cards)
	}
	if fire && next.request.maintenance != nil && hold.Until > now.UnixMilli() && next.request.maintenance.program != nil && next.progress(zone).ClockDay != now.Format(time.DateOnly) {
		next.request.maintenance.program = nil
		next.request.maintenance.offset = nil
		next.LastResult.Reason = "Суточная синхронизация · ручное управление, расписание не меняем"
	}
	next.cfg = r.cfg
	if r.cfg.Devices != nil {
		next.cfg.Device = zone
	}
	dry := e.dry || next.cfg.DryRun
	action := next.request.description()
	if fire {
		why := e.solarBlock(now, next.cfg, next.request)
		if why == "" && next.cfg.Type != "solar_guard" {
			why = next.block(now, hold, claimed, cards)
		}
		if why != "" {
			next.LastResult.Outcome = "Не сработала"
			next.LastResult.Reason = why
			next.status = why
			fire = false
			if r.cfg.Type == "state" {
				if !r.Skip {
					next.Latched = r.Latched
					next.LatchedAt = r.LatchedAt
					next.LatchedPower = r.LatchedPower
					changed = false
				}
			}
		} else {
			next.LastFire = now.UnixMilli()
			if next.CountDay != now.Format(time.DateOnly) {
				next.CountDay = now.Format(time.DateOnly)
				next.Count = 0
			}
			next.Count++
			if m := next.request.maintenance; m != nil {
				p := next.progress(zone)
				if next.cfg.Devices != nil {
					p.LastFire = next.LastFire
					if p.CountDay != next.CountDay {
						p.CountDay = next.CountDay
						p.Count = 0
					}
					p.Count++
				}
				if m.program != nil {
					p.ProgramAttempt = now.UnixMilli()
				}
				next.setProgress(zone, p)
				if dry {
					next.maintenanceDone(zone, now, m.program)
				}
			}
			if !dry && next.cfg.Type != "solar_guard" {
				for _, d := range next.cfg.actions() {
					claimed[d.Device] = id
				}
			}
		}
	}
	if fire {
		if dry {
			next.LastResult.Outcome = "Симуляция · " + action
		} else {
			next.LastResult.Outcome = action + " · отправка без подтверждения"
			next.LastResult.Failed = true
		}
		next.status = next.LastResult.Outcome
	}
	scoped := next.cfg
	next.cfg = r.cfg
	checked := next.LastResult != r.LastResult
	if checked {
		res := next.LastResult
		entry := runEntry{At: next.LastCheck, Message: res.Outcome, Failed: res.Failed, Result: res}
		if scoped.Type == "thermostat" {
			entry.Device = zone
		}
		next.appendRun(entry)
	}
	if !changed {
		// Batch routine checks in memory, checkpointing the journal once per minute.
		checkpoint := checked && (r.cfg.Devices != nil || next.LastCheck/60000 != r.LastCheck/60000)
		*r = next
		if checkpoint {
			if err := e.save(id, r); err != nil {
				e.problem = err.Error()
			}
		}
		return
	}
	// Persist the claim before publishing. Never replay a command after a crash.
	if err := e.save(id, &next); err != nil {
		e.problem = err.Error()
		return
	}
	*r = next
	if fire && dry {
		e.app.audit(now.UnixMilli(), scoped.destination(), id, r.LastResult.Outcome+" · "+r.LastResult.Reason, true)
	}
	if fire && !dry {
		if r.cfg.Type == "solar_guard" || r.cfg.Type == "reassert" || r.cfg.Type == "thermostat" {
			if r.cfg.Devices != nil {
				if r.syncing == nil {
					r.syncing = map[string]int64{}
				}
				r.syncing[zone] = r.RunSeq
			} else {
				r.inFlight = true
			}
			snapshot := *r
			snapshot.cfg = scoped
			e.workers.Add(1)
			go e.runQueued(ctx, id, r, snapshot)
			return
		}
		code, msg := e.execute(ctx, id, r.cfg, r.request, r.LastResult)
		if code == 204 {
			msg = "подтверждено"
			r.LastSuccess = now.UnixMilli()
		}
		r.Runs[0].Message = action + " · " + commandMessage(msg)
		r.Runs[0].Failed = code != 204
		r.status = r.Runs[0].Message
		r.LastResult.Outcome, r.LastResult.Failed = r.status, code != 204
		r.pending = append(r.pending, r.Runs[0])
		if err := e.save(id, r); err != nil {
			log.Print(err)
			e.problem = err.Error()
		}
	}
	e.signal()
}
func (e *engine) run(ctx context.Context) {
	clock := time.NewTicker(time.Second)
	defer clock.Stop()
	files := time.NewTicker(time.Minute)
	defer files.Stop()
	for {
		select {
		case <-ctx.Done():
			e.workers.Wait()
			e.mu.Lock()
			for id, r := range e.rules {
				if len(r.pending) > 0 {
					if err := e.save(id, r); err != nil {
						log.Print(err)
					}
				}
			}
			e.mu.Unlock()
			return
		case <-files.C:
			e.reload()
		case <-clock.C:
			e.refreshSun(ctx, time.Now())
			e.tick(ctx, time.Now())
		}
	}
}
