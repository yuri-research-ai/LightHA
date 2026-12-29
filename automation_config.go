package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type ruleConfig struct {
	Name          string
	Type          string
	DryRun        bool           `yaml:"dry_run"`
	CheckInterval *time.Duration `yaml:"check_interval"`
	Device        string
	Sensor        string
	Calculate     string  `yaml:"calculate_at"`
	Ready         string  `yaml:"ready_at"`
	Target        float64 `yaml:"target_temperature"`
	Minutes       float64 `yaml:"minutes_per_degree"`
	Schedule      []struct{ Time string }
	Conditions    []condition
	Action        *struct {
		Device string
		Power  *bool
	}
}

type condition struct {
	Device string
	Sensor string
	Metric string
	Below  *float64
	Equals *float64
	Power  *bool
	For    time.Duration
}

func decodeConfig(body string, devices map[string]string) (ruleConfig, error) {
	var cfg ruleConfig
	d := yaml.NewDecoder(strings.NewReader(body))
	d.KnownFields(true)
	if err := d.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("YAML: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return cfg, fmt.Errorf("один документ YAML на файл")
	}
	return cfg, cfg.validate(devices)
}
func clockOK(v string) bool {
	_, err := time.Parse("15:04", v)
	return len(v) == 5 && err == nil
}
func (r ruleConfig) validate(devices map[string]string) error {
	if v := r.CheckInterval; v != nil && (r.Type != "state" || *v < time.Second || *v%time.Second != 0) {
		return fmt.Errorf("check_interval допустим только для state и должен составлять целое число секунд от 1s")
	}
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("не задано name")
	}
	if r.Type == "heat_by_time" {
		if r.Action != nil || len(r.Schedule)+len(r.Conditions) > 0 {
			return fmt.Errorf("лишние условия или действия для heat_by_time")
		}
		if !clockOK(r.Calculate) || !clockOK(r.Ready) || r.Calculate >= r.Ready {
			return fmt.Errorf("calculate_at и ready_at должны быть в формате ЧЧ:ММ и идти по порядку в пределах суток")
		}
		if !(r.Target > 0 && r.Target <= 100 && r.Minutes > 0 && r.Minutes <= 1440) {
			return fmt.Errorf("проверьте target_temperature и minutes_per_degree")
		}
		if devices[r.Sensor] == "" {
			return fmt.Errorf("не найден датчик %q", r.Sensor)
		}
	} else {
		if r.Device != "" || r.Sensor != "" || r.Calculate != "" || r.Ready != "" || r.Target != 0 || r.Minutes != 0 {
			return fmt.Errorf("параметры нагрева допустимы только для heat_by_time")
		}
		if r.Action == nil || r.Action.Power == nil {
			return fmt.Errorf("требуется action с device и power")
		}
		switch r.Type {
		case "schedule":
			if len(r.Schedule) == 0 {
				return fmt.Errorf("пустое расписание")
			}
			prev := ""
			for _, s := range r.Schedule {
				if !clockOK(s.Time) || s.Time <= prev {
					return fmt.Errorf("время %q: нужен формат ЧЧ:ММ по возрастанию", s.Time)
				}
				prev = s.Time
			}
		case "state":
			if len(r.Schedule) > 0 || len(r.Conditions) == 0 {
				return fmt.Errorf("для state нужны условия без расписания")
			}
		default:
			return fmt.Errorf("неизвестный type %q", r.Type)
		}
		for i, q := range r.Conditions {
			ok := false
			switch q.Metric {
			case "temperature":
				ok = q.Sensor != "" && q.Device == "" && q.Below != nil && !math.IsNaN(*q.Below) && !math.IsInf(*q.Below, 0) && q.For == 0 && q.Power == nil && q.Equals == nil
			case "power_w":
				ok = q.Device != "" && q.Sensor == "" && q.Equals != nil && *q.Equals >= 0 && !math.IsInf(*q.Equals, 0) && q.Power == nil && q.Below == nil
			case "":
				ok = q.Device != "" && q.Sensor == "" && q.Power != nil && q.Equals == nil && q.Below == nil
			}
			if !ok || q.For < 0 {
				return fmt.Errorf("условие %d: проверьте metric, значение и for", i+1)
			}
			if devices[q.id()] == "" {
				return fmt.Errorf("условие %d: неизвестное устройство %q", i+1, q.id())
			}
		}
	}
	if devices[r.destination()] == "" {
		return fmt.Errorf("устройство %q не найдено", r.destination())
	}
	return nil
}
func (q condition) id() string {
	if q.Sensor != "" {
		return q.Sensor
	}
	return q.Device
}
func (r ruleConfig) destination() string {
	if r.Action != nil {
		return r.Action.Device
	}
	return r.Device
}
func (r ruleConfig) on() bool { return r.Type == "heat_by_time" || *r.Action.Power }
func powerWord(v bool) string {
	if v {
		return "Включить"
	}
	return "Выключить"
}
func (r ruleConfig) describe(names map[string]string) (string, string) {
	name := names[r.destination()]
	if r.Type == "heat_by_time" {
		return "Ежедневно · расчёт в " + r.Calculate, fmt.Sprintf("%s · нагреть до %g °C к %s · %g мин/°C", name, r.Target, r.Ready, r.Minutes)
	}
	when := "По состоянию"
	if d := r.CheckInterval; d != nil {
		if *d%time.Minute == 0 {
			when += fmt.Sprintf(" · каждые %d мин", int(d.Minutes()))
		} else {
			when += fmt.Sprintf(" · каждые %d с", int(d.Seconds()))
		}
	}
	if r.Type == "schedule" {
		var times []string
		for _, s := range r.Schedule {
			times = append(times, s.Time)
		}
		when = "Ежедневно · " + strings.Join(times, ", ")
	}
	var parts []string
	for _, q := range r.Conditions {
		text := names[q.id()] + " "
		switch q.Metric {
		case "temperature":
			text += fmt.Sprintf("< %g °C", *q.Below)
		case "power_w":
			text += fmt.Sprintf("= %g Вт", *q.Equals)
		default:
			if *q.Power {
				text += "включён"
			} else {
				text += "выключен"
			}
		}
		if q.For > 0 {
			duration := q.For.String()
			if q.For%time.Minute == 0 {
				duration = fmt.Sprintf("%d мин", int(q.For.Minutes()))
			}
			text += " ≥ " + duration
		}
		parts = append(parts, text)
	}
	action := powerWord(r.on()) + " · " + name
	if len(parts) > 0 {
		action = strings.Join(parts, " и ") + " → " + action
	}
	return when, action
}
