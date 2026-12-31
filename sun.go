package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"
)

// Limassol city centre. Never send sensor readings or home coordinates.
const latitude, longitude = 34.68406, 33.03794

var cyprus = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Nicosia")
	if err != nil {
		panic(err)
	}
	return loc
}()

type sunDay struct {
	rise, set time.Time
	remote    bool
}

// NOAA fractional-year approximation, evaluated at noon. Limassol has
// both crossings every day. Work in UTC before converting for display.
func localSun(now time.Time) sunDay {
	year, month, day := now.In(cyprus).Date()
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	days := time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC).YearDay()
	g := 2 * math.Pi * float64(date.YearDay()-1) / float64(days)
	s, c := math.Sincos(g)
	s2, c2 := math.Sincos(2 * g)
	s3, c3 := math.Sincos(3 * g)
	eq := 229.18 * (0.000075 + 0.001868*c - 0.032077*s - 0.014615*c2 - 0.040849*s2)
	dec := 0.006918 - 0.399912*c + 0.070257*s - 0.006758*c2 + 0.000907*s2 - 0.002697*c3 + 0.00148*s3
	const rad = math.Pi / 180
	lat := latitude * rad
	angle := math.Acos(math.Cos(90.833*rad)/(math.Cos(lat)*math.Cos(dec))-math.Tan(lat)*math.Tan(dec)) / rad
	noon := 720 - 4*longitude - eq
	at := func(m float64) time.Time { return date.Add(time.Duration(math.Round(m*60)) * time.Second).In(cyprus) }
	return sunDay{rise: at(noon - 4*angle), set: at(noon + 4*angle)}
}

func fetchSun(ctx context.Context, client *http.Client, now time.Time) (sunDay, error) {
	date := now.In(cyprus).Format(time.DateOnly)
	url := fmt.Sprintf("https://api.sunrise-sunset.org/json?lat=%.5f&lng=%.5f&date=%s&formatted=0", latitude, longitude, date)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return sunDay{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return sunDay{}, err
	}
	defer resp.Body.Close()
	var data struct {
		Status  string
		Results struct{ Sunrise, Sunset time.Time }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&data) != nil || data.Status != "OK" {
		return sunDay{}, fmt.Errorf("invalid sunrise response")
	}
	d := sunDay{data.Results.Sunrise.In(cyprus), data.Results.Sunset.In(cyprus), true}
	est := localSun(now)
	if d.rise.Sub(est.rise).Abs() > 20*time.Minute || d.set.Sub(est.set).Abs() > 20*time.Minute {
		return sunDay{}, fmt.Errorf("unexpected solar window")
	}
	return d, nil
}

func (e *engine) daylight(now time.Time) sunDay {
	if e.sun.rise.Format(time.DateOnly) == now.In(cyprus).Format(time.DateOnly) {
		return e.sun
	}
	return localSun(now)
}

// Run outside the scheduler lock. One successful fetch per Cyprus day,
// hourly retries on failure. The isolated demo always uses the local model.
func (e *engine) refreshSun(ctx context.Context, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.app.demo || now.Before(e.sunRetry) || e.sun.remote && e.sun.rise.Format(time.DateOnly) == now.In(cyprus).Format(time.DateOnly) {
		return
	}
	for _, r := range e.rules {
		if !r.Enabled || r.cfg.Type != "solar_guard" {
			continue
		}
		e.sunRetry = now.Add(time.Hour)
		e.workers.Add(1)
		go func() {
			defer e.workers.Done()
			day, err := fetchSun(ctx, &http.Client{Timeout: 5 * time.Second}, now)
			if err != nil {
				return
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			e.sun = day
			for _, rule := range e.rules {
				if rule.cfg.Type == "solar_guard" && rule.nextCheck.After(now) {
					if len(rule.Solar.Restore) > 0 || rule.Solar.Active && !day.daytime(now) {
						continue
					}
					if now.Before(day.rise) {
						rule.nextCheck = day.rise
					} else if rule.nextCheck.After(day.set) {
						rule.nextCheck = day.set
					}
				}
			}
		}()
		return
	}
}
