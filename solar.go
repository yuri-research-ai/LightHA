package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (c ruleConfig) validateSolar(names map[string]string) error {
	if strings.TrimSpace(c.Name) == "" || names[c.Sensor] == "" || names[c.Device] == "" || c.Sensor == c.Device || len(c.Floors) == 0 || len(c.Floors) > 6 {
		return fmt.Errorf("solar_guard: check name, sensor, device and floors")
	}
	if c.CheckInterval == nil || *c.CheckInterval < time.Minute || *c.CheckInterval > time.Hour || *c.CheckInterval%time.Minute != 0 || c.RateAbove == nil || !finite(*c.RateAbove) || *c.RateAbove <= 0 {
		return fmt.Errorf("solar_guard: expected check_interval of 1–60 whole minutes and positive rate_above")
	}
	used := map[string]bool{c.Sensor: true, c.Device: true}
	for _, id := range c.Floors {
		if used[id] || names[id] == "" {
			return fmt.Errorf("solar_guard: duplicate or unknown floor %q", id)
		}
		used[id] = true
	}
	if c.Action != nil || c.Weekly != nil || c.Offset != nil || c.TimeStart != "" || c.Master != "" || c.Mode != "" || c.Calculate != "" || c.Ready != "" || c.Target != 0 || c.Minutes != 0 || c.Protective || c.Any || c.Learn || c.Cooldown != 0 || c.DailyLimit != 0 || c.Priority != 0 || c.Retries != 0 || c.Timeout != 0 || len(c.Conditions)+len(c.Schedule)+len(c.Additional)+len(c.Windows)+len(c.Days) > 0 {
		return fmt.Errorf("solar_guard: unexpected fields")
	}
	return nil
}

type solarState struct {
	Active   bool
	Attempts int
	Day      string
	Restore  []string
}

type solarBatch struct {
	auto bool
	ids  []string
}

func (b solarBatch) description() string {
	action := "Отключить нагрев"
	if b.auto {
		action = "Вернуть полы в Auto"
	}
	return action + " · " + strings.Join(b.ids, ", ")
}

// Compare readings about an hour apart. Use elapsed observation time,
// not the scheduler interval, for devices with irregular reporting.
func outdoorRate(db *sql.DB, c Card, now time.Time, result *checkResult) (float64, string) {
	if _, problem := reading("temperature", c, now.UnixMilli()); problem != "" {
		return 0, problem
	}
	target := c.tempLive - time.Hour.Milliseconds()
	slack := (15 * time.Minute).Milliseconds()
	var t int64
	var v float64
	err := db.QueryRow("SELECT t,v FROM samples WHERE id=? AND t BETWEEN ? AND ? ORDER BY abs(t-?), t DESC, rowid DESC LIMIT 1", c.ID, target-slack, target+slack, target).Scan(&t, &v)
	point := func(at int64, value float64) string {
		return fmt.Sprintf("%s · %s · %g °C", c.Name, time.UnixMilli(at).In(now.Location()).Format("15:04"), value)
	}
	result.Readings = append(result.Readings, point(c.tempLive, *c.Value))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "Нет измерения час назад"
	}
	if err != nil {
		result.Failed = true
		return 0, "Ошибка чтения истории"
	}
	rate := (*c.Value - v) * 3600000 / float64(c.tempLive-t)
	result.Readings = append(result.Readings, point(t, v), fmt.Sprintf("%+.2f °C/ч", rate))
	return rate, ""
}

func (d sunDay) daytime(now time.Time) bool { return !now.Before(d.rise) && now.Before(d.set) }
func (d sunDay) next(now time.Time, interval time.Duration) time.Time {
	if now.Before(d.rise) {
		return d.rise
	}
	if !now.Before(d.set) {
		return localSun(now.In(cyprus).AddDate(0, 0, 1)).rise
	}
	next := now.Add(interval)
	if next.After(d.set) {
		return d.set
	}
	return next
}

func (e *engine) solarCheck(r *rule, now time.Time, cards map[string]Card) (bool, bool) {
	cfg := r.cfg
	day := e.daylight(now)
	dry := e.dry || cfg.DryRun
	if r.Simulated != dry {
		r.Solar = solarState{}
		r.Simulated = dry
	}
	res := &checkResult{Outcome: "Не сработала"}
	source := "NOAA"
	if day.remote {
		source = "Sunrise-Sunset.org"
	}
	res.Readings = []string{day.rise.Format("15:04") + "–" + day.set.Format("15:04") + " · Asia/Nicosia · " + source}
	r.LastCheck = now.UnixMilli()
	r.LastResult = res
	r.request = Command{ID: cfg.Device}
	today := now.In(cyprus).Format(time.DateOnly)
	// After downtime, a new day releases yesterday's guard unless a fresh
	// comparison already calls for shutdown again.
	missed := r.Solar.Active && r.Solar.Day != today
	release := !day.daytime(now) || missed
	switch {
	case len(r.Solar.Restore) > 0:
		res.Reason = "Повтор возврата в Auto"
	case !day.daytime(now):
		res.Reason = "Вне светового дня"
	default:
		rate, problem := outdoorRate(e.app.db, cards[cfg.Sensor], now, res)
		if problem != "" {
			if !missed {
				res.Outcome = "Проверка отложена"
				res.Reason = problem
				return false, true
			}
			res.Reason = "Пропущен закат · " + problem
			break
		}
		limit := *cfg.RateAbove
		op := "="
		switch {
		case rate > limit+1e-9:
			op = ">"
			release = false
			r.Solar = solarState{Active: true, Day: today}
		case rate < limit-1e-9:
			op = "<"
			release = true
		}
		res.Reason = fmt.Sprintf("%+.2f %s %g °C/ч", rate, op, limit)
	}
	if release && r.Solar.Active {
		r.Solar = solarState{Restore: slices.Clone(cfg.Floors)}
	}
	batch := &solarBatch{auto: !r.Solar.Active}
	if r.Solar.Active {
		for _, id := range append(slices.Clone(cfg.Floors), cfg.Device) {
			c := cards[id]
			if c.Enabled != nil && !*c.Enabled && c.fresh(c.powerTime, now.UnixMilli()) && !c.controlOffline && !c.offline {
				continue
			}
			batch.ids = append(batch.ids, id)
		}
	} else {
		for _, id := range r.Solar.Restore {
			if slices.Contains(cfg.Floors, id) {
				batch.ids = append(batch.ids, id)
			}
		}
		r.Solar.Restore = slices.Clone(batch.ids)
		if len(batch.ids) > 0 {
			r.Solar.Attempts++
		}
		if dry {
			r.Solar.Restore = nil
		}
	}
	if len(batch.ids) == 0 {
		if r.Solar.Active {
			res.Reason += " · Нагрев уже отключён"
		}
		return false, true
	}
	r.request.solar = batch
	return true, true
}

// Each zone confirms independently. Keep only unconfirmed restores for retry.
func (e *engine) sendSolar(ctx context.Context, id string, b *solarBatch, res *checkResult) (int, string, []string) {
	type reply struct {
		index int
		msg   string
	}
	replies := make(chan reply, len(b.ids))
	for i, zone := range b.ids {
		go func() {
			child, cancel := context.WithTimeout(ctx, 7*time.Second)
			defer cancel()
			on := b.auto
			code, msg := e.app.issue(child, Command{ID: zone, Power: &on, auto: on, guard: true}, id, res.Reason, strings.Join(res.Readings, " · "))
			if code != 204 {
				msg = zone + " · " + commandMessage(msg)
			} else {
				msg = ""
			}
			replies <- reply{i, msg}
		}()
	}
	problems := make([]string, len(b.ids))
	for range b.ids {
		v := <-replies
		problems[v.index] = v.msg
	}
	var pending, failures []string
	for i, msg := range problems {
		if msg != "" {
			failures = append(failures, msg)
			if b.auto {
				pending = append(pending, b.ids[i])
			}
		}
	}
	if len(failures) > 0 {
		return 409, strings.Join(failures, " · "), pending
	}
	return 204, "", nil
}

// Check every dispatch, including delayed follower commands between samples.
func (e *engine) solarBlock(now time.Time, cfg ruleConfig, cmd Command) string {
	if cfg.Type == "solar_guard" || cfg.Protective || cfg.Type == "thermostat" {
		return ""
	}
	for id, r := range e.rules {
		if r.cfg.Type != "solar_guard" || !r.Enabled || r.Pause > now.UnixMilli() || e.dry || r.cfg.DryRun || r.Simulated {
			continue
		}
		for _, a := range cfg.actions() {
			guarded := a.Device == r.cfg.Device || slices.Contains(r.cfg.Floors, a.Device)
			power := a.Power
			if a.Device == cmd.ID {
				power = cmd.Power
			}
			heating := cmd.climate != nil || power != nil && *power
			if slices.Contains(r.Solar.Restore, a.Device) || r.Solar.Active && guarded && heating {
				return "Приоритет у " + id
			}
		}
	}
	return ""
}
