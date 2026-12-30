package main

func (c ruleConfig) followsHeating() bool {
	return c.Type == "reassert" && c.Action != nil && c.Action.FollowHeating
}

// A thermostat in heat mode can still be idle. Only an explicit power-off
// is enough to infer idle without a live running_state report.
func (c Card) heatingState(at int64) (bool, bool) {
	if c.offline || c.controlOffline || c.Running == "" {
		return false, false
	}
	if c.Enabled != nil && !*c.Enabled && c.fresh(c.powerTime, at) {
		return false, true
	}
	if c.Active == nil || !c.fresh(c.ActiveAt, at) {
		return false, false
	}
	return *c.Active, true
}

func (r *rule) followHeating(cards map[string]Card, at int64) (bool, bool) {
	src, dst := cards[r.cfg.Master], cards[r.cfg.destination()]
	result := r.LastResult
	read := func(c Card) (bool, bool) {
		active, known := c.heatingState(at)
		text := "нет свежего состояния нагрева"
		if known {
			text = "не греет"
			if active {
				text = "греет"
			}
		}
		result.Readings = append(result.Readings, c.Name+" · "+text)
		return active, known
	}
	want, masterKnown := read(src)
	current, followerKnown := read(dst)
	if !masterKnown || !followerKnown {
		r.waiting("Ожидание состояния нагрева обоих термостатов")
		return false, false
	}
	if src.control == "" || src.control == dst.control {
		r.waiting("Проверьте привязки мастера и ведомого")
		return false, false
	}
	if want == current {
		result.Reason = "Оба термостата не греют"
		if want {
			result.Reason = "Оба термостата греют"
		}
		return false, false
	}
	target := dst.Min
	result.Reason = src.Name + " не греет, " + dst.Name + " греет"
	if want {
		target = dst.Max
		result.Reason = src.Name + " греет, " + dst.Name + " не греет"
	}
	r.request = Command{ID: dst.ID, Power: &want, climate: &climateUpdate{master: src.ID, followHeating: true, target: &target}}
	if len(dst.fields(r.request)) == 0 {
		r.waiting("Проверьте управление питанием и диапазон уставки ведомого в Z2M")
		return false, false
	}
	return true, true
}
