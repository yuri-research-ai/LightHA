package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Read just the retained directory; never publish or open the application DB.
func inspectDevices() {
	prefix := strings.Trim(env("MQTT_BASE", "zigbee2mqtt"), "/")
	opts := mqtt.NewClientOptions().AddBroker(env("MQTT_URL", "tcp://broker:1883")).SetClientID(fmt.Sprintf("lha-scan-%d", time.Now().Unix())).SetUsername(os.Getenv("MQTT_USER")).SetPassword(os.Getenv("MQTT_PASSWORD")).SetAutoReconnect(false)
	c := mqtt.NewClient(opts)
	token := c.Connect()
	if !token.WaitTimeout(10*time.Second) || token.Error() != nil {
		log.Fatal("MQTT connection failed")
	}
	defer c.Disconnect(100)
	incoming := make(chan []byte, 1)
	token = c.Subscribe(prefix+"/bridge/devices", 1, func(_ mqtt.Client, m mqtt.Message) {
		select {
		case incoming <- m.Payload():
		default:
		}
	})
	if !token.WaitTimeout(10*time.Second) || token.Error() != nil {
		log.Fatal("MQTT subscription failed")
	}
	select {
	case msg := <-incoming:
		var list []device
		if err := json.Unmarshal(msg, &list); err != nil {
			log.Fatal(err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(list); err != nil {
			log.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		log.Fatal("no bridge/devices received")
	}
}
