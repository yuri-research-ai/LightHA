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
	"regexp"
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
	cards := make([]Card, len(a.cards))
	for i, c := range a.cards {
		cards[i] = *c
		if c.offline {
			cards[i].Updated = 0
		}
		if c.offline || c.controlOffline {
			cards[i].CanSet = false
			cards[i].CanPower = false
		}
	}
	online := a.connected && a.bridge
	a.mu.Unlock()
	reply(w, map[string]any{"Cards": cards, "Online": online, "Writable": online && a.write, "Demo": a.demo, "Automations": a.rules != nil})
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
	status, msg := a.send(r.Context(), input)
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
	if !a.write {
		return 403, "read only"
	}
	a.mu.Lock()
	var key, topic string
	var value any
	for _, c := range a.cards {
		if c.ID == input.ID {
			key, value = c.command(input)
			topic = a.prefix + "/" + c.control + "/set"
		}
	}
	if key == "" {
		a.mu.Unlock()
		return 422, "unsupported command"
	}
	if !a.connected || !a.bridge || a.pending[input.ID] != nil {
		a.mu.Unlock()
		return 409, "offline or busy"
	}
	ack := make(chan string, 8)
	a.pending[input.ID] = ack
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.pending, input.ID); a.mu.Unlock() }()
	data, _ := json.Marshal(map[string]any{key: value})
	// Do not queue stale heating commands through a reconnect.
	if !a.client.IsConnectionOpen() {
		return 503, "offline"
	}
	tok := a.client.Publish(topic, 0, false, data)
	if !tok.WaitTimeout(3*time.Second) || tok.Error() != nil {
		return 502, "publish failed"
	}
	timeout := time.NewTimer(7 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case result := <-ack:
			if result == fmt.Sprint(key, "=", value) {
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
	root, _ := fs.Sub(assets, "web")
	mux.Handle("GET /", http.FileServerFS(root))
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		protected.ServeHTTP(w, r)
	})
}
func main() {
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
	data, err := os.ReadFile(env("CONFIG", "/config/home.json"))
	if err != nil {
		log.Fatal(err)
	}
	if err = json.Unmarshal(data, &a.config); err != nil || len(a.config) == 0 {
		log.Fatal("invalid configuration: ", err)
	}
	ids := map[string]bool{}
	for _, cfg := range a.config {
		if ids[cfg.ID] || !regexp.MustCompile("^[a-zA-Z0-9_-]+$").MatchString(cfg.ID) || cfg.Sensor == "" || cfg.Name == "" {
			log.Fatal("invalid card ", cfg.ID)
		}
		ids[cfg.ID] = true
		a.cards = append(a.cards, &Card{Config: cfg})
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
	a.startMQTT()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if a.rules != nil {
		done := make(chan struct{})
		go func() { defer close(done); a.rules.run(ctx) }()
		defer func() { cancel(); <-done }()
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
			if err = compact(db, now); err != nil {
				log.Print(err)
			}
		}
	}
}
