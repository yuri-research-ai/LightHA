package main

import (
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ZHT-002 DP 68 has three groups of four periods, with a reserved byte
// between the minute and the temperature of each period.
type period struct {
	Time        string
	Temperature int
}
type weeklyProgram struct {
	Weekdays, Saturday, Sunday []period
}
type programData [36]int

func (p weeklyProgram) groups() [3][]period { return [3][]period{p.Weekdays, p.Saturday, p.Sunday} }
func (p weeklyProgram) encode() (out programData) {
	for i, g := range p.groups() {
		for j, v := range g {
			n := 12*i + 3*j
			out[n], _ = strconv.Atoi(v.Time[:2])
			out[n+1], _ = strconv.Atoi(v.Time[3:])
			out[n+2] = v.Temperature
		}
	}
	return
}
func (p programData) fields(bht bool) map[string]any {
	m := map[string]any{}
	for i, v := range p {
		m[programKey(i, bht)] = v
	}
	return m
}
func programKey(i int, bht bool) string {
	if bht {
		return fmt.Sprintf("%s_p%d_%s", [3]string{"weekdays", "saturday", "sunday"}[i/12], i/3%4+1, [3]string{"hour", "minute", "temperature"}[i%3])
	}
	return strconv.Itoa(i/3*4 + [3]int{0, 1, 3}[i%3])
}
func parseProgram(value any, bht bool) *programData {
	var result programData
	for i := range result {
		var raw any
		key := programKey(i, bht)
		switch data := value.(type) {
		case map[string]any:
			raw = data[key]
		case []any:
			if bht || len(data) != 48 {
				return nil
			}
			n, _ := strconv.Atoi(key)
			raw = data[n]
		default:
			return nil
		}
		v, ok := raw.(float64)
		if !ok || v != float64(int(v)) || v < 0 || v > [3]float64{23, 59, 45}[i%3] {
			return nil
		}
		result[i] = int(v)
	}
	return &result
}
func (p weeklyProgram) current(now time.Time) (period, time.Time) {
	for d := 0; d <= 1; d++ {
		day := now.AddDate(0, 0, -d)
		g := p.Weekdays
		if day.Weekday() == time.Saturday {
			g = p.Saturday
		} else if day.Weekday() == time.Sunday {
			g = p.Sunday
		}
		for i := len(g) - 1; i >= 0; i-- {
			at := atTime(day, g[i].Time)
			if !at.After(now) {
				return g[i], at
			}
		}
	}
	return period{}, time.Time{}
}
func (c ruleConfig) validateThermostat(names map[string]string) error {
	if (c.Device != "") == (c.Devices != nil) || c.Devices != nil && len(c.Devices) == 0 {
		return fmt.Errorf("thermostat: specify device or a nonempty devices list")
	}
	seen := map[string]bool{}
	for _, id := range c.thermostats() {
		if names[id] == "" || seen[id] {
			return fmt.Errorf("thermostat: unknown or duplicate zone %q", id)
		}
		seen[id] = true
	}
	if c.TimeStart != "" && c.TimeStart != "2000" && c.TimeStart != "1970" {
		return fmt.Errorf("проверьте device и необязательный time_start (2000 или 1970)")
	}
	if c.CheckInterval == nil || *c.CheckInterval < time.Minute || *c.CheckInterval > time.Hour || *c.CheckInterval%time.Second != 0 {
		return fmt.Errorf("check_interval от 1m до 1h")
	}
	if c.Action != nil || len(c.Conditions)+len(c.Schedule)+len(c.Additional) > 0 || c.Protective || c.Learn || c.Master != "" || c.Mode != "" || c.Sensor != "" || c.Calculate != "" || c.Ready != "" || c.Target != 0 || c.Minutes != 0 || c.Any || len(c.Days)+len(c.Windows) > 0 {
		return fmt.Errorf("лишние параметры thermostat")
	}
	if c.Offset != nil && (c.Weekly == nil || !finite(*c.Offset)) {
		return fmt.Errorf("local_temperature_calibration требует weekly и числовое значение")
	}
	if c.Weekly != nil {
		for i, g := range c.Weekly.groups() {
			if len(g) != 4 {
				return fmt.Errorf("weekly: группа %d требует 4 периода", i+1)
			}
			for j, v := range g {
				if !clockOK(v.Time) || j > 0 && v.Time <= g[j-1].Time || v.Temperature < 5 || v.Temperature > 45 {
					return fmt.Errorf("weekly: группа %d, период %d — проверьте порядок времени и температуру 5–45 °C", i+1, j+1)
				}
			}
		}
	}
	return nil
}
func (c ruleConfig) describeThermostat(name string) (string, string) {
	when := "Часы ежедневно"
	text := name + " · синхронизация времени"
	if c.Weekly != nil {
		when += " · сверка каждые " + elapsed(c.CheckInterval.Milliseconds())
		text = name + " · часы и расписание в auto"
		groups := c.Weekly.groups()
		same := slices.Equal(groups[0], groups[1]) && slices.Equal(groups[0], groups[2])
		for i, g := range groups {
			if same && i > 0 {
				break
			}
			var slots []string
			for _, v := range g {
				slots = append(slots, fmt.Sprintf("%s %d°", v.Time, v.Temperature))
			}
			label := [3]string{"Пн–Пт", "Сб", "Вс"}[i]
			if same {
				label = "Ежедневно"
			}
			text += " · " + label + " " + strings.Join(slots, ", ")
		}
	}
	if c.Offset != nil {
		text += fmt.Sprintf(" · поправка %+.2g °C", *c.Offset)
	}
	return when, text
}

func (s thermostatState) autoMode() (string, string) {
	if s.bht {
		return "preset", "program"
	}
	return "schedule_mode", "auto"
}

type thermostatState struct {
	canAuto                   bool
	compatible, writable, bht bool
	mode                      string
	modeAt, programAt         int64
	program                   *programData
}

func (s *thermostatState) observe(data map[string]any, retained bool, now int64) {
	if retained {
		now = 0
	}
	key := "schedule_mode"
	if s.bht {
		key = "preset"
	}
	if v, ok := data[key]; ok {
		s.mode, _ = v.(string)
		if s.bht {
			switch s.mode {
			case "hold":
				s.mode = "manual"
			case "program":
				s.mode = "auto"
			default:
				s.mode = ""
			}
		}
		s.modeAt = now
	}
	if v, ok := data[s.key()]; ok {
		s.program = parseProgram(v, s.bht)
		s.programAt = now
	}
}
func (s thermostatState) key() string {
	if s.bht {
		return "program"
	}
	return "programming_mode"
}

type maintenance struct {
	clockSent bool
	offset    *float64
	bht       bool
	epoch     string
	zone      *time.Location
	program   *programData
}

func (m maintenance) clock(now time.Time) map[string]any {
	utc := now.Unix()
	if m.epoch == "2000" {
		utc -= 946684800
	}
	_, offset := now.In(m.zone).Zone()
	var b [8]byte
	binary.BigEndian.PutUint32(b[:4], uint32(utc))
	binary.BigEndian.PutUint32(b[4:], uint32(utc+int64(offset)))
	var numbers [8]int
	for i, v := range b {
		numbers[i] = int(v)
	}
	return map[string]any{"command": map[string]any{"cluster": "manuSpecificTuya", "command": "mcuSyncTime", "payload": map[string]any{"payloadSize": 8, "payload": numbers}}}
}
func (c Card) clockReady(at int64) bool {
	return c.thermo.compatible && c.control != "" && !c.offline && !c.controlOffline && c.Enabled != nil && c.fresh(c.powerTime, at)
}
func (c Card) acceptsOffset(offset *float64) bool {
	if offset == nil {
		return true
	}
	f := c.calibrationFeature
	return f.Access&2 != 0 && validNumber(*offset, f.Min, f.Max, f.Step)
}
func (c Card) programReady(at int64, p programData) bool {
	if !c.clockReady(at) || !c.thermo.writable || c.thermo.mode != "auto" || !c.fresh(c.thermo.modeAt, at) {
		return false
	}
	for i := 2; i < len(p); i += 3 {
		if c.thermo.bht && p[i] > 35 || !validNumber(float64(p[i]), c.Min, c.Max, c.Step) {
			return false
		}
	}
	return true
}
func (r *rule) thermostatCheck(now time.Time, cards map[string]Card) (bool, bool) {
	at := now.UnixMilli()
	r.beginCheck(at, cards)
	c := cards[r.cfg.Device]
	s := c.thermo
	res := r.LastResult
	if len(r.cfg.Devices) > 0 {
		res.Readings = append([]string{r.cfg.Device}, res.Readings...)
	}
	r.request = Command{ID: c.ID, maintenance: &maintenance{epoch: r.cfg.TimeStart, zone: now.Location(), bht: s.bht}}
	if r.request.maintenance.epoch == "" {
		r.request.maintenance.epoch = "2000"
		if s.bht {
			r.request.maintenance.epoch = "1970"
		}
	}
	if !s.compatible {
		if c.model != "" {
			res.Failed = true
			res.Readings = append(res.Readings, c.model)
		}
		r.waiting("Нет совместимого профиля расписания ZHT-002 или BHT-002")
		return false, false
	}
	if !c.clockReady(at) {
		r.waiting("Нет свежего состояния термостата")
		return false, false
	}
	progress := r.progress(r.cfg.Device)
	due := progress.ClockDay != now.Format(time.DateOnly)
	reason := "Суточная синхронизация уже выполнена"
	if due {
		reason = "Первый запуск за день"
	}
	if p := r.cfg.Weekly; p != nil {
		slot, start := p.current(now)
		freshTarget := c.Target != nil && c.fresh(c.targetAt, at)
		freshMode := c.fresh(s.modeAt, at)
		target, mode := "нет данных", "нет данных"
		if freshTarget {
			target = fmt.Sprintf("%g °C", *c.Target)
		}
		if freshMode && s.mode != "" {
			mode = s.mode
		}
		res.Readings = append(res.Readings, "Режим · "+mode, "Уставка · "+target, fmt.Sprintf("С %s по расписанию · %d °C", slot.Time, slot.Temperature))
		expected := p.encode()
		offset := r.cfg.Offset
		known := c.calibration != nil && c.fresh(c.calibrationAt, at)
		if offset != nil {
			actual := "нет данных"
			if known {
				actual = fmt.Sprintf("%+g °C", *c.calibration)
			}
			res.Readings = append(res.Readings, fmt.Sprintf("Поправка · %s · задано %+g °C", actual, *offset))
		}
		switch {
		case !freshMode || s.mode != "auto":
			reason = "Режим " + mode + " · расписание не меняем"
			if !due && (!freshMode || s.mode != "manual") {
				r.waiting(reason)
				return false, false
			}
		case !c.acceptsOffset(offset):
			reason = "Поправка недоступна для записи или не соответствует диапазону и шагу Z2M"
			if !due {
				r.waiting(reason)
				return false, false
			}
		case !c.programReady(at, expected):
			reason = "Проверьте доступ на запись и диапазон уставок"
			if !due {
				r.waiting(reason)
				return false, false
			}
		default:
			mismatch := ""
			switch {
			case offset != nil && known && *c.calibration != *offset:
				mismatch = "Поправка отличается от заданной"
			case offset != nil && !known && progress.Installed != expected:
				mismatch = "Первичная загрузка расписания и поправки"
			case s.program != nil && c.fresh(s.programAt, at) && *s.program != expected:
				mismatch = "Программа устройства отличается"
			case !r.cfg.following && *c.Enabled && freshTarget && *c.Target != float64(slot.Temperature) && now.Sub(start) >= 3*time.Minute:
				mismatch = "Уставка отличается от расписания"
			case s.program == nil || !c.fresh(s.programAt, at):
				reason = "Нет свежей программы устройства"
				if progress.Installed != expected {
					mismatch = "Первичная загрузка расписания"
				}
			case !*c.Enabled:
				reason = "Программа совпадает · питание выключено"
			case !freshTarget:
				reason = "Программа совпадает · нет свежей уставки"
			case r.cfg.following:
				reason = "Ведомый термостат · уставка управляется по нагреву мастера"
			case *c.Target != float64(slot.Temperature):
				reason = "Ожидание переключения периода"
			default:
				reason = "Программа и уставка совпадают"
			}
			if mismatch != "" {
				reason = mismatch
				if progress.ProgramAttempt == 0 || at-progress.ProgramAttempt >= time.Hour.Milliseconds() {
					res.Reason = reason
					r.request.maintenance.program = &expected
					r.request.maintenance.offset = offset
					return true, true
				}
				reason += " · повторная загрузка не чаще раза в час"
			}
		}
	}
	if due {
		res.Reason = "Суточная синхронизация · " + reason
		return true, true
	}
	res.Reason = reason
	return false, false
}

func (r *rule) maintenanceDone(zone string, now time.Time, program *programData) {
	p := r.progress(zone)
	p.ClockDay = now.Format(time.DateOnly)
	if program != nil {
		p.Installed = *program
	}
	r.setProgress(zone, p)
}

func (cmd Command) confirmation() string {
	if m := cmd.maintenance; m != nil {
		if m.program == nil {
			return "команда времени отправлена в MQTT"
		}
		if m.offset != nil {
			return "время отправлено · программа подтверждена Z2M, поправка подтверждена"
		}
		return "время отправлено · программа подтверждена Z2M"
	}
	return "подтверждено"
}

// A thermostat with its own offset must not have it overwritten every
// second by the mirror. A simulation never changes a live mirror.
func (e *engine) effectiveConfig(cfg ruleConfig) ruleConfig {
	if cfg.Type == "thermostat" {
		for _, r := range e.rules {
			if r.Enabled && r.cfg.followsHeating() && r.cfg.destination() == cfg.Device && (!r.cfg.DryRun || cfg.DryRun || e.dry) {
				cfg.following = true
				break
			}
		}
		return cfg
	}
	a := cfg.Action
	if cfg.Type != "reassert" || a == nil || a.Calibration == nil || !a.Calibration.master || (!a.CopyPower && a.Power == nil && a.Setpoint == nil) {
		return cfg
	}
	for _, r := range e.rules {
		if !r.Enabled || r.cfg.Type != "thermostat" || !slices.Contains(r.cfg.thermostats(), a.Device) || r.cfg.Offset == nil || (r.cfg.DryRun && !cfg.DryRun && !e.dry) {
			continue
		}
		action := *a
		action.Calibration = nil
		cfg.Action = &action
		if !action.CopyPower && (action.Setpoint == nil || !action.Setpoint.master) {
			cfg.Master = ""
		}
		break
	}
	return cfg
}

// A file owns its zones even while disabled. Never run two schedule writers
// for the same zone. A rejected edit leaves the previous definition intact.
func (c ruleConfig) thermostats() []string {
	if c.Type != "thermostat" {
		return nil
	}
	if c.Devices != nil {
		return c.Devices
	}
	return []string{c.Device}
}
func (c ruleConfig) claimThermostats(file string, owners map[string]string) error {
	for _, zone := range c.thermostats() {
		if owner := owners[zone]; owner != "" && owner != file {
			return fmt.Errorf("thermostat: %s already assigned to %s", zone, owner)
		}
	}
	for zone, owner := range owners {
		if owner == file {
			delete(owners, zone)
		}
	}
	for _, zone := range c.thermostats() {
		owners[zone] = file
	}
	return nil
}

// Single-device files retain their original SQLite representation.
type thermostatProgress struct {
	LastFire       int64
	Count          int
	CountDay       string
	ClockDay       string
	ProgramAttempt int64
	Installed      programData
}

func (r *rule) progress(id string) thermostatProgress {
	if r.cfg.Devices != nil {
		return r.Thermostats[id]
	}
	return thermostatProgress{ClockDay: r.ClockDay, ProgramAttempt: r.ProgramAttempt, Installed: r.Installed, LastFire: r.LastFire, CountDay: r.CountDay, Count: r.Count}
}
func (r *rule) setProgress(id string, p thermostatProgress) {
	if r.cfg.Devices == nil {
		r.ClockDay, r.ProgramAttempt, r.Installed = p.ClockDay, p.ProgramAttempt, p.Installed
		r.LastFire, r.Count, r.CountDay = p.LastFire, p.Count, p.CountDay
		return
	}
	if r.Thermostats == nil {
		r.Thermostats = map[string]thermostatProgress{}
	}
	r.Thermostats[id] = p
}
func (r *rule) keepThermostats(old *rule) {
	if r.cfg.Type != "thermostat" || old.cfg.Type != "thermostat" || r.cfg.DryRun != old.cfg.DryRun {
		return
	}
	r.Simulated = old.Simulated
	for _, zone := range r.cfg.thermostats() {
		if slices.Contains(old.cfg.thermostats(), zone) {
			p := old.progress(zone)
			if !sameOffset(r.cfg.Offset, old.cfg.Offset) {
				p.Installed = programData{}
			}
			r.setProgress(zone, p)
		}
	}
}
func sameOffset(a, b *float64) bool { return a == b || a != nil && b != nil && *a == *b }

// Scope the existing decision and policy code to one zone, including its
// manual override, follower mode and clock. Do not mutate the loaded YAML.
func (e *engine) scopedRule(r *rule, zone string) rule {
	next := *r
	if r.cfg.Type == "thermostat" {
		dry := e.dry || r.cfg.DryRun
		if next.Simulated != dry {
			next.ClockDay = ""
			next.ProgramAttempt = 0
			next.Installed = programData{}
			next.Thermostats = nil
			next.Simulated = dry
		}
		if r.cfg.Devices != nil {
			next.Thermostats = maps.Clone(next.Thermostats)
			next.cfg.Device = zone
		}
	}
	next.cfg = e.effectiveConfig(next.cfg)
	return next
}
