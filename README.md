# LightHA

LightHA is a local dashboard for Zigbee2MQTT. It can share a broker with Home Assistant. The Go service stores readings in SQLite and embeds the responsive web UI with `go:embed`. The browser uses plain JavaScript, CSS, SVG and Server-Sent Events. Docker with Compose is enough to build the app. The final image uses `FROM scratch` and runs a static binary as UID 10001.

[Controls, analytics, alerts and settings](FEATURES.md) · [Roadmap](ROADMAP.md) · [Heating and thermostat setup](CLIMATE.md) · [Requirements](REQUIREMENTS.md)

## Try the demo

```sh
docker compose -f compose.demo.yaml up -d --build --wait
docker compose -f compose.demo.yaml ps
```

Open [LightHA](http://127.0.0.1:18080). The web port binds to loopback. Mosquitto and a simulator for ten devices run on an isolated network with no exposed broker ports. The simulator confirms power and setpoint changes over MQTT. Restarting it restores the initial device settings.

The first run seeds a separate database with four months of synthetic history at ten-minute intervals. The simulator then publishes readings every 15 seconds. The demo database grows at that rate. Use the home profile for long-term operation. Run `docker compose -f compose.demo.yaml down` to stop the demo and keep its volume.

## Dashboard

English is the default. A Russian primary browser locale selects Russian on first use. Choose **EN** or **RU** in the header to override the browser locale. The page reloads and remembers your choice in local storage. Language changes leave your MQTT topics, configuration files and stored data intact.

- Orange highlights active heating. Green indicates power and grey indicates an offline device. Stripes on the timeline mark gaps in observations.
- Select a card to chart one sensor. Toggle individual series in the legend. **All** shows nine temperatures and seven heating tracks with the sample configuration. Select it again to keep just the first series. At least one series stays visible. The browser remembers the selection. Hiding the boiler and outdoor sensor can make small room temperature changes easier to see.
- **Last 24h**, **Last 48h** and **Last week** follow the current time over 24, 48 and 168 hours. **Custom range** and the date button open a local time picker with minute precision. A request can cover up to 3,660 days.
- Hover or tap to compare nearby readings. Zoom around the pointer with the wheel or pinch with two fingers. Drag with the mouse or two fingers to pan while zoomed. **Reset** restores the selected range. Heating durations and log entries reflect the visible interval.

## Connect your home

1. Run `cp -n config/demo.json config/home.json`. Check that the destination is a regular file. Git and the Docker build context exclude the local configuration.
2. Pass `MQTT_URL` to Compose through the local environment or a secret manager. Use `tcp://broker.lan:1883` or `ssl://broker.lan:8883` with a trusted certificate chain. Optional variables include `MQTT_USER`, `MQTT_PASSWORD`, `MQTT_BASE` (usually `zigbee2mqtt`) and `MQTT_CLIENT_ID` (default `lightha`). Give LightHA and Home Assistant distinct client IDs. Inside a container, localhost refers to that container.
3. Start with read access to `zigbee2mqtt/#`. The discovery command reads only `bridge/devices` and exits without publishing or opening the database.

```sh
docker compose build app
docker compose run --rm --no-deps app devices
```

4. Map the real device properties in `config/home.json`. Keep existing series IDs stable when renaming devices. Start in the default read-only mode.

```sh
docker compose up -d --wait
docker compose logs --tail 50 app
curl -fsS http://127.0.0.1:8080/api/state
```

5. Check the nine cards, separate bedroom air and floor readings, both humidity readings and the current and target temperatures of all six thermostats. Check the boiler relay separately from the tank sensor. Compare state transitions with Home Assistant. LightHA checks `home.json` for changes every minute.
6. For phone access, set `BIND_ADDRESS` to the server address on a trusted LAN. Defaults are `127.0.0.1` and `PORT=8080`. **Authentication is off by default.** Anyone with network access can read data and issue commands when controls are enabled. Keep the port off the public internet. See [access and secrets](FEATURES.md#access-and-secrets) for password and network restrictions.
7. Once the owner has approved the mappings and reviewed existing Home Assistant automations, grant publish access to the specific `<base>/<friendly_name>/set` topics. Set `ALLOW_CONTROL=1` and run `docker compose up -d --wait`. Test one device at a time and restore the original setpoint. To return to read-only mode, set `ALLOW_CONTROL=0` and run the same command. Automations are disabled by default.

### Cards

Each JSON object defines one card. These IEEE addresses are examples.

```json
[
  {"ID":"boiler","Name":"Boiler","Sensor":"0x0011223344556601","Control":"0x0011223344556602","Icon":"boiler","Power":"state","On":"ON","Off":"OFF"},
  {"ID":"living1","Name":"Living room 1","Sensor":"0x0011223344556603","Control":"0x0011223344556603","Icon":"sofa"},
  {"ID":"air","Name":"Bedroom","Sensor":"0x0011223344556604","Icon":"bed"}
]
```

- Use a unique, stable `ID` containing ASCII letters, digits, hyphens or underscores. File order sets card order. Icons include boiler, snow, bed, sofa, cup and bath.
- Set `Sensor` and optional `Control` to an IEEE address (preferred) or Zigbee2MQTT friendly name. Control defaults to Sensor. LightHA discovers topics and properties through [bridge/devices](https://www.zigbee2mqtt.io/guide/usage/mqtt_topics_and_messages.html).
- Readings come from top-level scalar JSON properties. Temperature uses `temperature` or `local_temperature` unless overridden with `Temperature`. Humidity uses `humidity`.
- Setpoints use `current_heating_setpoint` or `occupied_heating_setpoint`. Use `Setpoint` for other models. LightHA checks [exposes](https://www.zigbee2mqtt.io/guide/usage/exposes.html), write access, limits and step. Missing metadata disables controls. Fill missing `Min`, `Max` and `Step` only after checking the model specifications.
- Thermostat defaults are `Power=system_mode`, `On=heat` and `Off=off`. The fallback is `state` with ON/OFF. Verify that heat is supported and preserves any required auto schedule. Power states are strings. Map separate relays explicitly as above.
- Floor heating uses `Running=running_state`, `Heating=heat` and `Idle=idle`. A mode-only device leaves the heating track unknown. The boiler track records relay state. Actual consumption requires power telemetry.
- A setpoint change sends one property. Commands are non-retained. The server waits up to seven seconds for a matching Zigbee2MQTT report. Physical heating can start later. Check current state before retrying a timed-out command.

## Storage and operations

LightHA stores history in `/data/lightha.db` and, when automations are enabled, logs in `/data/automation-journal.db`. Both use SQLite WAL. The home and demo profiles have separate volumes. Keep the home volume. For a consistent backup, stop the app and copy all of /data, including any WAL files.

```sh
docker compose stop app
docker compose cp app:/data ./backup-lightha
docker compose start app
```

Readings use Unix milliseconds at receipt. Repeated values are preserved. Retained snapshots add no history points. Raw samples cover the latest three calendar months in UTC. An hourly transaction rolls complete older intervals into 15-minute summaries and intervals older than three years into hourly summaries. Averages use sample sums and counts. Partial boundary intervals may retain extra detail. Switching events and hourly summaries are kept indefinitely.

- `GET /health` checks the process and SQLite. Check `Online` in `GET /api/state` and the age of each reading separately.
- `GET /api/history?id=living1&from=...&to=...` accepts UTC milliseconds. Append `:humidity` or `:target` to the ID for other metrics. Raw points contain `[time, value]`. Summaries append `[width_ms, min, max, count]` and use the start of the full interval. Events include the preceding state. Values 1, 0 and −1 mean on, off and observation lost.
- `GET /api/events` streams change notifications over SSE. Disable proxy buffering for this endpoint.
- Without availability reports the last state may be all that is known. The chart marks MQTT gaps. After a crash the unknown interval starts at the last observation. Event times inside gaps cannot be recovered.

## Availability and refresh

An `offline` report on `<base>/<friendly_name>/availability` turns the card grey until an `online` report arrives. The boiler distinguishes sensor and relay outages. All cards turn grey if MQTT or Zigbee2MQTT disconnects. A stable temperature alone does not imply an outage. SQLite and retained MQTT values appear as cached. The state API exposes `SensorOffline`, `ControlOffline` and `Cached` (temperature).

With `ALLOW_CONTROL=1`, LightHA requests fresh state on startup, after MQTT or Zigbee2MQTT reconnects and when a device comes back online. Requests are spaced one second apart. They read state independently of automation dry runs and leave settings unchanged. Grant publish access to `<base>/<friendly_name>/get` for [readable properties](https://www.zigbee2mqtt.io/guide/usage/exposes.html#access). Supported MOES models use [Tuya dataQuery](https://github.com/Koenkk/zigbee-herdsman-converters/blob/master/src/lib/tuya.ts) via `/set`. Firmware determines the response. For sleeping devices without read support or with `ALLOW_CONTROL=0`, LightHA waits for reports. Returning to the browser refreshes cards independently of history loading.

## Automations

The demo includes an **Automations** tab. New rules start disabled. Turning off a rule cancels its pending start and leaves device power unchanged. Enabling a rule inside its execution window can send a command immediately. Multiple independent rules can target one device.

See [boiler protection, outdoor gates and the T3 follower](CLIMATE.md) for dry-run installation and [MOES clocks and weekly schedules](CLIMATE.md#moes-zht-nv-clock-and-weekly-schedule) for schedule uploads, manual mode and recovery.

To manage the same program and offset for multiple thermostats, see [shared schedules](CLIMATE.md#share-one-schedule-across-thermostats).

The optional [Limassol solar guard](CLIMATE.md#limassol-solar-guard) checks outdoor warming every 15 minutes during daylight. It can switch off all six floors and the boiler and return all floors to Auto when the rate drops or the sun sets.

### Enable at home

1. Create `config/automations` and copy selected files from [examples/automations](examples/automations). Git ignores the home directory for rules. The demo reads the examples directly.
2. Set `AUTOMATIONS=1`, an IANA time zone in `HOME_TZ` and `AUTOMATION_DRY_RUN=1`. Home defaults are a hidden tab, UTC and dry run. The demo uses Europe/Moscow. Apply container settings with `docker compose up -d --wait`. YAML edits load automatically within a minute.
3. Map the boiler card’s `Sensor` to the tank sensor and `Control` to the switch. The switch topic should report numeric watts in `power`. Override the property with `WattProperty` in home.json. Verify units, reporting frequency and actual zero readings after heating stops. Check the card and the `boiler:power_w` history series.
4. Enable one rule at a time and inspect the log. Dry runs leave device state unchanged and suppress automation commands. SQLite preserves enabled flags across mode changes. Events simulated for the current minute or day are not repeated when switching to live operation. Live automation requires `ALLOW_CONTROL=1`, `AUTOMATION_DRY_RUN=0` and no `dry_run: true` in the rule. Manual controls depend separately on `ALLOW_CONTROL`. By default, anyone with access to the service can toggle rules.
5. Coordinate disabling conflicting Home Assistant rules and check the boiler’s built-in limits. A zero-power rule cannot limit temperature or runtime. Loss of power, MQTT or telemetry can prevent shutoff. The evening rule uses 50 °C to calculate a start time and leaves the hardware setpoint unchanged.

### Rule files

Use one `*.yaml` file per rule, with one document up to 64 KiB. Common fields are `name`, `type` and optional `dry_run: true`. Reference card IDs from home.json. See the [schema](examples/automation.schema.json). Save to a temporary file and rename it into place for atomic edits.

The filename is the persistent ID. Renaming creates a new disabled rule. Deleting the file stops that rule and removes its state and journal. If the directory becomes unavailable, loaded versions keep running. An invalid file appears in red with an error. The last valid version stays active and can be toggled, even after a restart. A new invalid rule cannot run.

| Example | Behaviour |
| --- | --- |
| [boiler-evening.yaml](examples/automations/boiler-evening.yaml) | From 19:00, subtract six minutes from 22:00 for each degree below 50 °C. At 22 °C the start is 19:12. A late start runs at the first opportunity before 22:00. Reaching the target or finding the relay on completes the plan for the day. |
| [boiler-check.yaml](examples/automations/boiler-check.yaml) | Independently switch on at 21:45 if the temperature is strictly below 45 °C. Missed events expire at the end of the minute. |
| [boiler-off.yaml](examples/automations/boiler-off.yaml) | Every five minutes, switch off if the relay has been on for at least five minutes and power has stayed at 0 W for at least three minutes. Both durations are configurable. Unknown or missing power never counts as zero. |

- For `state`, set `check_interval: 5m` alongside `type`. Any whole number of seconds from 1s works, including `10m`. The default is one second. The first check runs on the next tick after enabling, editing or starting the app. MQTT observations continue between checks. A command becomes eligible on the first check after all required durations elapse.
- `schedule` accepts ascending HH:MM times. A `state` rule fires once until its conditions reset. Both support power and thermostat actions. By default all conditions must match. Compare temperature against a fixed lower or upper threshold or another sensor. `above` includes equality and `below` is strict. Power supports exact equality. Power and relay conditions accept Go durations such as `for: 3m`. Timing begins at observation and requires a new observation after a restart or disconnection.
- `heat_by_time` plans once per day. Plans survive restarts and temperature is checked again before starting. A confirmed manual power change through LightHA cancels an existing plan for today. The independent 21:45 check remains active. Correcting YAML recalculates pending plans and preserves completed events.
- By default live readings must be at most 30 minutes old. Retained snapshots after reconnect cannot authorize a start. Devices that report only changes may leave rules waiting. A confirmation timeout records an error without automatic retry. Crash recovery prioritizes avoiding duplicate commands.

### Journal and API

The journal covers 168 hours in the home time zone. Upgrades migrate existing entries. Cleanup runs at startup and every minute. **Load more** adds up to 30 older entries to the initial 30 and pins the list. **Latest entries** resumes live updates.

Each check records its decision, reason, readings before any command and elapsed time for duration conditions. The card keeps the snapshot until the next check. Logs include unmet conditions, missing data, unnecessary commands, simulations, failures, cancellations and expired plans. Older entries without snapshots retain their original text. Command decisions are written immediately. Frequent unchanged checks flush every minute and on clean shutdown. A crash may lose up to a minute of those checks.

The following routes require `AUTOMATIONS=1`.

- `GET /api/automations` returns rules, journal and `LastResult` with `Outcome`, `Reason`, `Readings` and `Failed`. A result may be null before the first check. Journal snapshots are in `Runs[].Result`.
- When `HasMore` is true, use `GET /api/automations/journal?id=boiler-off.yaml&before=123` with the last entry’s `Seq` as `before`. The response contains `Runs` and `HasMore`.
- `POST /api/automations` accepts `{"ID":"boiler-off.yaml","Enabled":true}` with headers `Content-Type: application/json` and `X-LightHA: 1`.

## Tests

```sh
go test -race ./...
go vet ./...
node tests/status.mjs
node tests/demo.mjs
node tests/ui.mjs
node tests/automation.mjs
```

Docker builds run the Go tests, including fixed-time automation tests. Run the Node checks with Node 22+ after starting the demo. The UI suite needs Chrome or Chromium. Set `CHROME` to override its path. Tests cover availability, all seven switches, six setpoints, invalid values, history, language selection, five screen widths and browser controls. Screenshots go to `.tmp`. The images in `mockups` are design references.

The automation suite requires Compose with `!override`. It creates an isolated project with its own broker, simulator, rule directory and volume. It uses test thresholds and times to check MQTT commands and confirmations, invalid YAML and recovery, restarts, file removal and two minute-long reload cycles. It removes the temporary project and volume afterwards.

For troubleshooting, include the commit, model, redacted exposes, state before and after the action, expected behaviour and timestamp. Omit credentials, broker addresses, full device inventories, IEEE addresses and secrets.
