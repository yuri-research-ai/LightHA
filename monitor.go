package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func (a *app) timers(ctx context.Context, now time.Time) {
	a.ops.tasks.Lock()
	defer a.ops.tasks.Unlock()
	a.mu.Lock()
	due := map[string]override{}
	for id, v := range a.ops.overrides {
		if v.Stop > 0 && v.Stop <= now.UnixMilli() && now.Sub(a.ops.timerTried[id]) >= time.Minute {
			a.ops.timerTried[id] = now
			due[id] = v
		}
	}
	a.mu.Unlock()
	for id, v := range due {
		off := false
		if code, _ := a.issue(ctx, Command{ID: id, Power: &off}, "Таймер"); code == 204 {
			v.Stop = 0
			if err := a.setOverride(id, v); err != nil {
				log.Print(err)
			}
		}
	}
}
func verify(path string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity_check %s", result)
	}
	return nil
}
func (a *app) backup(now time.Time) error {
	dir := filepath.Join(filepath.Dir(a.ops.path), "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dst := filepath.Join(dir, now.Format(time.DateOnly))
	if _, err := os.Stat(filepath.Join(dst, "complete")); err == nil {
		return nil
	}
	stage, err := os.MkdirTemp(dir, ".snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	files := map[string]string{"main": filepath.Base(a.ops.path)}
	if a.rules != nil {
		a.rules.mu.Lock()
		defer a.rules.mu.Unlock()
		files["journal"] = "automation-journal.db"
	}
	for alias, name := range files {
		path := filepath.Join(stage, name)
		if _, err = a.db.Exec("VACUUM "+alias+" INTO ?", path); err != nil {
			return err
		}
		if err = verify(path); err != nil {
			return err
		}
	}
	if err = os.WriteFile(filepath.Join(stage, "complete"), []byte(now.String()), 0600); err != nil {
		return err
	}
	if err = os.Rename(stage, dst); err != nil {
		return err
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, f := range list {
		if !f.IsDir() {
			continue
		}
		day, err := time.ParseInLocation(time.DateOnly, f.Name(), now.Location())
		if err != nil || !day.Before(now.AddDate(0, 0, -7)) {
			continue
		}
		path := filepath.Join(dir, f.Name())
		if _, err = os.Stat(filepath.Join(path, "complete")); err != nil {
			continue
		}
		for _, name := range []string{filepath.Base(a.ops.path), "automation-journal.db", "complete"} {
			os.Remove(filepath.Join(path, name))
		}
		os.Remove(path)
	}
	return nil
}
func (a *app) healthChecks(now time.Time) {
	var state string
	err := a.db.QueryRow("PRAGMA main.quick_check").Scan(&state)
	if err == nil && state == "ok" && a.rules != nil {
		err = a.db.QueryRow("PRAGMA journal.quick_check").Scan(&state)
	}
	if err != nil {
		state = err.Error()
	}
	var backup string
	if os.Getenv("AUTO_BACKUP") == "1" {
		if err := a.backup(now); err != nil {
			backup = "Ошибка · " + err.Error()
		} else {
			backup = now.Format(time.DateOnly)
		}
	}
	a.mu.Lock()
	a.ops.integrity = state
	a.ops.backup = backup
	a.mu.Unlock()
}
func (a *app) alarms(now time.Time) map[string]string {
	issues := map[string]string{}
	a.mu.Lock()
	if !a.bridge || !a.connected {
		issues["mqtt"] = "Нет связи с MQTT или Zigbee2MQTT"
	}
	if a.ops.issue != "" {
		issues["config"] = a.ops.issue
	}
	if strings.HasPrefix(a.ops.backup, "Ошибка") {
		issues["backup"] = a.ops.backup
	}
	if a.ops.integrity != "" && a.ops.integrity != "ok" {
		issues["sqlite"] = a.ops.integrity
	}
	for id, p := range a.ops.reports {
		if p.Battery != nil && *p.Battery <= 15 {
			issues["battery:"+id] = "Низкий заряд · " + id
		}
		if p.Available != nil && !*p.Available {
			issues["offline:"+id] = "Недоступно · " + id
		}
	}
	cards := []Card{}
	for _, c := range a.cards {
		cards = append(cards, *c)
		if !c.fresh(c.tempLive, now.UnixMilli()) || c.offline {
			issues["stale:"+c.ID] = c.Name + " · нет свежих данных"
		}
		if c.Value != nil && (c.AlertMin != nil && *c.Value < *c.AlertMin || c.AlertMax != nil && *c.Value > *c.AlertMax) {
			issues["temp:"+c.ID] = c.Name + " · температура вне диапазона"
		}
		if v := a.ops.overrides[c.ID]; v.Stop > 0 && v.Stop < now.UnixMilli() {
			issues["timer:"+c.ID] = c.Name + " · не подтверждено отключение по таймеру"
		}
	}
	a.mu.Unlock()
	for _, c := range cards {
		if c.Value == nil {
			continue
		}
		var n int
		if a.db.QueryRow("SELECT count(*) FROM events WHERE id=? AND t>?", c.ID, now.Add(-time.Minute*5).UnixMilli()).Scan(&n) == nil && n > 8 {
			issues["switch:"+c.ID] = c.Name + " · частые переключения"
		}
		var t int64
		if a.db.QueryRow("SELECT max(t) FROM samples WHERE id=? AND v<>? AND t>?", c.ID, *c.Value, now.Add(-25*time.Hour).UnixMilli()).Scan(&t) != nil {
			if a.db.QueryRow("SELECT count(*) FROM samples WHERE id=? AND t BETWEEN ? AND ?", c.ID, now.Add(-25*time.Hour).UnixMilli(), now.Add(-24*time.Hour).UnixMilli()).Scan(&n) == nil && n > 0 {
				issues["stuck:"+c.ID] = c.Name + " · показание не менялось сутки"
			}
		}
		if c.Icon == "boiler" && c.Enabled != nil && *c.Enabled && c.switched > 0 {
			if now.UnixMilli()-c.switched > int64(number("MAX_HEAT_MIN", 240)*60000) {
				issues["long:"+c.ID] = c.Name + " · долгий нагрев"
			}
			if now.UnixMilli()-c.switched >= 1800000 {
				var v float64
				if a.db.QueryRow("SELECT v FROM samples WHERE id=? AND t>=? ORDER BY t LIMIT 1", c.ID, now.Add(-time.Minute*30).UnixMilli()).Scan(&v) == nil && *c.Value <= v {
					issues["flat:"+c.ID] = c.Name + " · температура не растёт"
				}
			}
		}
	}
	if a.rules != nil {
		e := a.rules
		e.mu.Lock()
		for id, r := range e.rules {
			if r.problem != "" {
				issues["rule:"+id] = id + " · ошибка конфигурации"
			}
			if r.Enabled && r.cfg.Type == "heat_by_time" && !e.dry && !r.cfg.DryRun && now.Format("15:04") == r.cfg.Ready && r.cfg.active(now) {
				for _, c := range cards {
					target := r.cfg.Target
					if r.TargetUntil > now.UnixMilli() {
						target = r.Temporary
					}
					if c.ID == r.cfg.Sensor && c.Value != nil && *c.Value < target && r.Pause <= now.UnixMilli() {
						issues["ready:"+id] = r.cfg.Name + " · цель не достигнута"
					}
				}
			}
		}
		e.mu.Unlock()
	}
	var stat syscall.Statfs_t
	if syscall.Statfs(filepath.Dir(a.ops.path), &stat) == nil && uint64(stat.Bavail)*uint64(stat.Bsize) < 256<<20 {
		issues["disk"] = "Осталось менее 256 МиБ"
	}
	var count int
	if a.db.QueryRow("SELECT count(*) FROM audit WHERE at>? AND ok=0 AND source NOT IN ('Доступность','Система','Zigbee2MQTT')", now.Add(-5*time.Minute).UnixMilli()).Scan(&count) == nil && count > 0 {
		issues["command"] = "Ошибки команд за последние 5 минут"
	}
	return issues
}
func telegram(ctx context.Context, token, text string) {
	if os.Getenv("TELEGRAM_ENABLED") != "1" || os.Getenv("DEMO") == "1" {
		return
	}

	chat := os.Getenv("TELEGRAM_CHAT")
	if token == "" || chat == "" {
		return
	}
	body := url.Values{"chat_id": {chat}, "text": {text}}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+token+"/sendMessage", strings.NewReader(body.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		log.Print("Telegram unavailable")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		log.Print("Telegram ", res.StatusCode)
	}
}
func (a *app) runTimers(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			a.timers(ctx, t)
		}
	}
}
func (a *app) monitor(ctx context.Context) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	last := time.Now()
	day, summary := "", ""
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-timer.C:
			now := t.In(a.ops.loc)

			if now.Unix()/60 == last.Unix()/60 {
				continue
			}
			if day != now.Format(time.DateOnly) {
				a.healthChecks(now)
				day = now.Format(time.DateOnly)
			}
			err := a.readCards()
			a.mu.Lock()
			a.ops.issue = ""
			if err != nil {
				a.ops.issue = err.Error()
			}
			a.mu.Unlock()
			issues := a.alarms(now)
			if diff := now.Unix() - last.Unix(); diff < 0 || diff > 125 {
				issues["clock"] = "Проверьте системное время или задержку приложения"
			}
			last = now
			a.mu.Lock()
			prev := a.ops.alarms
			a.ops.alarms = issues
			a.mu.Unlock()
			var lines []string
			for k, msg := range issues {
				if prev[k] != msg {
					lines = append(lines, msg)
				}
			}
			for k, msg := range prev {
				if issues[k] == "" {
					lines = append(lines, "Снято · "+msg)
				}
			}
			if now.Format("15:04") == os.Getenv("SUMMARY_AT") && summary != day {
				summary = day
				lines = append(lines, fmt.Sprintf("LightHA · проблем %d", len(issues)))
			}
			if len(lines) > 0 {
				telegram(ctx, a.ops.token, strings.Join(lines, "\n"))
			}
		}
	}
}
