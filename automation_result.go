package main

import "fmt"

// A check owns its readings. Later MQTT updates and command confirmations
// must not change the evidence used to make the decision.
type checkResult struct {
	Outcome, Reason string
	Readings        []string
	Failed          bool
}

func relayState(on bool) string {
	if on {
		return "включено"
	}
	return "выключено"
}
func elapsed(ms int64) string {
	seconds := max(ms, 0) / 1000
	if seconds < 60 {
		return fmt.Sprintf("%d с", seconds)
	}
	if seconds%60 == 0 {
		return fmt.Sprintf("%d мин", seconds/60)
	}
	return fmt.Sprintf("%d мин %d с", seconds/60, seconds%60)
}

func reading(metric string, c Card, at int64) (string, string) {
	switch metric {
	case "humidity":
		if c.offline || c.Humidity == nil || !c.fresh(c.HumidityAt, at) {
			return "Влажность неизвестна", "Нет свежей влажности"
		}
		return fmt.Sprintf("%g %%", *c.Humidity), ""
	case "temperature":
		if c.offline || c.Value == nil || !c.fresh(c.tempLive, at) {
			return "Температура неизвестна", "Нет свежей температуры"
		}
		return fmt.Sprintf("%g °C", *c.Value), ""
	case "power_w":
		if c.controlOffline || c.Watts == nil || !c.fresh(c.WattTime, at) {
			return "Мощность неизвестна", "Нет свежей мощности"
		}
		return fmt.Sprintf("%g Вт", *c.Watts), ""
	default:
		if c.controlOffline || c.Enabled == nil || !c.fresh(c.powerTime, at) {
			return "Состояние реле неизвестно", "Нет состояния реле"
		}
		return "Реле " + relayState(*c.Enabled), ""
	}
}

// Called only after reading has verified freshness and presence.
func (q condition) unmet(c Card, at int64) string {
	label, since := "Реле", c.switched
	switch q.Metric {
	case "humidity":
		if *c.Humidity >= *q.Below {
			return fmt.Sprintf("Нужна влажность ниже %g %%", *q.Below)
		}
	case "temperature":
		if q.Above != nil {
			if *c.Value < *q.Above {
				return fmt.Sprintf("Нужна температура не ниже %g °C", *q.Above)
			}
			return ""
		}
		if *c.Value >= *q.Below {
			return fmt.Sprintf("Нужна температура ниже %g °C", *q.Below)
		}
	case "power_w":
		if *c.Watts != *q.Equals {
			return fmt.Sprintf("Нужна мощность %g Вт", *q.Equals)
		}
		label, since = "Мощность", c.wattsChanged
	default:
		if *c.Enabled != *q.Power {
			return "Реле должно быть " + relayState(*q.Power)
		}
	}
	if q.For > 0 && at-since < q.For.Milliseconds() {
		return label + " — прошло " + elapsed(at-since) + " из " + elapsed(q.For.Milliseconds())
	}
	return ""
}

func (r *rule) beginCheck(at int64, cards map[string]Card) {
	r.LastCheck = at
	res := &checkResult{Outcome: "Не сработала"}
	r.LastResult = res
	seen := map[[2]string]bool{}
	add := func(id, metric string, hold bool) {
		key := [2]string{id, metric}
		if seen[key] {
			return
		}
		seen[key] = true
		c := cards[id]
		value, problem := reading(metric, c, at)
		if hold && problem == "" {
			since := c.switched
			if metric == "power_w" {
				since = c.wattsChanged
			}
			value += " · " + elapsed(at-since)
		}
		res.Readings = append(res.Readings, c.Name+" · "+value)
	}
	if r.cfg.Type == "heat_by_time" {
		add(r.cfg.Sensor, "temperature", false)
	}
	for _, q := range r.cfg.Conditions {
		add(q.id(), q.Metric, q.For > 0)
		if q.SensorBelow != "" {
			add(q.SensorBelow, "temperature", false)
		}
	}
	add(r.cfg.destination(), "", false)
	for _, act := range r.cfg.Additional {
		add(act.Device, "", false)
	}
}

func (r *rule) waiting(reason string) {
	r.status = reason
	r.LastResult.Outcome = "Проверка отложена"
	r.LastResult.Reason = reason
}

func commandMessage(detail string) string {
	switch detail {
	case "read only":
		return "Режим только для чтения"
	case "unsupported command":
		return "Команда не поддерживается"
	case "offline or busy":
		return "Устройство недоступно или занято"
	case "offline":
		return "Нет связи"
	case "publish failed":
		return "Ошибка публикации в MQTT"
	case "no confirmation":
		return "Нет подтверждения от устройства"
	case "cancelled":
		return "Отправка отменена"
	}
	return detail
}
