package main

import (
	"encoding/json"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"lightha/internal/demo"
	"log"
	"strings"
	"time"
)

const prefix = "zigbee2mqtt/"

type obj = map[string]any
type message struct {
	name string
	data obj
}

var changes = make(chan message, 32)
var relay = true

func catalog() []obj {
	var list []obj
	for i, name := range append(demo.Names, "boiler_switch") {
		model := ""
		props := []obj{{"property": "temperature", "access": 1}}
		if name == "boiler_switch" {
			props = []obj{{"property": "state", "access": 7, "type": "binary"}, {"property": "power", "access": 1, "type": "numeric", "unit": "W"}}
		} else if i >= 3 {
			props = []obj{{"type": "climate", "features": []obj{
				{"property": "local_temperature", "access": 1},
				{"property": "current_heating_setpoint", "access": 7, "value_min": 5, "value_max": 35, "value_step": 0.5},
				{"property": "local_temperature_calibration", "access": 7, "value_min": -10, "value_max": 10, "value_step": 0.1},
				{"property": "system_mode", "access": 7, "values": []string{"off", "heat"}},
				{"property": "running_state", "access": 1},
			}}}
		}
		if i >= 3 && name != "boiler_switch" {
			model = "ZHT-002"
			if name == "bedroom" {
				model = "BHT-002"
				props = append(props, obj{"property": "preset", "access": 3}, obj{"property": "program", "access": 3})
			} else {
				props = append(props, obj{"property": "schedule_mode", "access": 3}, obj{"property": "programming_mode", "access": 3})
			}
		}
		list = append(list, obj{"friendly_name": name, "ieee_address": "demo-" + name, "definition": obj{"exposes": props, "model": model}})
	}
	return list
}
func main() {
	opts := mqtt.NewClientOptions().AddBroker("tcp://broker:1883").SetClientID("lightha-simulator").SetWill(prefix+"bridge/state", `{"state":"offline"}`, 1, true).SetConnectRetry(true)
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		c.Subscribe(prefix+"+/get", 1, func(_ mqtt.Client, m mqtt.Message) {
			if !m.Retained() {
				changes <- message{name: strings.Split(m.Topic(), "/")[1]}
			}
		})
		c.Subscribe(prefix+"+/set", 1, func(_ mqtt.Client, m mqtt.Message) {
			var data obj
			if !m.Retained() && json.Unmarshal(m.Payload(), &data) == nil {
				changes <- message{strings.Split(m.Topic(), "/")[1], data}
			}
		})
		changes <- message{}
	})
	c := mqtt.NewClient(opts)
	c.Connect()
	send := func(topic string, data any) {
		b, _ := json.Marshal(data)
		c.Publish(prefix+topic, 1, true, b)
	}
	programs := map[string]any{}
	calibration := map[string]float64{"living2": 1.5}
	ticker := time.NewTicker(15 * time.Second)
	for {
		var msg message
		select {
		case msg = <-changes:
			if msg.name == "" {
				send("bridge/devices", catalog())
				send("bridge/state", obj{"state": "online"})
			}
		case <-ticker.C:
		}
		if !c.IsConnectionOpen() {
			continue
		}
		if msg.name == "" || msg.name == "boiler_switch" {
			if state, ok := msg.data["state"].(string); ok {
				relay = state == "ON"
			}
			watts := 0
			v, _ := demo.Reading(0, time.Now())
			if relay && v < 55 {
				watts = 2000
			}
			send("boiler_switch", obj{"power": watts, "state": map[bool]string{true: "ON", false: "OFF"}[relay]})
		}
		for i, name := range demo.Names {
			if msg.name != "" && name != msg.name {
				continue
			}
			if v, ok := msg.data["current_heating_setpoint"].(float64); ok {
				demo.Targets[i] = v
			}
			if offset, ok := msg.data["local_temperature_calibration"].(float64); ok {
				calibration[name] = offset
			}
			if mode, ok := msg.data["system_mode"].(string); ok {
				demo.Enabled[i] = mode == "heat"
			}
			v, active := demo.Reading(i, time.Now())
			data := obj{"temperature": v}
			if i == 1 || i == 2 {
				data["humidity"] = []int{0, 51, 84}[i]
			}
			if i >= 3 {
				data = obj{"local_temperature_calibration": calibration[name], "local_temperature": v, "current_heating_setpoint": demo.Targets[i], "system_mode": map[bool]string{true: "heat", false: "off"}[demo.Enabled[i]], "running_state": map[bool]string{true: "heat", false: "idle"}[active]}
			}
			if i >= 3 {
				key := "programming_mode"
				if name == "bedroom" {
					data["preset"] = "program"
					key = "program"
				} else {
					data["schedule_mode"] = "auto"
				}
				if value, ok := msg.data[key]; ok {
					programs[name] = value
				}
				if value, ok := programs[name]; ok {
					data[key] = value
				}
				if cmd, ok := msg.data["command"].(map[string]any); ok && cmd["command"] == "dataQuery" {
					log.Print("status query ", name)
				}
				if cmd, ok := msg.data["command"].(map[string]any); ok && cmd["command"] == "mcuSyncTime" {
					log.Print("clock sync ", name)
				}
			}
			send(name, data)
		}
		if msg.name != "" {
			log.Print("processed ", msg.name)
		}
	}
}
