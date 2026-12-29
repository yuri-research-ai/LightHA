package main

import (
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"time"
)

type cycle struct {
	Start, End                int64
	From, To, Rate, KWh, Cost float64
	Complete, Usable          bool
}
type energy struct {
	ID, Name                                string
	Hours, KWh, Cost, Coverage, Maintenance float64
	Estimated                               bool
	Cycles                                  []cycle
}

func number(key string, def float64) float64 {
	v, err := strconv.ParseFloat(os.Getenv(key), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return def
	}
	return v
}
func tariff(at time.Time) float64 {
	day := number("DAY_RATE", 0)
	if at.Hour() >= int(number("NIGHT_START", 23)) || at.Hour() < int(number("NIGHT_END", 7)) {
		return number("NIGHT_RATE", day)
	}
	return day
}
func charge(a, b int64, w float64, loc *time.Location) (float64, float64) {
	var cost float64
	total := float64(b-a) * w / 3.6e9
	for a < b {
		t := time.UnixMilli(a).In(loc)
		end := min(b, t.Add(time.Hour-time.Duration(t.Minute())*time.Minute-time.Duration(t.Second())*time.Second-time.Duration(t.Nanosecond())).UnixMilli())
		cost += float64(end-a) * w / 3.6e9 * tariff(t)
		a = end
	}
	return total, cost
}
func pointBefore(points [][]any, at int64) (float64, bool) {
	i := sort.Search(len(points), func(i int) bool { return points[i][0].(int64) > at }) - 1
	if i < 0 || at-points[i][0].(int64) > 1800000 {
		return 0, false
	}
	return points[i][1].(float64), true
}
func assess(h history, power history, c Config, start, end int64, loc *time.Location) energy {
	e := energy{ID: c.ID, Name: c.Name, Estimated: len(power.Points) == 0}
	for i, ev := range h.Events {
		if ev[1] != 1 {
			continue
		}
		a, b := max(start, ev[0]), end
		if i+1 < len(h.Events) {
			b = min(end, h.Events[i+1][0])
		}
		if b <= a {
			continue
		}
		e.Hours += float64(b-a) / 3600000
		z := cycle{Start: a, End: b, Complete: ev[0] >= start && i+1 < len(h.Events) && h.Events[i+1][1] == 0}
		v, ok := pointBefore(h.Points, a)
		w, ok2 := pointBefore(h.Points, b)
		z.From, z.To = v, w
		if ok && ok2 && w-v >= 3 && z.Complete && i > 0 && h.Events[i-1][1] == 0 {
			z.Rate = float64(b-a) / 60000 / (w - v)
			z.Usable = z.Rate >= 1 && z.Rate <= 30
			prev := v
			last := a
			for j := sort.Search(len(h.Points), func(i int) bool { return h.Points[i][0].(int64) >= a }); j < len(h.Points); j++ {
				t := h.Points[j][0].(int64)
				if t > b {
					break
				}
				x := h.Points[j][1].(float64)
				if x < prev-0.7 || t-last > 1800000 {
					z.Usable = false
				}
				prev, last = x, t
			}
		}
		if e.Estimated {
			z.KWh, z.Cost = charge(a, b, c.RatedWatts, loc)
			e.KWh += z.KWh
			e.Cost += z.Cost
		}
		e.Cycles = append(e.Cycles, z)
	}
	k := 0
	for i, p := range power.Points {
		t := p[0].(int64)
		a := max(start, t)
		b := min(end, t+1800000)
		if i+1 < len(power.Points) {
			b = min(b, power.Points[i+1][0].(int64))
		}
		if len(p) > 2 {
			b = min(b, t+p[2].(int64))
		}
		if b <= a {
			continue
		}
		watts := p[1].(float64)
		for a < b {
			for k < len(e.Cycles) && e.Cycles[k].End <= a {
				k++
			}
			until := b
			active := k < len(e.Cycles) && e.Cycles[k].Start <= a
			if active {
				until = min(until, e.Cycles[k].End)
			} else if k < len(e.Cycles) {
				until = min(until, e.Cycles[k].Start)
			}
			n, cost := charge(a, until, watts, loc)
			e.KWh += n
			e.Cost += cost
			if active {
				e.Cycles[k].KWh += n
				e.Cycles[k].Cost += cost
			}
			e.Coverage += float64(until-a) / float64(end-start)
			a = until
		}
	}
	for _, z := range e.Cycles {
		if z.Complete && z.From > 0 && z.To >= z.From && z.To-z.From < 2 {
			e.Maintenance += z.KWh
		}
	}
	return e
}
func learned(cycles []cycle, fallback float64) (float64, int) {
	var rates []float64
	for i := len(cycles) - 1; i >= 0 && len(rates) < 20; i-- {
		if cycles[i].Usable {
			rates = append(rates, cycles[i].Rate)
		}
	}
	n := len(rates)
	if n < 3 {
		return fallback, n
	}
	sort.Float64s(rates)
	return (rates[n/2] + rates[(n-1)/2]) / 2, n
}
func histories(db *sql.DB, id string, start, end int64) (history, history, error) {
	h, err := readHistory(db, id, start-1800000, end)
	if err != nil {
		return h, history{}, err
	}
	p, err := readHistory(db, id+":power_w", start-1800000, end)
	return h, p, err
}
func (a *app) analysis(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := time.Now().In(a.ops.loc)
	start, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	end, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	if end == 0 {
		end = now.UnixMilli()
	}
	if start == 0 {
		start = now.AddDate(0, 0, -30).UnixMilli()
	}
	if start < 1 || start >= end || end-start > 93*86400000 || end > now.Add(time.Minute).UnixMilli() {
		http.Error(w, "range", 400)
		return
	}
	a.mu.Lock()
	cs := append([]Config(nil), a.config...)
	a.mu.Unlock()
	list := []energy{}
	for _, c := range cs {
		if q.Get("id") != "" && c.ID != q.Get("id") {
			continue
		}
		h, p, err := histories(a.db, c.ID, start, end)
		if err != nil {
			http.Error(w, "history", 500)
			return
		}
		if len(h.Events)+len(p.Points) == 0 && q.Get("id") == "" {
			continue
		}
		e := assess(h, p, c, start, end, a.ops.loc)
		if q.Get("id") != "" {
			calc, ready, base, goal := "19:00", "22:00", 6.0, 50.0
			if a.rules != nil {
				a.rules.mu.Lock()
				for _, id := range a.rules.ordered() {
					r := a.rules.rules[id]
					if r.cfg.Type == "heat_by_time" && r.cfg.Sensor == c.ID {
						calc, ready, base, goal = r.cfg.Calculate, r.cfg.Ready, r.cfg.Minutes, r.cfg.Target
						if r.TargetUntil > now.UnixMilli() {
							goal = r.Temporary
						}
						break
					}
				}
				a.rules.mu.Unlock()
			}
			rate, n := learned(e.Cycles, base)
			bands := heatCurve(h.Points, e.Cycles, rate)
			v, ok := pointBefore(h.Points, end)
			u, ok2 := pointBefore(h.Points, end-3600000)
			var cooling *float64
			if ok && ok2 {
				d := u - v
				cooling = &d
			}
			type forecast struct {
				Day, Start                        string
				Temperature, Minutes, BaseMinutes float64
				Late                              bool
			}
			var simulation []forecast
			coeff, _ := strconv.ParseFloat(q.Get("rate"), 64)
			if !(coeff >= 1 && coeff <= 30) {
				coeff = rate
			}
			target, _ := strconv.ParseFloat(q.Get("target"), 64)
			if !(target >= 10 && target <= 90) {
				target = goal
			}
			for t := atTime(time.UnixMilli(start).In(a.ops.loc), calc); t.UnixMilli() <= end; t = t.AddDate(0, 0, 1) {
				if t.UnixMilli() < start {
					continue
				}
				temp, valid := pointBefore(h.Points, t.UnixMilli())
				if !valid {
					continue
				}
				minutes := math.Max(0, target-temp) * coeff
				due := atTime(t, ready)
				plan := due.Add(-time.Duration(minutes * float64(time.Minute)))
				if plan.Before(t) {
					plan = t
				}
				text := plan.Format("15:04")
				if minutes == 0 {
					text = "не нужен"
				}
				simulation = append(simulation, forecast{t.Format("02.01"), text, temp, minutes, math.Max(0, target-temp) * base, plan.Add(time.Duration(durationEstimate(temp, target, rate, bands) * float64(time.Minute))).After(due)})
			}
			reply(w, map[string]any{"Energy": e, "Bands": bands, "Estimate": durationEstimate(v, target, rate, bands), "Base": base, "Target": target, "Rate": rate, "N": n, "Cooling": cooling, "Simulation": simulation, "Ready": ready, "Model": fmt.Sprintf("%.2f мин/°C", rate)})
			return
		}
		list = append(list, e)
	}
	if q.Get("id") != "" {
		http.NotFound(w, r)
		return
	}
	reply(w, list)
}

// Learn the slope of each ten-degree band from actual rising segments.
// Give each cycle one vote, regardless of the sensor's reporting frequency.
type heatBand struct {
	Low, High, Rate float64
	Count           int
}

func heatCurve(points [][]any, cycles []cycle, base float64) []heatBand {
	groups := map[int][]cycle{}
	for _, z := range cycles {
		if !z.Usable {
			continue
		}
		type segment struct{ minutes, gain float64 }
		observed := map[int]segment{}
		at, v := z.Start, z.From
		for i := sort.Search(len(points), func(i int) bool { return points[i][0].(int64) > at }); i < len(points); i++ {
			t, x := points[i][0].(int64), points[i][1].(float64)
			if t > z.End {
				break
			}
			if x <= v {
				continue
			}
			k := int(math.Floor((x + v) / 20))
			s := observed[k]
			s.gain += x - v
			s.minutes += float64(t-at) / 60000
			observed[k] = s
			v, at = x, t
		}
		for k, s := range observed {
			rate := s.minutes / s.gain
			if s.gain >= 2 && rate >= 1 && rate <= 30 {
				groups[k] = append(groups[k], cycle{Rate: rate, Usable: true})
			}
		}
	}
	var bands []heatBand
	for k, x := range groups {
		rate, n := learned(x, base)
		if n >= 3 {
			bands = append(bands, heatBand{float64(k * 10), float64((k + 1) * 10), rate, n})
		}
	}
	sort.Slice(bands, func(i, j int) bool { return bands[i].Low < bands[j].Low })
	return bands
}
func durationEstimate(v, target, base float64, bands []heatBand) float64 {
	minutes := math.Max(0, target-v) * base
	for _, b := range bands {
		minutes += math.Max(0, math.Min(target, b.High)-math.Max(v, b.Low)) * (b.Rate - base)
	}
	return minutes
}
func (e *engine) heatRate(r *rule, now time.Time, cards map[string]Card) float64 {
	cfg := r.cfg
	sensor, dest := cards[cfg.Sensor], cards[cfg.Device]
	if !cfg.Learn || r.Planned != 0 || r.Done == now.Format(time.DateOnly) || now.Before(atTime(now, cfg.Calculate)) || !now.Before(atTime(now, cfg.Ready)) {
		return cfg.Minutes
	}
	if dest.Enabled == nil || *dest.Enabled || !dest.fresh(dest.powerTime, now.UnixMilli()) || sensor.Value == nil || !sensor.fresh(sensor.tempLive, now.UnixMilli()) {
		return cfg.Minutes
	}
	target := cfg.Target
	if r.TargetUntil > now.UnixMilli() {
		target = r.Temporary
	}
	gap := target - *sensor.Value
	if gap <= 0 {
		return cfg.Minutes
	}
	start := now.AddDate(0, 0, -30).UnixMilli()
	h, p, err := histories(e.app.db, cfg.Device, start, now.UnixMilli())
	if err != nil {
		return cfg.Minutes
	}
	if cfg.Sensor != cfg.Device {
		temp, err := readHistory(e.app.db, cfg.Sensor, start, now.UnixMilli())
		if err != nil {
			return cfg.Minutes
		}
		h.Points = temp.Points
	}
	cycles := assess(h, p, dest.Config, start, now.UnixMilli(), e.loc).Cycles
	rate, _ := learned(cycles, cfg.Minutes)
	return durationEstimate(*sensor.Value, target, rate, heatCurve(h.Points, cycles, rate)) / gap
}
