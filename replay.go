package main

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Run a private rule against observed samples. Never call tick or publish.
type replayStream struct {
	temp, humidity, watts, target, calibration, mode [][]any
	master                                           bool
	relay, active                                    [][2]int64
}

func (s *replayStream) advance(c Card, at int64) Card {
	pull := func(values *[][]any, v **float64, t *int64, watt bool) {
		for len(*values) > 0 && (*values)[0][0].(int64) <= at {
			p := (*values)[0]
			*values = (*values)[1:]
			value, stamp := p[1].(float64), p[0].(int64)
			if watt && (*v == nil || **v != value || !c.fresh(*t, stamp)) {
				c.wattsChanged = stamp
			}
			*t = stamp
			*v = &value
		}
	}
	pull(&s.temp, &c.Value, &c.tempLive, false)
	pull(&s.humidity, &c.Humidity, &c.HumidityAt, false)
	pull(&s.watts, &c.Watts, &c.WattTime, true)
	for len(s.relay) > 0 && s.relay[0][0] <= at {
		ev := s.relay[0]
		s.relay = s.relay[1:]
		c.switched = ev[0]
		if ev[1] < 0 {
			c.Enabled = nil
			continue
		}
		v := ev[1] == 1
		c.Enabled = &v
	}
	for len(s.active) > 0 && s.active[0][0] <= at {
		ev := s.active[0]
		s.active = s.active[1:]
		c.Active = nil
		if ev[1] >= 0 {
			v := ev[1] == 1
			c.Active = &v
		}
	}
	// Activity history records transitions and gaps, not every report.
	if c.Active != nil {
		c.ActiveAt = at
	}
	pull(&s.target, &c.Target, &c.targetAt, false)
	pull(&s.calibration, &c.calibration, &c.calibrationAt, false)
	if s.master {
		var mode *float64
		pull(&s.mode, &mode, &c.powerTime, false)
		if mode != nil && c.Enabled != nil && (*mode == 1) != *c.Enabled {
			c.powerTime = 0
		}
	} else if c.Enabled != nil {
		c.powerTime = at
	}
	return c
}

type replayResult struct {
	Checks, Fires, Missing int
	Examples               []runEntry
}

func (a *app) replay(w http.ResponseWriter, req *http.Request) {
	if a.rules == nil {
		http.NotFound(w, req)
		return
	}
	q := req.URL.Query()
	days, _ := strconv.Atoi(q.Get("days"))
	if days < 1 || days > 90 {
		days = 7
	}
	e := a.rules
	e.mu.Lock()
	src := e.rules[q.Get("id")]
	if src == nil || src.Source == "" {
		e.mu.Unlock()
		http.NotFound(w, req)
		return
	}
	cfg := e.effectiveConfig(src.cfg)
	e.mu.Unlock()
	if cfg.Type == "solar_guard" {
		http.Error(w, "solar_guard requires live daylight and device state", 400)
		return
	}
	if cfg.Type == "thermostat" {
		http.Error(w, "Для сверки расписания нужен текущий режим термостата", 400)
		return
	}
	if rate, _ := strconv.ParseFloat(q.Get("rate"), 64); rate >= 1 && rate <= 30 && cfg.Type == "heat_by_time" {
		cfg.Minutes = rate
	}
	now := time.Now().In(e.loc)
	start := atTime(now.AddDate(0, 0, -days), "00:00")
	end := atTime(now, "00:00")
	step := time.Minute
	if cfg.Type == "state" || cfg.Type == "reassert" {
		step = time.Second
		if cfg.CheckInterval != nil {
			step = *cfg.CheckInterval
		}
	}
	if end.Sub(start)/step > 650000 {
		http.Error(w, "Выберите меньше дней для частых проверок", 400)
		return
	}
	ids := map[string]bool{cfg.destination(): true}
	if cfg.Sensor != "" {
		ids[cfg.Sensor] = true
	}
	if cfg.Master != "" {
		ids[cfg.Master] = true
	}
	for _, cond := range cfg.Conditions {
		ids[cond.id()] = true
		if cond.SensorBelow != "" {
			ids[cond.SensorBelow] = true
		}
	}
	for _, d := range cfg.Additional {
		ids[d.Device] = true
	}
	cards := map[string]Card{}
	a.mu.Lock()
	for _, c := range a.cards {
		if ids[c.ID] {
			cards[c.ID] = Card{Config: c.Config, CanPower: c.CanPower, CanSet: c.CanSet, control: c.control, calibrationFeature: c.calibrationFeature}
		}
	}
	a.mu.Unlock()
	streams := map[string]*replayStream{}
	for id, c := range cards {
		begin := start.Add(-time.Hour).UnixMilli()
		h, p, err := histories(a.db, id, begin, end.UnixMilli())
		hum, err2 := readHistory(a.db, id+":humidity", begin, end.UnixMilli())
		relay, err3 := readHistory(a.db, id+":relay", begin, end.UnixMilli())
		if err != nil || err2 != nil || err3 != nil {
			http.Error(w, "history", 500)
			return
		}
		events := relay.Events
		if c.Running == "" && (len(events) == 0 || events[0][0] > begin) {
			head := h.Events
			if len(events) > 0 {
				for len(head) > 0 && head[len(head)-1][0] >= events[0][0] {
					head = head[:len(head)-1]
				}
			}
			events = append(head, events...)
		}
		stream := &replayStream{temp: h.Points, humidity: hum.Points, watts: p.Points, relay: events, master: id == cfg.Master}
		if cfg.followsHeating() {
			stream.active = h.Events
		}
		if stream.master || id == cfg.destination() && cfg.Action.climate() {
			for key, points := range map[string]*[][]any{":target": &stream.target, ":calibration": &stream.calibration, ":mode": &stream.mode} {
				data, err := readHistory(a.db, id+key, begin, end.UnixMilli())
				if err != nil {
					http.Error(w, "history", 500)
					return
				}
				*points = data.Points
			}
		}
		streams[id] = stream
	}
	r := rule{cfg: cfg}
	result := replayResult{}
	for t := start; t.Before(end); t = t.Add(step) {
		if req.Context().Err() != nil {
			return
		}
		if !cfg.active(t) {
			continue
		}
		for id, s := range streams {
			cards[id] = s.advance(cards[id], t.UnixMilli())
		}
		old := r.LastResult
		fire, _ := r.decide(t, cards)
		if old == r.LastResult {
			continue
		}
		result.Checks++
		if fire && r.block(t, override{}, nil, cards) == "" {
			result.Fires++
			r.LastFire = t.UnixMilli()
			if r.CountDay != t.Format(time.DateOnly) {
				r.CountDay = t.Format(time.DateOnly)
				r.Count = 0
			}
			r.Count++
			if len(result.Examples) < 50 {
				result.Examples = append(result.Examples, runEntry{At: t.UnixMilli(), Message: fmt.Sprintf("%s · %s", r.request.description(), r.LastResult.Reason), Result: r.LastResult})
			}
		}
		if r.LastResult.Outcome == "Проверка отложена" {
			result.Missing++
		}
	}
	reply(w, result)
}
