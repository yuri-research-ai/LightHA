package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"

	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"
)

//go:embed web/*
var assets embed.FS

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
func reply(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Print(err)
	}
}
func (a *app) state(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	type stateCard struct {
		Card
		SensorOffline, ControlOffline, Cached bool
	}
	cards := make([]stateCard, len(a.cards))
	for i, c := range a.cards {
		cards[i] = stateCard{Card: *c, SensorOffline: c.offline, ControlOffline: c.controlOffline, Cached: c.Value != nil && c.tempLive == 0}
		if c.offline {
			cards[i].Updated = 0
		}
		if c.offline || c.controlOffline {
			cards[i].CanSet = false
			cards[i].CanPower = false
		}
	}
	holds := map[string]override{}
	for k, v := range a.ops.overrides {
		holds[k] = v
	}
	online := a.connected && a.bridge
	a.mu.Unlock()
	reply(w, map[string]any{"Tariff": number("DAY_RATE", 0) > 0 || number("NIGHT_RATE", 0) > 0, "Overrides": holds, "Cards": cards, "Online": online, "Writable": online && a.write, "Demo": a.demo, "Automations": a.rules != nil})
}
func (a *app) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	for {
		a.mu.Lock()
		ch := a.changed
		a.mu.Unlock()
		if _, err := fmt.Fprint(w, "data: update\n\n"); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(25 * time.Second):
		case <-ch:
			time.Sleep(150 * time.Millisecond)
		}
	}
}
func (a *app) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	start, e1 := strconv.ParseInt(q.Get("from"), 10, 64)
	end, e2 := strconv.ParseInt(q.Get("to"), 10, 64)
	id := q.Get("id")
	if e1 != nil || e2 != nil || start <= 0 || end <= start || end-start > int64(3660*24*time.Hour/time.Millisecond) {
		http.Error(w, "invalid range", 400)
		return
	}
	h, err := readHistory(a.db, id, start, end)
	if err != nil {
		log.Print(err)
		http.Error(w, "storage", 500)
		return
	}
	reply(w, h)
}
func (a *app) control(w http.ResponseWriter, r *http.Request) {
	if !a.write || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-LightHA") != "1" {
		http.Error(w, "read only", 403)
		return
	}
	var input Command
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil {
		http.Error(w, "invalid input", 400)
		return
	}
	status, msg := a.issue(r.Context(), input, "Вручную")
	if status != 204 {
		http.Error(w, msg, status)
		return
	}
	if a.rules != nil && input.Power != nil {
		a.rules.manual(input.ID, time.Now())
	}
	w.WriteHeader(204)
}
func (a *app) send(ctx context.Context, input Command) (int, string) {
	if ctx.Err() != nil {
		return 503, "cancelled"
	}
	if !a.write {
		return 403, "read only"
	}
	a.mu.Lock()
	if !input.current(a.cards, time.Now().UnixMilli()) {
		a.mu.Unlock()
		return 409, "Данные мастера изменились или устарели"
	}
	var topic string
	var fields map[string]any
	for _, c := range a.cards {
		if c.ID == input.ID {
			if input.climate != nil && input.climate.followHeating {
				active, known := c.heatingState(time.Now().UnixMilli())
				if !known || active == *input.Power || a.ops.overrides[c.ID].Until > time.Now().UnixMilli() {
					a.mu.Unlock()
					return 409, "Состояние ведомого изменилось или управление приостановлено"
				}
			}
			fields = c.fields(input)
			topic = a.prefix + "/" + c.control + "/set"
		}
	}
	if len(fields) == 0 {
		a.mu.Unlock()
		return 422, "unsupported command"
	}
	if !a.connected || !a.bridge || a.pending[input.ID] != nil {
		a.mu.Unlock()
		return 409, "offline or busy"
	}
	if a.ops.bursts != nil {
		now := time.Now()
		recent := a.ops.bursts[input.ID]
		for len(recent) > 0 && now.Sub(recent[0]) >= 10*time.Second {
			recent = recent[1:]
		}
		if len(recent) >= 12 {
			a.mu.Unlock()
			return 429, "слишком частые команды"
		}
		a.ops.bursts[input.ID] = append(recent, now)

	}
	ack := make(chan string, 8)
	a.pending[input.ID] = ack
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.pending, input.ID); a.mu.Unlock() }()
	data, _ := json.Marshal(fields)
	// Do not queue stale heating commands through a reconnect.
	if !a.client.IsConnectionOpen() {
		return 503, "offline"
	}
	tok := a.client.Publish(topic, 0, false, data)
	if !tok.WaitTimeout(3*time.Second) || tok.Error() != nil {
		return 502, "publish failed"
	}
	if m := input.maintenance; m != nil {
		m.clockSent = true
		if m.program == nil {
			return 204, ""
		}
		a.mu.Lock()
		ready := false
		now := time.Now().UnixMilli()
		for _, c := range a.cards {
			if c.ID == input.ID && c.thermo.bht == m.bht && topic == a.prefix+"/"+c.control+"/set" && c.programReady(now, *m.program) && c.acceptsOffset(m.offset) && a.ops.overrides[c.ID].Until <= now && a.bridge && a.connected {
				ready = true
				// Ignore cached schedule reports received while publishing the clock.
				ack = make(chan string, 8)
				a.pending[input.ID] = ack
				fields = map[string]any{c.thermo.key(): m.program.fields(m.bht)}
				if m.offset != nil {
					fields[calibrationKey] = *m.offset
				}
			}
		}
		a.mu.Unlock()
		if !ready || ctx.Err() != nil || !a.client.IsConnectionOpen() {
			return 409, "Загрузка отменена · проверьте режим и связь"
		}
		data, _ = json.Marshal(fields)
		tok = a.client.Publish(topic, 0, false, data)
		if !tok.WaitTimeout(3*time.Second) || tok.Error() != nil {
			return 502, "publish failed"
		}
	}
	duration := 7 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		duration = time.Until(deadline)
	}
	expected := map[string]bool{}
	if m := input.maintenance; m != nil {
		expected[fmt.Sprint(*m.program)] = true
		if m.offset != nil {
			expected[fmt.Sprint(calibrationKey, "=", *m.offset)] = true
		}
	} else {
		for k, v := range fields {
			expected[fmt.Sprint(k, "=", v)] = true
		}
	}
	timeout := time.NewTimer(duration)
	defer timeout.Stop()
	for {
		select {
		case result := <-ack:
			delete(expected, result)
			if len(expected) == 0 {
				return 204, ""
			}
		case <-timeout.C:
			return 504, "no confirmation"
		case <-ctx.Done():
			return 503, "cancelled"
		}
	}
}
func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if a.db.Ping() != nil {
			http.Error(w, "database", 503)
			return
		}
		fmt.Fprint(w, "ok")
	})
	mux.HandleFunc("GET /api/state", a.state)
	mux.HandleFunc("GET /api/history", a.history)
	mux.HandleFunc("GET /api/events", a.stream)
	mux.HandleFunc("POST /api/control", a.control)
	if a.rules != nil {
		a.rules.routes(mux)
	}
	a.extraRoutes(mux)
	root, _ := fs.Sub(assets, "web")
	mux.Handle("GET /", http.FileServerFS(root))
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		if r.URL.Path == "/health" || a.access(w, r) {
			protected.ServeHTTP(w, r)
		}
	})
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "check" {
		if err := validateFiles(); err != nil {
			log.Fatal(err)
		}
		fmt.Println("OK")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "devices" {
		inspectDevices()
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "health" {
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://127.0.0.1:8080/health")
		if err != nil || resp.StatusCode != 200 {
			os.Exit(1)
		}
		return
	}
	dbPath := env("DB_PATH", "/data/lightha.db")
	db, err := openStore(dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	a := &app{db: db, prefix: strings.Trim(env("MQTT_BASE", "zigbee2mqtt"), "/"), demo: os.Getenv("DEMO") == "1", write: os.Getenv("ALLOW_CONTROL") == "1", changed: make(chan struct{}), pending: map[string]chan string{}}
	if err = a.setup(dbPath); err != nil {
		log.Fatal(err)
	}
	if err = a.readCards(); err != nil {
		log.Fatal(err)
	}
	if a.demo {
		if len(a.cards) != 9 || env("MQTT_URL", "tcp://broker:1883") != "tcp://broker:1883" {
			log.Fatal("demo requires isolated broker and demo configuration")
		}
		if err = seed(db, a.cards, time.Now()); err != nil {
			log.Fatal(err)
		}
	}
	if err = compact(db, time.Now()); err != nil {
		log.Fatal(err)
	}
	a.ops.lastCompact = time.Now().UnixMilli()
	if err = restore(db, a.cards); err != nil {
		log.Fatal(err)
	}
	if os.Getenv("AUTOMATIONS") == "1" {
		if err = attachJournal(db, filepath.Join(filepath.Dir(dbPath), "automation-journal.db")); err != nil {
			log.Fatal(err)
		}
		a.rules, err = newEngine(a, env("AUTOMATIONS_DIR", "/config/automations"), env("HOME_TZ", "UTC"), os.Getenv("AUTOMATION_DRY_RUN") != "0" || !a.write)
		if err != nil {
			log.Fatal(err)
		}
	}
	a.audit(time.Now().UnixMilli(), "", "Система", "Запуск LightHA", true)
	a.startMQTT()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if a.rules != nil {
		done := make(chan struct{})
		go func() { defer close(done); a.rules.run(ctx) }()
		defer func() { cancel(); <-done }()
	}
	go a.refreshDevices(ctx)
	go a.monitor(ctx)
	if a.write {
		go a.runTimers(ctx)
	}
	srv := http.Server{Addr: ":8080", Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	log.Printf("listening :8080 demo=%v control=%v", a.demo, a.write)
	for {
		select {
		case <-ctx.Done():
			srv.Close()
			a.client.Disconnect(500)
			a.disconnect()
			return
		case now := <-ticker.C:
			if err = compact(db, now); err == nil {
				a.mu.Lock()
				a.ops.lastCompact = now.UnixMilli()
				a.mu.Unlock()
			} else {
				log.Print(err)
			}
		}
	}
}
