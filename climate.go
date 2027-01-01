package main

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const calibrationKey = "local_temperature_calibration"

type climateValue struct {
	master bool
	value  float64
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func (v *climateValue) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Value == "master" {
		v.master = true
		return nil
	}
	if (n.ShortTag() == "!!int" || n.ShortTag() == "!!float") && n.Decode(&v.value) == nil && finite(v.value) {
		return nil
	}
	return fmt.Errorf("ожидается число или master")
}
func (v *climateValue) label() string {
	if v.master {
		return "от мастера"
	}
	return fmt.Sprintf("%g °C", v.value)
}
func (a *ruleAction) climate() bool {
	return a != nil && (a.Setpoint != nil || a.Calibration != nil || a.CopyPower || a.FollowHeating)
}
func (c ruleConfig) validateAction(names map[string]string) error {
	a := c.Action
	if c.Mode != "" && (c.Mode != "queued" || c.Type != "reassert") {
		return fmt.Errorf("mode: queued допустим для reassert")
	}
	if c.Type == "heat_by_time" && c.Master == "" {
		return nil
	}
	if a == nil || a.Power == nil && !a.climate() {
		return fmt.Errorf("укажите действие power или настройки термостата")
	}
	if a.ElsePower != nil && (a.Power == nil || *a.Power == *a.ElsePower || a.climate() || c.Type != "state" || c.Protective || len(c.Conditions) != 1 || c.Conditions[0].SensorBelow == "" || len(c.Additional) != 0) {
		return fmt.Errorf("else_power требует сравнения двух датчиков и противоположного power")
	}
	if a.climate() && (c.Protective || len(c.Additional) > 0 || a.CopyPower && a.Power != nil) {
		return fmt.Errorf("несовместимые действия термостата")
	}
	if a.FollowHeating && (c.Type != "reassert" || a.Power != nil || a.CopyPower || a.Setpoint != nil || a.Calibration != nil || a.ElsePower != nil || len(c.Conditions) > 0) {
		return fmt.Errorf("follow_heating требует reassert без других действий и условий")
	}
	copyFields := a.FollowHeating || a.CopyPower || a.Setpoint != nil && a.Setpoint.master || a.Calibration != nil && a.Calibration.master
	if copyFields != (c.Master != "") || copyFields && (names[c.Master] == "" || c.Master == a.Device) {
		return fmt.Errorf("укажите отдельный master для копируемых свойств")
	}
	if c.Type == "reassert" && (c.Protective || len(c.Additional) > 0) {
		return fmt.Errorf("reassert требует одного получателя без protective")
	}
	return nil
}
func (c ruleConfig) actionDescription(names map[string]string) string {
	a := c.Action
	if a.FollowHeating {
		return "Следовать за " + names[c.Master] + " по нагреву · включить и задать максимум или выключить и задать минимум, включая manual"
	}
	var parts []string
	if a.Power != nil {
		parts = append(parts, powerWord(*a.Power))
	}
	if a.ElsePower != nil {
		parts = append(parts, "иначе "+powerWord(*a.ElsePower))
	}
	if a.CopyPower {
		parts = append(parts, "режим от мастера")
	}
	if a.Setpoint != nil {
		parts = append(parts, "уставка "+a.Setpoint.label())
	}
	if a.Calibration != nil {
		parts = append(parts, "калибровка "+a.Calibration.label())
	}
	if c.Master != "" {
		parts = append(parts, "мастер — "+names[c.Master])
	}
	return strings.Join(parts, ", ")
}

// Values point to immutable MQTT snapshots, never to mutable card fields.
type climateUpdate struct {
	followHeating                          bool
	target, calibration                    *float64
	master                                 string
	copyPower, copyTarget, copyCalibration bool
}

// Recheck copied fields under the MQTT lock immediately before each publish,
// including retries. A later trigger will resolve a changed master again.
func (cmd Command) current(cards []*Card, now int64) bool {
	x := cmd.climate
	if x == nil || x.master == "" {
		return true
	}
	for _, c := range cards {
		if c.ID != x.master {
			continue
		}
		if c.offline || c.controlOffline {
			return false
		}
		if x.followHeating {
			heating, known := c.heatingState(now)
			return known && heating == *cmd.Power
		}
		if x.copyPower && (c.Enabled == nil || *c.Enabled != *cmd.Power || !c.fresh(c.powerTime, now)) {
			return false
		}
		if x.copyTarget && (c.Target == nil || *c.Target != *x.target || !c.fresh(c.targetAt, now)) {
			return false
		}
		return !x.copyCalibration || c.calibration != nil && *c.calibration == *x.calibration && c.fresh(c.calibrationAt, now)
	}
	return false
}

func (cmd Command) description() string {
	if cmd.solar != nil {
		return cmd.solar.description()
	}
	if cmd.auto {
		return "Вернуть полы в Auto"
	}
	if m := cmd.maintenance; m != nil {
		if m.program != nil {
			if m.offset != nil {
				return fmt.Sprintf("Обновить часы и расписание · поправка %+g °C", *m.offset)
			}
			return "Обновить часы и расписание"
		}
		return "Синхронизировать часы"
	}
	var parts []string
	if cmd.Power != nil {
		parts = append(parts, powerWord(*cmd.Power))
	}
	if x := cmd.climate; x != nil {
		if x.target != nil {
			parts = append(parts, fmt.Sprintf("уставка %g °C", *x.target))
		}
		if x.calibration != nil {
			parts = append(parts, fmt.Sprintf("калибровка %g °C", *x.calibration))
		}
	}
	if cmd.Target != nil {
		parts = append(parts, fmt.Sprintf("Уставка %g °C", *cmd.Target))
	}
	return strings.Join(parts, " · ")
}
func validNumber(v, lo, hi, step float64) bool {
	if !finite(v) || v < lo || v > hi || hi <= lo || step <= 0 {
		return false
	}
	n := (v - lo) / step
	return math.Abs(n-math.Round(n)) < 1e-6
}
func (c Card) fields(cmd Command) map[string]any {
	if m := cmd.maintenance; m != nil {
		now := time.Now()
		if c.thermo.bht != m.bht || !c.clockReady(now.UnixMilli()) || m.program != nil && (!c.programReady(now.UnixMilli(), *m.program) || !c.acceptsOffset(m.offset)) {
			return nil
		}
		return m.clock(now)
	}
	if cmd.guard {
		if !c.CanPower || c.control == "" || c.offline || c.controlOffline {
			return nil
		}
		if !cmd.auto {
			return map[string]any{c.Power: c.Off}
		}
		if !c.thermo.compatible || !c.thermo.canAuto {
			return nil
		}
		mode, value := c.thermo.autoMode()
		return map[string]any{c.Power: c.On, mode: value}
	}
	if cmd.climate == nil {
		key, v := c.command(cmd)
		if key == "" {
			return nil
		}
		return map[string]any{key: v}
	}
	if c.controlOffline || c.offline || c.control == "" {
		return nil
	}
	payload := map[string]any{}
	if cmd.Power != nil {
		if !c.CanPower {
			return nil
		}
		value := c.Off
		if *cmd.Power {
			value = c.On
		}
		payload[c.Power] = value
	}
	if v := cmd.climate.target; v != nil {
		if !cmd.climate.followHeating && c.thermo.compatible && c.thermo.mode == "manual" {
			return nil
		}
		if !c.CanSet || !validNumber(*v, c.Min, c.Max, c.Step) {
			return nil
		}
		payload[c.Setpoint] = *v
	}
	if v := cmd.climate.calibration; v != nil {
		f := c.calibrationFeature
		if f.Access&2 == 0 || !validNumber(*v, f.Min, f.Max, f.Step) {
			return nil
		}
		payload[calibrationKey] = *v
	}
	return payload
}
func (r *rule) resolveClimate(cards map[string]Card, at int64) (string, bool) {
	a := r.cfg.Action
	dest, src := cards[a.Device], cards[r.cfg.Master]
	if a.Setpoint != nil && dest.thermo.compatible && dest.thermo.mode == "manual" {
		return "Ручной режим термостата · уставка сохранена", false
	}
	update := &climateUpdate{master: r.cfg.Master, copyPower: a.CopyPower, copyTarget: a.Setpoint != nil && a.Setpoint.master, copyCalibration: a.Calibration != nil && a.Calibration.master}
	r.request = Command{ID: a.Device, Power: a.Power, climate: update}
	var missing []string
	record := func(label string, ok bool, value string) {
		if !ok {
			missing = append(missing, label)
			value = "нет свежих данных"
		}
		r.LastResult.Readings = append(r.LastResult.Readings, src.Name+" · "+label+" · "+value)
	}
	online := !src.controlOffline && !src.offline
	if a.CopyPower {
		r.request.Power = src.Enabled
		valid := online && src.Enabled != nil && src.fresh(src.powerTime, at)
		word := ""
		if valid {
			word = relayState(*src.Enabled)
		}
		record("режим", valid, word)
	}
	resolve := func(spec *climateValue, label string, v *float64, t int64) *float64 {
		if spec == nil {
			return nil
		}
		if !spec.master {
			return &spec.value
		}
		valid := online && v != nil && finite(*v) && src.fresh(t, at)
		word := ""
		if valid {
			word = fmt.Sprintf("%g °C", *v)
		}
		record(label, valid, word)
		return v
	}
	update.target = resolve(a.Setpoint, "уставка", src.Target, src.targetAt)
	update.calibration = resolve(a.Calibration, "калибровка", src.calibration, src.calibrationAt)
	if len(missing) > 0 {
		return src.Name + " · нет свежих данных: " + strings.Join(missing, ", "), false
	}
	if r.cfg.Master != "" && src.control != "" && src.control == dest.control {
		return "Мастер и получатель привязаны к одному устройству", false
	}
	if len(dest.fields(r.request)) == 0 {
		return dest.Name + " · нет связи, права записи или значение вне диапазона Z2M", false
	}
	matched := r.request.Power == nil || dest.Enabled != nil && *dest.Enabled == *r.request.Power && dest.fresh(dest.powerTime, at)
	matched = matched && (update.target == nil || dest.Target != nil && *update.target == *dest.Target && dest.fresh(dest.targetAt, at))
	matched = matched && (update.calibration == nil || dest.calibration != nil && *update.calibration == *dest.calibration && dest.fresh(dest.calibrationAt, at))
	return "", matched
}

// A slow climate acknowledgement must not stall protective checks or the API.
// Copy the published journal snapshot before changing the confirmation.
func (e *engine) runQueued(ctx context.Context, id string, r *rule, snapshot rule) {
	defer e.workers.Done()
	var code int
	var msg string
	var pending []string
	if b := snapshot.request.solar; b != nil {
		code, msg, pending = e.sendSolar(ctx, id, b, snapshot.LastResult)
	} else {
		code, msg = e.execute(ctx, id, snapshot.cfg, snapshot.request, snapshot.LastResult)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rules[id] != r {
		return
	}
	zone := snapshot.request.ID
	if snapshot.cfg.Devices != nil {
		if r.syncing[zone] != snapshot.RunSeq {
			return
		}
		delete(r.syncing, zone)
	} else {
		if !r.inFlight || r.LastResult != snapshot.LastResult {
			return
		}
		r.inFlight = false
	}
	if m := snapshot.request.maintenance; m != nil && m.clockSent {
		program := m.program
		if code != 204 {
			program = nil
		}
		r.maintenanceDone(zone, time.UnixMilli(snapshot.LastCheck).In(e.loc), program)
	}
	if b := snapshot.request.solar; b != nil && b.auto {
		r.Solar.Restore = pending
		if r.Solar.Attempts >= 3 {
			r.Solar.Restore = nil
		} else if len(pending) > 0 {
			r.nextCheck = time.UnixMilli(snapshot.LastCheck).In(e.loc).Add(time.Minute)
		}
	}
	if code == 204 {
		msg = snapshot.request.confirmation()
		r.LastSuccess = max(r.LastSuccess, snapshot.LastCheck)
	}
	res := *snapshot.LastResult
	res.Outcome = snapshot.request.description() + " · " + commandMessage(msg)
	res.Failed = code != 204
	if r.RunSeq == snapshot.RunSeq {
		r.LastResult = &res
		r.status = res.Outcome
	}
	run := snapshot.Runs[0]
	run.Result = &res
	run.Message = res.Outcome
	run.Failed = res.Failed
	r.Runs = append([]runEntry(nil), r.Runs...)
	for i, x := range r.Runs {
		if x.Seq == run.Seq {
			r.Runs[i] = run
			break
		}
	}
	r.pending = append(r.pending, run)
	if err := e.save(id, r); err != nil {
		e.problem = err.Error()
	}
	e.signal()
	for r.queued > 0 && !r.inFlight {
		now := time.Now().In(e.loc)
		if ctx.Err() != nil || !r.Enabled || r.Pause > now.UnixMilli() || !r.cfg.active(now) {
			r.queued = 0
			return
		}
		r.queued--
		e.dispatch(ctx, id, r, now, map[string]string{})
	}
}
