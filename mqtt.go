package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Room                                                                                           string
	Order, FreshMinutes                                                                            int
	RatedWatts                                                                                     float64
	AlertMin, AlertMax                                                                             *float64
	ID, Name, Icon, Sensor, Control, Temperature, Power, On, Off, Setpoint, Running, Heating, Idle string
	WattProperty                                                                                   string
	Min, Max, Step                                                                                 float64
}
type Card struct {
	model                   string
	thermo                  thermostatState
	targetAt, calibrationAt int64
	calibration             *float64
	calibrationFeature      feature
	HumidityAt              int64
	Config
	Value, Humidity, Target, Watts              *float64
	WattTime                                    int64
	tempLive, powerTime, switched, wattsChanged int64
	Enabled, Active                             *bool
	Updated, ActiveAt                           int64
	CanPower, CanSet                            bool
	sensor, control                             string
	offline, controlOffline                     bool
}
type feature struct {
	Property string
	Access   int
	Min      float64 `json:"value_min"`
	Max      float64 `json:"value_max"`
	Step     float64 `json:"value_step"`
	Values   []string
	Features []feature
}
type device struct {
	Name       string `json:"friendly_name"`
	IEEE       string `json:"ieee_address"`
	Definition struct {
		Exposes       []feature
		Model, Vendor string
	}
}
type app struct {
	statusQueue                    map[string]bool
	ops                            operations
	rules                          *engine
	mu                             sync.Mutex
	db                             *sql.DB
	cards                          []*Card
	config                         []Config
	client                         mqtt.Client
	prefix                         string
	write, demo, connected, bridge bool
	changed                        chan struct{}
	pending                        map[string]chan string
	inventory                      bool
	retained                       map[string][]byte
}

func (a *app) notify() { close(a.changed); a.changed = make(chan struct{}) }

func (a *app) discover(devs []device) {
	a.ops.devices = devs
	byName := map[string]device{}
	for _, d := range devs {
		if d.Name == "" || strings.ContainsAny(d.Name, "+#") {
			continue
		}
		if d.IEEE != "" {
			byName[d.IEEE] = d
		}
		byName[d.Name] = d
	}
	for i, c := range a.cards {
		cfg := a.config[i]
		if cfg.Control == "" {
			cfg.Control = cfg.Sensor
		}
		src, ctrl := byName[cfg.Sensor], byName[cfg.Control]
		if c.control != "" && c.control != ctrl.Name {
			c.tempLive = 0
			a.gap(c, time.Now().UnixMilli())
		}
		if c.sensor != src.Name {
			c.offline = false
		}
		if c.control != ctrl.Name {
			c.controlOffline = false
		}
		c.sensor, c.control = src.Name, ctrl.Name
		f := map[string]feature{}
		for _, x := range ctrl.Definition.Exposes {
			f[x.Property] = x
			for _, y := range x.Features {
				f[y.Property] = y
			}
		}
		c.calibrationFeature = f[calibrationKey]
		model := ctrl.Definition.Model
		c.model = model
		bht := model == "BHT-002" && f["program"].Property != "" && f["preset"].Property != ""
		zht := (model == "ZHT-002" || model == "ZHT-NV" || strings.HasPrefix(model, "ZHT-NV-")) && f["programming_mode"].Property != "" && f["schedule_mode"].Property != ""
		if c.thermo.bht != bht || !c.thermo.compatible {
			c.thermo = thermostatState{}
		}
		c.thermo.compatible = bht || zht
		c.thermo.bht = bht
		key, value := c.thermo.autoMode()
		mode := f[key]
		c.thermo.canAuto = mode.Access&2 != 0 && (len(mode.Values) == 0 || has(mode.Values, value))
		c.thermo.writable = f[c.thermo.key()].Access&2 != 0
		if cfg.Temperature == "" {
			cfg.Temperature = "temperature"
			if cfg.Sensor == cfg.Control && f["local_temperature"].Property != "" {
				cfg.Temperature = "local_temperature"
			}
		}
		if cfg.Setpoint == "" {
			for _, key := range []string{"current_heating_setpoint", "occupied_heating_setpoint"} {
				if f[key].Property != "" {
					cfg.Setpoint = key
					break
				}
			}
		}
		if cfg.Setpoint != "" || cfg.Temperature == "local_temperature" {
			mode := f["system_mode"]
			supportsHeat := mode.Access&2 != 0 && (len(mode.Values) == 0 || has(mode.Values, "heat") && has(mode.Values, "off"))
			if cfg.Power == "" && !supportsHeat && f["state"].Access&2 != 0 {
				cfg.Power = "state"
				cfg.On = "ON"
				cfg.Off = "OFF"
			}
			if cfg.Power == "" {
				cfg.Power = "system_mode"
				cfg.On = "heat"
				cfg.Off = "off"
			}
			if cfg.Running == "" {
				cfg.Running = "running_state"
				cfg.Heating = "heat"
				cfg.Idle = "idle"
			}
			sp := f[cfg.Setpoint]
			if sp.Step > 0 {
				cfg.Step = sp.Step
			}
			if sp.Max > sp.Min {
				// Keep configured zone bounds within the hardware range.
				if cfg.Max <= cfg.Min {
					cfg.Min, cfg.Max = sp.Min, sp.Max
				} else {
					cfg.Min = math.Max(cfg.Min, sp.Min)
					cfg.Max = math.Min(cfg.Max, sp.Max)
				}
			}
		}
		c.Config = cfg
		c.CanSet = cfg.Setpoint != "" && cfg.Step > 0 && cfg.Max > cfg.Min && f[cfg.Setpoint].Access&2 != 0
		p := f[cfg.Power]
		c.CanPower = cfg.Power != "" && p.Access&2 != 0 && cfg.On != "" && cfg.Off != "" && cfg.On != cfg.Off
		if len(p.Values) > 0 {
			c.CanPower = c.CanPower && has(p.Values, cfg.On) && has(p.Values, cfg.Off)
		}
	}
}
func has(values []string, s string) bool {
	for _, v := range values {
		if v == s {
			return true
		}
	}
	return false
}

func (a *app) gap(c *Card, at int64) {
	c.HumidityAt = 0
	if err := eventDB(a.db, c.ID+":relay", at, -1); err != nil {
		log.Print(err)
	}
	c.powerTime = 0
	c.WattTime = 0
	c.Watts = nil
	c.switched = 0
	c.wattsChanged = 0
	c.Enabled = nil
	c.Active = nil
	c.ActiveAt = 0
	c.Target = nil
	c.calibration = nil
	c.calibrationAt = 0
	c.targetAt = 0
	c.thermo.modeAt = 0
	c.thermo.programAt = 0
	c.thermo.program = nil
	if err := eventDB(a.db, c.ID, at, -1); err != nil {
		log.Print(err)
	}
}
func eventDB(db *sql.DB, id string, at int64, v int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = event(tx, id, at, v); err != nil {
		return err
	}
	return tx.Commit()
}
func (a *app) disconnect() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.audit(time.Now().UnixMilli(), "", "Система", "MQTT отключён", false)
	a.connected = false
	a.bridge = false
	a.inventory = false
	a.statusQueue = nil
	a.retained = nil
	for _, c := range a.cards {
		c.tempLive = 0
		a.gap(c, time.Now().UnixMilli())
		c.CanPower = false
		c.CanSet = false
	}
	a.notify()
}

func boolean(value any, on, off string) *bool {
	if value == nil || on == "" || off == "" {
		return nil
	}
	b := value == on
	if !b && value != off {
		return nil
	}
	return &b
}

func (a *app) receive(topic string, payload []byte, retained bool, now int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ingest(topic, payload, retained, now)
}

func (a *app) ingest(topic string, payload []byte, retained bool, now int64) error {
	if topic == "bridge/devices" {
		var list []device
		if err := json.Unmarshal(payload, &list); err != nil {
			return err
		}
		a.discover(list)
		if !a.inventory {
			a.queueStatus("")
		}
		a.inventory = true
		// Retained snapshots and the device directory can arrive in either order.
		for name, body := range a.retained {
			if err := a.ingest(name, body, true, now); err != nil {
				return err
			}
		}
		a.retained = nil
		a.notify()
		return nil
	}
	if !a.inventory && retained && !strings.HasPrefix(topic, "bridge/") {
		if a.retained == nil {
			a.retained = map[string][]byte{}
		}
		if len(a.retained) < 512 && len(payload) <= 16384 {
			a.retained[topic] = append([]byte(nil), payload...)
		}
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal(payload, &data); err != nil {
		if string(payload) != "online" && string(payload) != "offline" {
			return nil
		}
		data = map[string]any{"state": string(payload)}
	}
	if topic == "bridge/state" {
		if !a.bridge && data["state"] == "online" {
			a.queueStatus("")
		}
		a.bridge = data["state"] == "online"
		a.audit(now, "", "Zigbee2MQTT", fmt.Sprint(data["state"]), a.bridge)
		if !a.bridge {
			for _, c := range a.cards {
				c.tempLive = 0
				a.gap(c, now)
			}
		}
		a.notify()
		return nil
	}
	// Only explicit Z2M availability transitions change connectivity. Cached
	// attributes and unrelated device updates can arrive while offline.
	if strings.HasSuffix(topic, "/availability") && data["state"] != "online" && data["state"] != "offline" {
		return nil
	}
	a.observe(topic, data, now, retained)
	for _, c := range a.cards {
		if topic == c.sensor+"/availability" || topic == c.control+"/availability" {
			down := data["state"] == "offline"
			if !down && (topic == c.sensor+"/availability" && c.offline || topic == c.control+"/availability" && c.controlOffline) {
				a.queueStatus(strings.TrimSuffix(topic, "/availability"))
			}
			if topic == c.sensor+"/availability" {
				c.offline = down
				if down {
					c.tempLive = 0
					c.HumidityAt = 0
				}
			}
			if topic == c.control+"/availability" {
				c.controlOffline = down
				if down {
					a.gap(c, now)
				}
			}
			a.notify()
			continue
		}
		if topic == "" || topic != c.sensor && topic != c.control {
			continue
		}
		next := *c
		tx, err := a.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		put := func(key, suffix string, dest **float64) {
			if v, ok := data[key].(float64); ok && err == nil {
				*dest = &v
				if !retained {
					_, err = tx.Exec("INSERT INTO samples VALUES(?,?,?)", c.ID+suffix, now, v)
				}
			}
		}
		if topic == c.sensor {
			if retained {
				next.Updated = 0
			}
			if v, exists := data[c.Temperature]; exists {
				if _, ok := v.(float64); !ok || retained {
					next.Value = nil
					next.tempLive = 0
					next.Updated = 0
				}
			}
			if v, ok := data[c.Temperature].(float64); ok && (v < -80 || v > 150) {
				delete(data, c.Temperature)
				next.tempLive = 0
				next.Updated = 0
				next.Value = nil
			}
			put(c.Temperature, "", &next.Value)
			if raw, exists := data["humidity"]; exists {
				next.HumidityAt = 0
				next.Humidity = nil
				if h, ok := raw.(float64); ok && h >= 0 && h <= 100 {
					put("humidity", ":humidity", &next.Humidity)
					if !retained {
						next.HumidityAt = now
					}
				}
			}
			if _, ok := data[c.Temperature].(float64); ok && !retained {
				next.Updated = now
				next.tempLive = now
			}
		}
		if topic == c.control && !(retained && c.controlOffline) {
			if next.thermo.compatible {
				next.thermo.observe(data, retained, now)
			}
			live := func(key, suffix string, value **float64, stamp *int64) {
				if key == "" {
					return
				}
				if _, ok := data[key]; !ok {
					return
				}
				*stamp = 0
				*value = nil
				put(key, suffix, value)
				if !retained && *value != nil {
					*stamp = now
				}
			}
			live(c.Setpoint, ":target", &next.Target, &next.targetAt)
			live(calibrationKey, ":calibration", &next.calibration, &next.calibrationAt)
			if _, ok := data[c.Power]; ok {
				b := boolean(data[c.Power], c.On, c.Off)
				if b == nil || !*b {
					next.Watts = nil
					next.WattTime = 0
					next.wattsChanged = 0
					next.Active = nil
					next.ActiveAt = 0
				}
				if retained || b == nil {
					next.powerTime = 0
					next.switched = 0
				} else {
					if c.Enabled == nil || *c.Enabled != *b || !c.fresh(c.powerTime, now) {
						next.switched = now
						// A repeated ON can arrive long after the previous power report.
						// Keep the display value, but require a new measurement for rules.
						if c.Enabled == nil || *c.Enabled != *b {
							next.Watts = nil
						}
						next.WattTime = 0
						next.wattsChanged = 0
					}
					next.powerTime = now
					if err == nil {
						v := 0
						if *b {
							v = 1
						}
						err = recordActivity(tx, c.ID+":relay", now, v)
						if err == nil && c.Setpoint != "" {
							_, err = tx.Exec("INSERT INTO samples VALUES(?,?,?)", c.ID+":mode", now, v)
						}
					}
				}
				next.Enabled = b
			}
			field := c.WattProperty
			if field == "" {
				field = "power"
			}
			if raw, exists := data[field]; exists {
				watts, ok := raw.(float64)
				if !ok || watts < 0 || retained {
					next.Watts = nil
					next.WattTime = 0
					next.wattsChanged = 0
					// A retained snapshot can inform the dashboard, never a rule or history.
					if retained && ok && watts >= 0 {
						next.Watts = &watts
					}
				} else {
					if next.Watts == nil || *next.Watts != watts || !next.fresh(next.WattTime, now) {
						next.wattsChanged = now
					}
					put(field, ":power_w", &next.Watts)
					next.WattTime = now
				}
			}
			active := boolean(data[c.Running], c.Heating, c.Idle)
			if c.Running == "" {
				active = boolean(data[c.Power], c.On, c.Off)
			} else if _, reported := data[c.Power]; reported && next.Enabled != nil && !*next.Enabled {
				// Switching off ends the cycle even without a separate idle report.
				active = next.Enabled
			}
			if _, reported := data[c.Running]; reported && c.Running != "" && (active == nil || retained) {
				next.Active = active
				next.ActiveAt = 0
			}
			if active != nil {
				next.Active = active
				if !retained {
					next.ActiveAt = now
				}
				if err == nil && !retained {
					v := 0
					if *active {
						v = 1
					}
					err = recordActivity(tx, c.ID, now, v)
				}
			}
		}
		if err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if !retained && c.Enabled != nil && next.Enabled != nil && *c.Enabled != *next.Enabled && a.pending[c.ID] == nil {
			a.audit(now, c.ID, "Внешнее", relayState(*next.Enabled), true)
		}
		*c = next
		if ack := a.pending[c.ID]; ack != nil && !retained && topic == c.control {
			if _, ok := data[c.thermo.key()]; ok && c.thermo.program != nil {
				select {
				case ack <- fmt.Sprint(*c.thermo.program):
				default:
				}
			}
			for _, k := range []string{c.Power, c.Setpoint, calibrationKey, "schedule_mode", "preset"} {
				if v, ok := data[k]; ok {
					select {
					case ack <- fmt.Sprint(k, "=", v):
					default:
					}
				}
			}
		}
		a.notify()
	}
	return nil
}

func (a *app) startMQTT() {
	opts := mqtt.NewClientOptions().AddBroker(env("MQTT_URL", "tcp://broker:1883")).SetClientID(env("MQTT_CLIENT_ID", "lightha")).SetUsername(os.Getenv("MQTT_USER")).SetPassword(secret("MQTT_PASSWORD")).SetAutoReconnect(true).SetConnectRetry(true).SetMaxReconnectInterval(20 * time.Second)
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) { log.Printf("MQTT disconnected: %v", err); a.disconnect() })
	opts.SetDefaultPublishHandler(func(_ mqtt.Client, msg mqtt.Message) {
		name := strings.TrimPrefix(msg.Topic(), a.prefix+"/")
		if strings.HasSuffix(name, "/set") || strings.HasSuffix(name, "/get") {
			return
		}
		if err := a.receive(name, msg.Payload(), msg.Retained(), time.Now().UnixMilli()); err != nil {
			log.Printf("MQTT %s: %v", name, err)
		}
	})
	opts.SetOnConnectHandler(func(client mqtt.Client) {
		token := client.Subscribe(a.prefix+"/#", 1, nil)
		if !token.WaitTimeout(10*time.Second) || token.Error() != nil {
			log.Fatal("MQTT subscription failed")
		}
		a.mu.Lock()
		a.audit(time.Now().UnixMilli(), "", "Система", "MQTT подключён", true)
		a.connected = true
		a.notify()
		a.mu.Unlock()
		log.Print("MQTT subscribed")
	})
	a.client = mqtt.NewClient(opts)
	a.client.Connect()
}

type Command struct {
	solar       *solarBatch
	auto, guard bool
	maintenance *maintenance
	climate     *climateUpdate
	ID          string
	Power       *bool
	Target      *float64
}

func (c *Card) command(input Command) (string, any) {
	if c.controlOffline || c.control == "" || c.offline {
		return "", nil
	}
	if input.Power != nil && input.Target == nil && c.Enabled != nil && c.CanPower {
		if *input.Power {
			return c.Power, c.On
		}
		return c.Power, c.Off
	}
	if input.Power == nil && input.Target != nil && c.Target != nil && c.CanSet {
		v := *input.Target
		n := (v - c.Min) / c.Step
		if v >= c.Min && v <= c.Max && math.Abs(n-math.Round(n)) < 1e-6 {
			return c.Setpoint, v
		}
	}
	return "", nil
}
