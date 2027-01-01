package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"
)

func (c Card) fresh(t, now int64) bool {
	if c.FreshMinutes <= 0 {
		return fresh(t, now)
	}
	return t > 0 && now >= t && now-t <= int64(c.FreshMinutes)*60000
}
func (c ruleConfig) active(now time.Time) bool {
	day := int(now.Weekday())
	if day == 0 {
		day = 7
	}
	ok := len(c.Days) == 0
	for _, d := range c.Days {
		if d == day {
			ok = true
		}
	}
	if !ok {
		return false
	}
	hm := now.Format("15:04")
	for _, w := range c.Windows {
		if hm >= w.Start && hm < w.End {
			return true
		}
	}
	return len(c.Windows) == 0
}
func (r *rule) evaluate(cards map[string]Card, at int64) (bool, string, string) {
	var missing, why []string
	for _, q := range r.cfg.Conditions {
		c := cards[q.id()]
		if _, err := reading(q.Metric, c, at); err != "" {
			missing = append(missing, c.Name+" · "+err)
			if !r.cfg.Any {
				break
			}
			continue
		}
		if q.SensorBelow != "" {
			other := cards[q.SensorBelow]
			if _, err := reading("temperature", other, at); err != "" {
				missing = append(missing, other.Name+" · "+err)
				if !r.cfg.Any {
					break
				}
				continue
			}
			q.Below = other.Value
		}
		if r.Latched && q.Hysteresis > 0 {
			x := *q.Below + q.Hysteresis
			q.Below = &x
		}
		if msg := q.unmet(c, at); msg != "" {
			why = append(why, c.Name+" · "+msg)
			if !r.cfg.Any {
				break
			}
		} else if r.cfg.Any {
			return true, "", ""
		}
	}
	return len(missing)+len(why) == 0, strings.Join(missing, " · "), strings.Join(why, " · ")
}
func (c ruleConfig) actions() []extraAction {
	on := c.on()
	return append([]extraAction{{c.destination(), &on}}, c.Additional...)
}
func (e *engine) ordered() []string {
	ids := []string{}
	for id := range e.rules {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := e.rules[ids[i]].cfg, e.rules[ids[j]].cfg
		if (a.Type == "solar_guard") != (b.Type == "solar_guard") {
			return a.Type == "solar_guard"
		}
		if a.Protective != b.Protective {
			return a.Protective
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		return ids[i] < ids[j]
	})
	return ids
}
func (e *engine) conflict(id string, r *rule) string {
	for other, x := range e.rules {
		if id == other || !x.Enabled || x.Source == "" || x.cfg.Type != "schedule" || r.cfg.Type != "schedule" {
			continue
		}
		for _, a := range r.cfg.actions() {
			for _, b := range x.cfg.actions() {
				if a.Device != b.Device || *a.Power == *b.Power {
					continue
				}
				for _, t := range x.cfg.Schedule {
					for _, u := range r.cfg.Schedule {
						if t.Time == u.Time {
							return "Возможен конфликт с " + other + " в " + t.Time
						}
					}
				}
			}
		}
	}
	return ""
}
func (r *rule) block(now time.Time, hold override, claimed map[string]string, cards map[string]Card) string {
	if r.Skip {
		r.Skip = false
		return "Пропуск по запросу"
	}
	if hold.Until > now.UnixMilli() && !r.cfg.Protective && (r.request.maintenance == nil || r.request.maintenance.program != nil) {
		return "Ручное управление"
	}
	last, count, day := r.LastFire, r.Count, r.CountDay
	if r.cfg.Devices != nil {
		p := r.progress(r.cfg.Device)
		last, count, day = p.LastFire, p.Count, p.CountDay
	}
	if r.cfg.Cooldown > 0 && now.UnixMilli()-last < r.cfg.Cooldown.Milliseconds() {
		return "Минимальный интервал ещё не прошёл"
	}
	if r.cfg.DailyLimit > 0 && day == now.Format(time.DateOnly) && count >= r.cfg.DailyLimit {
		return "Достигнут дневной лимит"
	}
	for _, x := range r.cfg.actions() {
		if id := claimed[x.Device]; id != "" {
			return "Приоритет у " + id
		}
		c := cards[x.Device]
		if x.Device == r.request.ID && (r.request.climate != nil || r.request.maintenance != nil) {
			continue
		}
		if !c.CanPower || c.Enabled == nil || c.controlOffline || !c.fresh(c.powerTime, now.UnixMilli()) {
			return "Недоступно устройство " + x.Device
		}
	}
	return ""
}
func (e *engine) execute(ctx context.Context, id string, c ruleConfig, command Command, result *checkResult) (int, string) {
	for i, x := range c.actions() {
		cmd := command
		if i != 0 {
			cmd = Command{ID: x.Device, Power: x.Power}
		}
		timeout := c.Timeout
		if timeout == 0 {
			timeout = 7 * time.Second
		}
		for i := 0; ; i++ {
			child, cancel := context.WithTimeout(ctx, timeout)
			code, msg := e.app.issue(child, cmd, id, result.Reason, strings.Join(result.Readings, " · "))
			cancel()
			if code == 204 {
				break
			}
			if i >= c.Retries || code != 502 && code != 503 || msg == "cancelled" || ctx.Err() != nil {
				if len(c.Additional) > 0 {
					msg = x.Device + " · " + commandMessage(msg)
				}
				return code, msg
			}
			select {
			case <-ctx.Done():
				return 503, "cancelled"
			case <-time.After(time.Second):
			}
		}
	}
	return 204, ""
}
func (a *app) setOverride(id string, v override) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.db.Exec("INSERT OR REPLACE INTO overrides VALUES(?,?,?)", id, v.Until, v.Stop); err != nil {
		return err
	}
	a.ops.overrides[id] = v
	a.notify()
	return nil
}
func (a *app) manage(w http.ResponseWriter, req *http.Request) {
	var in struct {
		ID, Op  string
		Minutes int
		Target  float64
	}
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, 2048)).Decode(&in) != nil {
		http.Error(w, "invalid", 400)
		return
	}
	now := time.Now().In(a.ops.loc)
	if in.Op == "hold" && in.Minutes == 0 || in.Minutes < 0 || in.Minutes > 10080 {
		http.Error(w, "minutes", 400)
		return
	}
	until := now.Add(time.Duration(in.Minutes) * time.Minute).UnixMilli()
	tomorrow := atTime(now.AddDate(0, 0, 1), "00:00").UnixMilli()
	if in.Op == "next" || in.Op == "timer" || in.Op == "hold" || in.Op == "resume" || in.Op == "tomorrow" || in.Op == "indefinite" {
		if !a.write {
			http.Error(w, "read only", 403)
			return
		}
		a.ops.tasks.Lock()
		defer a.ops.tasks.Unlock()
		a.mu.Lock()
		var found bool
		for _, c := range a.cards {
			if c.ID == in.ID {
				found = in.Op != "timer" || c.CanPower && c.Enabled != nil && c.Icon == "boiler" && a.connected && a.bridge
			}
		}
		v := a.ops.overrides[in.ID]
		a.mu.Unlock()
		if !found {
			http.NotFound(w, req)
			return
		}
		original := v
		v.Until = until
		switch in.Op {
		case "next":
			if a.rules == nil {
				http.Error(w, "Нет расписания", 422)
				return
			}
			e := a.rules
			e.mu.Lock()
			var next time.Time
			for _, r := range e.rules {
				if r.cfg.destination() != in.ID || r.cfg.Type == "state" || r.cfg.Type == "solar_guard" || r.cfg.Type == "thermostat" {
					continue
				}
				t := r.checkDue(now)
				if !t.IsZero() && (next.IsZero() || t.Before(next)) {
					next = t
				}
			}
			e.mu.Unlock()
			if next.IsZero() {
				http.Error(w, "Нет активного расписания", 422)
				return
			}
			v.Until = next.UnixMilli()
		case "tomorrow":
			v.Until = tomorrow
		case "indefinite":
			v.Until = 253402300799000
		case "resume":
			v = override{}
		case "timer":
			if in.Minutes != 30 && in.Minutes != 60 && in.Minutes != 90 {
				http.Error(w, "timer", 400)
				return
			}
			v.Stop = until
		}
		if err := a.setOverride(in.ID, v); err != nil {
			http.Error(w, "storage", 500)
			return
		}
		if in.Op == "timer" {
			on := true
			if code, msg := a.issue(req.Context(), Command{ID: in.ID, Power: &on}, "Таймер"); code != 204 {
				if code < 500 || msg == "offline" {
					if err := a.setOverride(in.ID, original); err != nil {
						http.Error(w, "storage", 500)
						return
					}
				}
				http.Error(w, msg, code)
				return
			}
		}
		a.audit(now.UnixMilli(), in.ID, "Вручную", fmt.Sprintf("%s · %d мин", in.Op, in.Minutes), true)
		w.WriteHeader(204)
		return
	}
	e := a.rules
	if e == nil {
		http.NotFound(w, req)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.rules[in.ID]
	if r == nil || r.Source == "" {
		http.NotFound(w, req)
		return
	}
	next := *r
	switch in.Op {
	case "preview":
		a.mu.Lock()
		cards := map[string]Card{}
		for _, c := range a.cards {
			cards[c.ID] = *c
		}
		holds := maps.Clone(a.ops.overrides)
		online := a.connected && a.bridge
		a.mu.Unlock()
		if r.cfg.Devices != nil {
			var results []*checkResult
			for _, zone := range r.cfg.Devices {
				results = append(results, e.preview(r, zone, now, cards, holds[zone], online))
			}
			reply(w, map[string]any{"Result": results[0], "Results": results, "YAML": r.Source})
		} else {
			reply(w, map[string]any{"Result": e.preview(r, r.cfg.Device, now, cards, holds[r.cfg.destination()], online), "YAML": r.Source})
		}
		return
	case "pause":
		next.Pause = until
		if in.Minutes == 0 {
			next.Pause = 0
		}
		next.nextCheck = time.Time{}
	case "skip":
		next.Skip = !r.Skip
	case "today":
		next.Pause = tomorrow
		next.Planned = 0
	case "target":
		if !(in.Target > 0 && in.Target <= 90) || r.cfg.Type != "heat_by_time" {
			http.Error(w, "target", 400)
			return
		}
		next.Temporary = in.Target
		next.TargetUntil = tomorrow
		next.Planned = 0
	default:
		http.Error(w, "op", 400)
		return
	}
	next.event(now, "Вручную · "+map[string]string{"pause": "пауза / возобновление", "skip": "изменён пропуск запуска", "today": "пропуск до завтра", "target": "временная цель"}[in.Op])
	if err := e.save(in.ID, &next); err != nil {
		http.Error(w, "storage", 500)
		return
	}
	*r = next
	e.signal()
	w.WriteHeader(204)
}

func (e *engine) preview(r *rule, zone string, now time.Time, cards map[string]Card, hold override, online bool) *checkResult {
	next := e.scopedRule(r, zone)
	next.LastResult = nil
	next.Done = ""
	next.Planned = 0
	if next.cfg.Type == "schedule" {
		next.cfg.Schedule = []struct{ Time string }{{now.Format("15:04")}}
	}
	next.cfg.Minutes = e.heatRate(&next, now, cards)
	var fire bool
	if next.cfg.Type == "solar_guard" {
		fire, _ = e.solarCheck(&next, now, cards)
	} else {
		fire, _ = next.decide(now, cards)
	}
	result := next.LastResult
	if result == nil {
		result = &checkResult{Outcome: "Ожидание", Reason: "Вне времени расчёта", Readings: []string{}}
	}
	if fire {
		why := e.solarBlock(now, next.cfg, next.request)
		if why == "" && next.cfg.Type != "solar_guard" {
			why = next.block(now, hold, nil, cards)
		}
		if why != "" {
			result.Reason = why
		} else {
			result.Outcome = "Будет выполнено · " + next.request.description()
		}
	}
	if !online || !r.cfg.active(now) || r.Pause > now.UnixMilli() {
		result.Outcome = "Недоступно"
		result.Reason = "Пауза, нет связи или вне окна активности"
	}
	return result
}
