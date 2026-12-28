package demo

import (
	"math"
	"time"
)

var Names = []string{"boiler_temp", "bedroom_air", "outside", "living1", "living2", "living3", "kitchen", "bedroom", "bathroom"}
var Targets = []float64{0, 0, 0, 23, 23.5, 23, 22, 21.5, 25}
var Enabled = []bool{true, false, false, true, true, false, true, false, true}

func Reading(i int, t time.Time) (float64, bool) {
	h := float64(t.Unix()%86400) / 3600
	base := []float64{54, 21.8, -6.2, 23.4, 22.9, 23.1, 22.6, 22.2, 24.7}[i]
	scale := []float64{5, .7, 3, .6, .6, .6, .6, .6, .6}[i]
	v := base + scale*(math.Sin(h*math.Pi/12+float64(i))+.35*math.Sin(h*math.Pi/2)+.09*math.Cos(h*math.Pi*2))
	v = math.Round(v*10) / 10
	return v, Enabled[i] && v < Targets[i]
}
