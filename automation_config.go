package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type extraAction struct {
	Device string
	Power  *bool
}
type ruleAction struct {
	FollowHeating bool `yaml:"follow_heating"`
	Device        string
	Power         *bool
	ElsePower     *bool `yaml:"else_power"`
	CopyPower     bool  `yaml:"copy_power"`
	Setpoint      *climateValue
	Calibration   *climateValue `yaml:"local_temperature_calibration"`
}
type ruleConfig struct {
	Devices                []string
	Floors                 []string
	RateAbove              *float64 `yaml:"rate_above"`
	following              bool
	Offset                 *float64 `yaml:"local_temperature_calibration"`
	Weekly                 *weeklyProgram
	TimeStart              string `yaml:"time_start"`
	Master                 string
	Mode                   string
	Days                   []int
	Windows                []struct{ Start, End string }
	Priority, Retries      int
	Timeout, Cooldown      time.Duration
	DailyLimit             int `yaml:"daily_limit"`
	Any, Learn, Protective bool
	Additional             []extraAction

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
	Action        *ruleAction
}

type condition struct {
	Device      string
	Sensor      string
	Metric      string
	Below       *float64
	Above       *float64
	SensorBelow string `yaml:"sensor_below"`
	Hysteresis  float64
	Equals      *float64
	Power       *bool
	For         time.Duration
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
	if r.Priority < 0 || r.Retries < 0 || r.Retries > 2 || r.Timeout < 0 || r.Timeout > 30*time.Second || r.Timeout > 0 && r.Timeout < time.Second || r.Cooldown < 0 || r.DailyLimit < 0 || len(r.Additional) > 5 {
		return fmt.Errorf("неверные ограничения правила")
	}
	if r.Devices != nil && r.Type != "thermostat" {
		return fmt.Errorf("devices only applies to thermostat")
	}
	if r.Type == "solar_guard" {
		return r.validateSolar(devices)
	}
	if r.Floors != nil || r.RateAbove != nil {
		return fmt.Errorf("floors and rate_above require solar_guard")
	}
	if r.Type == "thermostat" {
		if strings.TrimSpace(r.Name) == "" {
			return fmt.Errorf("не задано name")
		}
		return r.validateThermostat(devices)
	}
	if r.Weekly != nil || r.TimeStart != "" || r.Offset != nil {
		return fmt.Errorf("weekly, local_temperature_calibration и time_start только для thermostat")
	}
	if err := r.validateAction(devices); err != nil {
		return err
	}
	if r.Learn && r.Type != "heat_by_time" || r.Protective && (r.Action == nil || r.Action.Power == nil || *r.Action.Power || len(r.Additional) > 0) {
		return fmt.Errorf("learn только для нагрева, protective только для отключения")
	}
	for _, day := range r.Days {
		if day < 1 || day > 7 {
			return fmt.Errorf("days от 1 до 7")
		}
	}
	for _, w := range r.Windows {
		if !clockOK(w.Start) || !clockOK(w.End) || w.Start >= w.End {
			return fmt.Errorf("некорректное окно активности")
		}
	}
	used := map[string]bool{r.destination(): true}
	for _, act := range r.Additional {
		if devices[act.Device] == "" || act.Power == nil || used[act.Device] {
			return fmt.Errorf("проверьте additional")
		}
		used[act.Device] = true
	}
	if v := r.CheckInterval; v != nil && (r.Type != "state" && r.Type != "reassert" || *v < time.Second || *v%time.Second != 0) {
		return fmt.Errorf("check_interval допустим только для state или reassert и должен составлять целое число секунд от 1s")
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

		switch r.Type {
		case "reassert":
			if r.CheckInterval == nil || len(r.Schedule) > 0 {
				return fmt.Errorf("для reassert нужен check_interval без schedule")
			}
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
			if q.Above != nil || q.SensorBelow != "" {
				if q.Metric != "temperature" || q.Below != nil || q.Above != nil && q.SensorBelow != "" {
					return fmt.Errorf("условие %d: выберите один порог температуры", i+1)
				}
				if q.Above != nil && !finite(*q.Above) {
					return fmt.Errorf("условие %d: неверный above", i+1)
				}
				if q.SensorBelow != "" && (devices[q.SensorBelow] == "" || q.SensorBelow == q.Sensor) {
					return fmt.Errorf("условие %d: проверьте sensor_below", i+1)
				}
			}
			switch q.Metric {
			case "temperature", "humidity":
				ok = q.Sensor != "" && q.Device == "" && (q.Below != nil && finite(*q.Below) || q.Above != nil || q.SensorBelow != "") && q.For == 0 && q.Power == nil && q.Equals == nil
			case "power_w":
				ok = q.Device != "" && q.Sensor == "" && q.Equals != nil && *q.Equals >= 0 && !math.IsInf(*q.Equals, 0) && q.Power == nil && q.Below == nil
			case "":
				ok = q.Device != "" && q.Sensor == "" && q.Power != nil && q.Equals == nil && q.Below == nil
			}
			if !ok || q.For < 0 || q.Hysteresis < 0 || math.IsNaN(q.Hysteresis) || math.IsInf(q.Hysteresis, 0) || q.Hysteresis > 0 && (q.Below == nil || r.Type != "state") {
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
func (r ruleConfig) on() bool {
	return r.Type == "heat_by_time" || r.Action != nil && r.Action.Power != nil && *r.Action.Power
}
func powerWord(v bool) string {
	if v {
		return "Включить"
	}
	return "Выключить"
}
func (r ruleConfig) describe(names map[string]string) (string, string) {
	name := names[r.destination()]
	if r.Type == "solar_guard" {
		return fmt.Sprintf("Лимасол · от восхода до заката · каждые %d мин", int(r.CheckInterval.Minutes())), fmt.Sprintf("%s > %g °C/ч → Отключить нагрев · %s, %s · Вернуть полы в Auto", names[r.Sensor], *r.RateAbove, name, strings.Join(r.Floors, ", "))
	}
	if r.Type == "thermostat" {
		var zones []string
		for _, id := range r.thermostats() {
			zones = append(zones, names[id]+" ("+id+")")
		}
		return r.describeThermostat(strings.Join(zones, ", "))
	}
	if r.Type == "heat_by_time" {
		action := fmt.Sprintf("%s · нагреть до %g °C к %s · %g мин/°C", name, r.Target, r.Ready, r.Minutes)
		for _, x := range r.Additional {
			action += " · " + powerWord(*x.Power) + " " + names[x.Device]
		}
		return "Ежедневно · расчёт в " + r.Calculate, action
	}
	when := "По состоянию"
	if r.Type == "reassert" {
		when = "Повторная установка"
		if r.Action.FollowHeating {
			when = "Сверка нагрева"
		}
	}
	if d := r.CheckInterval; d != nil {
		if *d == time.Minute {
			when += " · раз в минуту"
		} else if *d%time.Minute == 0 {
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
		case "temperature", "humidity":
			unit := "°C"
			if q.Metric == "humidity" {
				unit = "%"
			}
			switch {
			case q.Above != nil:
				text += fmt.Sprintf("≥ %g °C", *q.Above)
			case q.SensorBelow != "":
				text += "< " + names[q.SensorBelow]
			default:
				text += fmt.Sprintf("< %g %s", *q.Below, unit)
			}
			if q.Hysteresis > 0 {
				text += fmt.Sprintf(" (гистерезис %g)", q.Hysteresis)
			}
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
	action := r.actionDescription(names) + " · " + name
	if len(parts) > 0 {
		join := " и "
		if r.Any {
			join = " или "
		}
		action = strings.Join(parts, join) + " → " + action
	}
	for _, x := range r.Additional {
		action += " · " + powerWord(*x.Power) + " " + names[x.Device]
	}
	return when, action
}

func (c ruleConfig) calendar(label string) string {
	if len(c.Days) > 0 {
		var days []string
		for _, day := range c.Days {
			days = append(days, []string{"", "Пн", "Вт", "Ср", "Чт", "Пт", "Сб", "Вс"}[day])
		}
		label = strings.Join(days, ", ") + " · " + strings.TrimPrefix(label, "Ежедневно · ")
	}
	for _, w := range c.Windows {
		label += " · " + w.Start + "–" + w.End
	}
	if c.Learn {
		label += " · авторасчёт"
	}
	if c.Protective {
		label += " · защитное отключение"
	}
	return label
}
