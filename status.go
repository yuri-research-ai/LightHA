package main

import (
	"context"
	"encoding/json"
	"log"
	"time"
)

// Queue one read per physical device. Retained inventory, availability and
// bridge state may arrive in any order. Resolve capabilities at dispatch.
func (a *app) queueStatus(name string) {
	if a.statusQueue == nil {
		a.statusQueue = map[string]bool{}
	}
	for _, c := range a.cards {
		for _, id := range []string{c.sensor, c.control} {
			if id != "" && (name == "" || id == name) {
				a.statusQueue[id] = true
			}
		}
	}
}

func (a *app) statusRequest(name string) (string, []byte) {
	keys := map[string]bool{}
	for _, c := range a.cards {
		if name == c.sensor && !c.offline {
			keys[c.Temperature] = true
			keys["humidity"] = true
		}
		if name == c.control && !c.controlOffline {
			// MOES does not expose /get for running_state. Ask the Tuya MCU for
			// a report without writing any settings, only on command-enabled hosts.
			if c.thermo.compatible && a.write {
				return a.prefix + "/" + name + "/set", []byte(`{"command":{"cluster":"manuSpecificTuya","command":"dataQuery","payload":{}}}`)
			}
			for _, k := range []string{c.Power, c.Setpoint, c.Running, calibrationKey, c.WattProperty} {
				keys[k] = true
			}
			if c.WattProperty == "" {
				keys["power"] = true
			}
		}
	}
	fields := map[string]string{}
	for _, d := range a.ops.devices {
		if d.Name != name {
			continue
		}
		add := func(f feature) {
			if f.Property != "" && keys[f.Property] && f.Access&4 != 0 {
				fields[f.Property] = ""
			}
		}
		for _, f := range d.Definition.Exposes {
			add(f)
			for _, child := range f.Features {
				add(child)
			}
		}
		break
	}
	if len(fields) == 0 {
		return "", nil
	}
	payload, _ := json.Marshal(fields)
	return a.prefix + "/" + name + "/get", payload
}

func (a *app) nextStatus() (string, []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.write || !a.inventory || !a.connected || !a.bridge {
		return "", nil
	}
	for name := range a.statusQueue {
		delete(a.statusQueue, name)
		if topic, data := a.statusRequest(name); topic != "" {
			return topic, data
		}
	}
	return "", nil
}

func (a *app) refreshDevices(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			topic, data := a.nextStatus()
			if topic == "" || !a.client.IsConnectionOpen() {
				continue
			}
			token := a.client.Publish(topic, 0, false, data)
			if !token.WaitTimeout(3*time.Second) || token.Error() != nil {
				log.Print("MQTT status request failed")
			}
		}
	}
}
