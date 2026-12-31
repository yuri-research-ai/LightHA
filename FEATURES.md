# LightHA home controls and operations

## Installation and validation

LightHA builds into a single `FROM scratch` image. The home Compose setup mounts the entire `./config` directory read-only at `/config` so the app sees atomic replacements of JSON and YAML files. Keep only LightHA configuration there. Mount secrets separately. Back up the volume and configuration before upgrading.

```sh
docker compose build app
docker compose run --rm --no-deps app check
docker compose up -d --wait
```

`check` validates JSON, YAML and the time zone without connecting to MQTT, sending commands or opening the live database. Create `config/automations` when enabling automations. Use the [YAML schema](examples/automation.schema.json) for editor hints. The Go validator also checks references, fields and limits.

## Overview

Keep the main card array in `config/home.json`. Additional arrays can go in `config/rooms/*.json`. IDs must be unique across all files. This kitchen thermostat card illustrates optional settings.

```json
{"ID":"kitchen","Name":"Kitchen","Sensor":"kitchen","Icon":"cup","Room":"Kitchen","Order":4,"FreshMinutes":45,"RatedWatts":900,"AlertMin":14,"AlertMax":28}
```

- `Room` adds a room filter. Lower `Order` values come first. Ties preserve file order.
- `FreshMinutes` sets the maximum reading age and defaults to 30 minutes. `AlertMin` and `AlertMax` set alert thresholds. `RatedWatts` estimates consumption when power readings are missing.
- LightHA checks configuration every minute. It rejects an invalid card set as a whole and keeps the last working set in memory until restart. Remove rule references before deleting a card. Each rule’s YAML is validated independently and its last valid version is stored in SQLite.
- Card charts cover 24 hours. An arrow shows the hourly change when a reading near the comparison time is available. Select a card to open its chart. **Heating** uses the thermostat’s `running_state`. Green indicates power.
- Use **◐** to change the theme. Open **Wall mode** from **System** and select **Overview** to return. Use HTTPS or localhost to install LightHA from the browser menu. When offline, the PWA shows a reconnect page. It never caches device data or commands.

## Charts

**Layers** adds dashed setpoints and previous-period comparisons, separate power and humidity plots below the main chart, and command and connection markers. Select a marker to inspect the event. To compare two readings, move the cursor to the first point, select **Compare**, then repeat at the second point. Double-click to reset zoom.

The browser remembers selected sensors, saved sets and theme. CSV exports cover only the visible interval and selected temperatures. CSV timestamps use UTC. Charts and calendar controls use browser time. Automations and tariffs use `HOME_TZ`.

## Boiler and manual control

**Heat now** switches on the relay. The boiler’s built-in thermostat keeps its own cut-off temperature. LightHA uses its target to calculate when to start heating.

The 30-, 60- and 90-minute buttons save the shutoff deadline to SQLite before switching on. Timers require `ALLOW_CONTROL=1` and operate independently of automation dry runs. After a normal restart, an overdue timer attempts to switch off the relay and retries after a minute if confirmation is missing. **Shutoff cannot be guaranteed until connectivity returns.** Cancel the timer before remapping a device.

A device pause blocks regular automation commands for a chosen duration, until the next schedule, until tomorrow or until cancelled. Direct commands and explicit protective shutoffs remain available. Clear the pause and timer from the device menu. Cancelling a timer leaves the relay in its current state. Manually switching power through LightHA cancels today’s pending heating plan. LightHA logs external state changes without attributing them to a particular person or system.

## Rules

This state rule illustrates optional scheduling, limits and grouped actions.

```yaml
name: Temperature and humidity check
type: state
dry_run: true
check_interval: 5m
days: [1, 2, 3, 4, 5]
windows:
  - {start: "07:00", end: "10:00"}
  - {start: "18:00", end: "23:00"}
priority: 10
daily_limit: 2
cooldown: 30m
timeout: 7s
retries: 0
any: false
conditions:
  - {sensor: outside, metric: temperature, below: 5, hysteresis: 1}
  - {sensor: air, metric: humidity, below: 60}
action: {device: kitchen, power: true}
additional:
  - {device: living1, power: true}
```

- Days run from 1 (Monday) to 7 (Sunday). Windows include the start and exclude the end. Use separate rules across midnight. Missed `schedule` events expire at the end of their minute. `heat_by_time` calculates within the active window before `ready_at`.
- All conditions must match by default. Set `any: true` to accept any condition in the list. Hysteresis raises the reset threshold for a `state` rule. With `below: 5` and `hysteresis: 1`, returning to 6 resets the condition.
- Set `protective: true` explicitly for a single switch-off action. It takes precedence over regular rules and bypasses a manual device pause. Pausing or disabling the rule itself still stops it.
- Within one evaluation cycle, protective rules run first, followed by higher `priority` and then filename order. The UI flags opposing scheduled actions at the same time. Grouped commands run in order. An error stops the sequence and leaves completed actions in place.
- `cooldown` and `daily_limit` count attempted runs, including simulations. Up to two retries are available for publication failures or loss of connectivity. A missing confirmation alone does not trigger a retry.
- **Preview · YAML** shows the effective configuration and a decision based on current readings. For `schedule`, it simulates the scheduled time. Preview leaves the journal and devices unchanged. Journal filters apply to loaded pages. Select an entry’s timestamp to open the surrounding chart interval. Pause or skip a run from the rule card. Skip applies to the next command request.
- Historical replay evaluates the current configuration against recorded states for complete days. The default is seven days. `GET /api/replay?id=boiler-check.yaml&days=30` supports up to 90 days and 650,000 steps. Schedules use one-minute steps. State rules use `check_interval`. Replay excludes command effects, external control, rule conflicts and network failures. Relay state from before the upgrade is available only for devices with recorded relay transitions.

## Heating model and energy

For `heat_by_time`, `learn: true` uses the median heating rate from the last 20 eligible cycles within 30 days. It needs at least three completed cycles with a rise of at least 3 °C and no substantial temperature drops or long gaps. Otherwise LightHA uses `minutes_per_degree` from YAML.

Each 10 °C band gets its own median if it has at least three eligible cycles with a rise of at least 2 °C. LightHA adds the durations across bands. The boiler menu estimates the risk of missing the target by comparing the chosen rate with the model at historical calculation-time temperatures. Changes in water use and temperature after a schedule change remain uncertain.

**Energy** integrates power over time, holding each reading until the next one for up to 30 minutes. Coverage shows how much of the interval has observations. With no power readings in the interval, LightHA uses `RatedWatts` and active duration. If both sources are missing, the card flags the missing power rating. Temperature rises below 2 °C count as short reheats. Totals for partial periods are estimates. Select a custom interval of up to 93 days on the chart.

Set `DAY_RATE` and `NIGHT_RATE` in roubles per kWh. Set `NIGHT_START` and `NIGHT_END` in whole hours, defaulting to 23 and 7. The day rate applies when `NIGHT_RATE` is absent. Aggregation limits precision for data older than three months.

## Diagnostics

**Devices** uses the Zigbee2MQTT inventory. Battery and LQI values are stored when they change. The UI shows recent scalar MQTT fields, properties, statistics and availability.

**System** shows database and WAL sizes, free space, Go memory, counters and up to 1,000 recent events. The command log covers three months. Set `BUILD_VERSION` and `BUILD_COMMIT` to identify a build. Images without metadata use `dev`. Diagnostic exports omit MQTT packets and connection credentials but include device names and IDs.

## Backups and recovery

`AUTO_BACKUP=1` takes a daily snapshot of both open databases in `/data/backups/YYYY-MM-DD` and retains seven days. Snapshots pass `integrity_check` before receiving a `complete` marker. Live databases run `quick_check` daily. Snapshots share the data volume. Keep independent copies elsewhere, including configuration files.

To restore a backup, stop the app and preserve the original volume. Copy the files from a verified snapshot into a clean volume accessible to UID 10001. Restore the matching configuration and test startup with `ALLOW_CONTROL=0`. Check pending timers before allowing commands.

## Access and secrets

Authentication is off by default. `WEB_PASSWORD_FILE` enables HTTP Basic authentication with username `home`. Use HTTPS for access beyond the trusted network. `CONTROL_CIDRS` restricts POST requests to a comma-separated list of networks. LightHA uses the direct peer address, which may be the proxy address. It ignores `X-Forwarded-For`. `Origin` and `X-LightHA` checks still apply. The limit is 12 command attempts per device in 10 seconds. Restrict MQTT access to reading the Zigbee2MQTT tree and publishing to the required device topics. See [availability and refresh](README.md#availability-and-refresh) for state queries.

Mount secrets with a separate local Compose file. This example supplies the broker password.

```yaml
services:
  app:
    secrets: [mqtt_password]
    environment:
      MQTT_PASSWORD_FILE: /run/secrets/mqtt_password
secrets:
  mqtt_password:
    file: ./private/mqtt_password
```

Use the same pattern for `WEB_PASSWORD_FILE` and `TELEGRAM_TOKEN_FILE`.

## Notifications

Telegram also requires `TELEGRAM_ENABLED=1` and `TELEGRAM_CHAT`. Delivery is disabled by default and the demo sends no messages. Enabling delivery shares device names and incident descriptions with the selected chat.

Set `SUMMARY_AT` in HH:MM format for the summary time. `MAX_HEAT_MIN` sets the prolonged heating threshold and defaults to 240 minutes. A check runs every minute for faults, recovery, low batteries, temperature thresholds and connectivity. Unchanged warnings are suppressed until restart. Delivery depends on LightHA and internet connectivity.
