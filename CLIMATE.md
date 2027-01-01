# Heating controls and the follower thermostat

All six [example rules](examples/automations) below specify `dry_run: true`. Enable them individually to inspect decisions without changing device state.

| Rule | Behaviour |
| --- | --- |
| [water-heater-cutout.yaml](examples/automations/water-heater-cutout.yaml) | Switches the boiler off if the tank temperature is **at least 50 °C** and the relay is on. `protective: true` gives the rule priority over regular rules and allows shutoff during manual control. Dry runs suppress the command. |
| [outdoor-gate-living1.yaml](examples/automations/outdoor-gate-living1.yaml) and the corresponding bedroom, bathroom and kitchen rules | Compares outdoor and current room temperatures every minute. Switches on when it is colder outside and off when it is equally warm or warmer outside. If either reading is missing, both branches wait and other rules for the zone can still run. |
| [t3-mirror.yaml](examples/automations/t3-mirror.yaml) | Compares actual heating on living2 and living3 every minute. Controls only living3, even in manual mode. |

## Living room follower thermostat

Set `action.follow_heating: true` in a `reassert` rule to make living3 (T3) follow living2 (T2). LightHA checks `running_state` because a powered thermostat can be idle. Explicit power-off also counts as idle.

| T2 | T3 | Command to T3 |
| --- | --- | --- |
| Heating | Idle | Switch on and set the maximum temperature |
| Idle | Heating | Set the minimum temperature and switch off |
| Heating | Heating | None |
| Idle | Idle | None |

LightHA uses T3’s own setpoint limits. It sends power and setpoint in one message and requires confirmation of both. If the mismatch persists, LightHA tries again after a minute. It rechecks both states before sending and defers the decision if either reading is stale or missing. In live operation, LightHA requests fresh readings before they expire.

T3 follows T2 even in manual mode. To stop it, pause the rule in LightHA. **Pausing, disabling the rule or losing connectivity leaves T3 at its last power and setpoint settings, even after a command to use maximum temperature.** While the live follower rule is enabled, T3’s schedule check ignores differences between the current setpoint and the active period. It still checks the stored program, clock and T3’s own calibration. Simulating the follower leaves the active schedule unchanged.

For an existing installation, update the app first. Replace the contents of `config/automations/t3-mirror.yaml` with the new example, keeping the filename so the old mirror cannot run alongside it. After reload, check for **Compare heating** and **Simulation** with no errors. Review the journal before removing `dry_run`. Older YAML rules that copy setpoints remain supported.

## YAML fields

- Choose one temperature threshold. `below` means strictly less than a fixed value, `above` means greater than or equal to it, and `sensor_below` means strictly less than the current reading in another zone. Comparing sensors requires two distinct zones with fresh readings. `FreshMinutes` defaults to 30 minutes.
- `else_power` specifies the opposite action when the comparison is false. Use it in a `state` rule with a single `sensor_below` condition. LightHA skips commands when the relay is already in the desired state. It checks again when the comparison changes or the relay switches.
- Set `power: true` or `power: false` in `action`. Both `setpoint` and `local_temperature_calibration` accept numbers in °C. To copy values, put the source ID in `master`, use `copy_power: true` for power and use the literal `master` in place of each number to copy. Calibration is copied directly.
- `reassert` requires `check_interval` in whole seconds, starting at `1s`. The supported and default mode is `queued`. Up to nine runs can wait for a slow confirmation. The status shows queue overflow. Each run reads current values again. At `1s`, a rule can perform 86,400 checks per day. Use `1m` for less frequent writes.
- LightHA defers the entire write if any requested master value is unknown, stale or available only from a retained message. It checks Zigbee2MQTT write access and ranges. Calibration requires writable `access`, `value_min`, `value_max` and `value_step`. One JSON message goes to `<base>/<recipient>/set`. LightHA waits for confirmation of all fields. A partial response may mean the device applied only part of the command.
- Set each thermostat’s `Control` to its own `Sensor`. `CanPower` requires a writable mode property. Discovery checks `system_mode` with heat/off first, then `state` with ON/OFF. For other values, set `Power`, `On` and `Off` from the device’s actual exposes. `copy_power` copies the logical power mode. Use `follow_heating` to follow active heating.

## Install in /opt/lightha

Verify the zone IDs and back up the local configuration. Preserve the global mode of any running automations. Set `AUTOMATIONS=1` in Compose. For a first installation, start with `AUTOMATION_DRY_RUN=1`.

Run these commands in order on the host with Node.js 18 or later. Stop if any command fails.

```sh
cd /opt/lightha
git pull --ff-only
docker compose build
node tools/climate-rules.mjs prepare
docker compose run --rm --no-deps app check
docker compose up -d --wait
node tools/climate-rules.mjs enable-dry 8080
```

`prepare` expects a regular `config/home.json` file with `ID`, `Sensor` and `Control` capitalised as shown. It fills only empty `Control` fields on the six thermostats from their respective `Sensor` fields and adds six files to `config/automations`. It stops if an existing local YAML file differs. The container runs as UID 10001 and needs read access. If the zones are split across `config/rooms` or Node.js is unavailable, make the same changes manually.

`enable-dry` connects to 127.0.0.1 on the specified port. It first checks that all six rules have `Valid` and `Dry` set and no errors. If authentication is enabled, use the switches on the **Automations** tab and verify the **Simulation** label. Existing rules keep their settings.

After fresh MQTT reports arrive, check `CanPower` in `/api/state` and review readings, actions and reasons in the journal. Inspect several consecutive entries for the follower. Before leaving simulation, verify actual device modes and prevent concurrent control by Home Assistant. Software shutoff depends on telemetry, connectivity and a running application. Keep the boiler’s built-in hardware protection enabled.

## MOES ZHT-NV clock and weekly schedule

A `type: thermostat` rule uploads a program to the thermostat. The device then changes its own setpoint. The **Automations** tab shows the periods, current and expected setpoints, mode and reason for each decision. YAML changes take effect within a minute.

### Default schedules

| Zone | 06:00 | 10:00 | 17:00 | Evening |
| --- | ---: | ---: | ---: | --- |
| [Kitchen](examples/automations/thermostat-kitchen.yaml) | 22 °C | 22 °C | 22 °C | 22:00 → 16 °C |
| Living room [1](examples/automations/thermostat-living1.yaml), [2](examples/automations/thermostat-living2.yaml), [3](examples/automations/thermostat-living3.yaml) | 22 °C | 22 °C | 22 °C | 22:00 → 16 °C |
| [Bedroom](examples/automations/thermostat-bedroom.yaml) | 22 °C | 16 °C | 22 °C | 23:00 → 18 °C |
| [Bathroom](examples/automations/thermostat-bathroom.yaml) | 23 °C | 16 °C | 23 °C | 23:00 → 18 °C |

The default examples use one file per zone. All days share a program through the YAML anchor `&daily`. To customise a weekend day, replace `*daily` under `saturday` or `sunday` with four periods in ascending time order. The previous day’s final temperature applies until the first period starts. The kitchen and living room repeat 22 °C in two daytime slots to fill all four device slots.

### Share one schedule across thermostats

Use [thermostat-multi.yaml](examples/thermostat-multi.yaml) for the living room 1 and kitchen thermostats. Both receive the same four daily slots and a −4 °C offset. The rule has one switch and one check interval. Keep the bedroom and bathroom in their own files so their different schedules stay intact.

```yaml
name: Living room 1 and kitchen — clock and schedule
type: thermostat
devices: [living1, kitchen]
dry_run: true
priority: 1
check_interval: 5m
local_temperature_calibration: -4
weekly:
  weekdays: &daily
    - {time: "06:00", temperature: 22}
    - {time: "10:00", temperature: 22}
    - {time: "17:00", temperature: 22}
    - {time: "22:00", temperature: 16}
  saturday: *daily
  sunday: *daily
```

Choose either a single `device` or a nonempty `devices` list of unique card IDs. Each zone can belong to just one thermostat rule, including disabled files. Other rule types can still use those zones. The offline configuration check validates IDs and ownership. Zigbee2MQTT discovery supplies the device profiles. An unsupported model gets a warning and receives no commands. Other zones continue independently.

**Migrating from separate files.** Back up the configuration and journal first. Move the two old schedule files outside the watched directory and copy the shared example into `config/automations`. Keep unrelated rules in place. The example lives outside the demo directory to avoid duplicate ownership. The `--schedules` installer below is for the separate-file setup and would recreate the two originals. A new filename starts disabled with a new journal. Removing old files removes their saved state and journal entries.

Use **Preview · YAML** to inspect each zone, then enable the rule in simulation. The journal includes the zone ID for every check. Selecting a timestamp opens that zone’s chart. Before enabling writes, check the zone mappings and all four temperatures for each device.

Each zone tracks its daily clock sync, last program attempt, confirmed program, readings and manual override independently. An unavailable device or missing acknowledgement cannot hold up its peers. A matching program and offset need no upload unless the active setpoint needs repair. A program upload also sends the time. A successful clock publication still counts for the day if the subsequent program confirmation times out.

Editing the shared schedule triggers a new comparison on every listed thermostat. Unchanged zones keep their own one-hour write limits across edits, reordering and restarts. A zone still within its limit applies the change at the next eligible check. The app validates slots against the zone’s configured temperature range and device capabilities. For example, a device advertising 0–50 °C with zone limits of 16–26 °C can accept the example above but cannot receive a 27 °C slot. LightHA leaves the requested slot unchanged and reports a range problem for that zone.

### Temperature offset

All six examples set `local_temperature_calibration: -4` at the same level as `weekly`. For existing schedules, add that field to the appropriate `config/automations/thermostat-*.yaml` files. Use `dry_run: true` to preview the result. LightHA leaves existing local YAML files intact.

The offset sets the absolute device calibration in °C. Scheduled setpoints stay unchanged. Zero resets the offset. Omitting the field leaves calibration to the device or other rules. A mismatch triggers another upload of the program and calibration. Before writing, LightHA checks automatic mode, permissions, range and step. If the profile rejects the offset, the journal explains why. Success requires Zigbee2MQTT confirmation of both fields. The same retry limit and manual mode protection apply to calibration.

### Install the schedules

On the host, verify `HOME_TZ`, thermostat IDs and the model in `bridge/devices`. Back up the local configuration. Run these commands in `/opt/lightha` with Node.js 18 or later and `AUTOMATIONS=1`.

```sh
git pull --ff-only
docker compose build
node tools/climate-rules.mjs prepare --schedules
docker compose run --rm --no-deps app check
docker compose up -d --wait
node tools/climate-rules.mjs enable-dry 8080 --schedules
```

`--schedules` selects only the six `thermostat-*.yaml` files. The installer preserves existing files that differ. Without Node.js, copy these files from `examples/automations` to `config/automations` and enable them on the **Automations** tab. Use the browser to enable rules if the UI is password-protected.

All six start with `dry_run: true`. Before writing, verify the device profile and time zone. Check that the global settings allow control, then disable simulation for one rule. Confirm the clock and program on the thermostat display before proceeding with the others.

### Verification and recovery

- Checks run every five minutes by default. `check_interval` accepts one minute to one hour. The first available check each calendar day in `HOME_TZ` sends the time. SQLite stores the date. Remove `weekly` to sync only the clock.
- Writing the program requires a fresh report of automatic mode. In `manual` or `hold`, when manual control pauses the zone, or when the mode is unknown, only daily time sync is allowed. Pausing the rule stops both operations. The schedule rule never forces a mode change. The separate `follow_heating` action can change T3 power and setpoint in manual mode.
- LightHA sends the time and full program on first upload, a program mismatch or a setpoint mismatch with the active period. It checks the setpoint when power is on and at least three minutes have passed since the period began. After an upload attempt, the next correction must wait an hour. Uploading leaves power unchanged. An idle heater alone does not indicate a schedule fault.
- [ZHT-002](https://www.zigbee2mqtt.io/devices/ZHT-002.html) uses `schedule_mode: auto/manual` and `programming_mode`. [BHT-002](https://www.zigbee2mqtt.io/devices/BHT-002.html) uses `preset: program/hold` and `program`. LightHA checks ZHT-NV devices for ZHT-002 properties. Unrecognised profiles receive no commands.
- A [Zigbee2MQTT command](https://github.com/Koenkk/zigbee-herdsman-converters/blob/master/src/converters/toZigbee.ts) sends time in [Tuya mcuSyncTime](https://github.com/Koenkk/zigbee-herdsman-converters/blob/master/src/lib/tuya.ts) format. The default epoch is 2000 for ZHT and 1970 for BHT. If Zigbee2MQTT uses another epoch, match it with `time_start: "1970"` or `time_start: "2000"` in the rule.
- The journal distinguishes sending the time over MQTT from receiving a matching program through Zigbee2MQTT. Clock readback is unavailable.
- Orange indicates reported thermostat heating or positive boiler power. It persists until heating stops, power turns off, connectivity is lost or readings are explicitly reset. Some devices report only changes. If a device falls silent without an offline event, the indicator shows its last known state. After reconnecting, **Heating · cached** shows the retained MQTT state until a live report arrives. `FreshMinutes` still applies to automations. Green indicates power without confirmed heating.

## Limassol solar guard

The [solar guard](examples/automations/solar-guard.yaml) uses outdoor warming as a proxy for sunshine. It reads the local `outside` temperature sensor. It has no solar radiation input, so a warm front can also trigger it.

| Observation | Action |
| --- | --- |
| Warming faster than 1.5 °C per hour in daylight | Switch off the six floors and boiler. While active, prevent other LightHA automations, including outdoor gates and the T3 follower, from turning them back on. |
| Exactly 1.5 °C per hour | Keep the current guard state. |
| Slower warming, steady temperature or cooling after a shutdown | Switch **all six floors** on in automatic schedule mode, including previously idle, manually controlled and powered-off thermostats. Leave the boiler off. |
| Sunset while the guard is active | Perform the same release even without an outdoor reading. Stop rate checks until sunrise. |
| Missing, stale or retained-only outdoor reading, or no suitable historical sample | Defer the comparison. A previously active guard stays in effect until a valid release or sunset. |

The first daylight check runs at sunrise or when the rule starts during the day. The example repeats every 15 minutes. It compares the latest live reading with the nearest raw SQLite sample 45–75 minutes earlier. The rate is the temperature difference divided by the actual elapsed hours. Check the journal for both readings, the rate, the daylight window, its source and the command result. Select a journal timestamp to inspect the outdoor chart.

The home profile requests sunrise and sunset for [Limassol city centre](https://www.geonames.org/146384/limassol.html) from [Sunrise-Sunset.org](https://sunrise-sunset.org/api/v1) over HTTPS. Only the public city coordinates and date are needed. The service receives no device data. LightHA caches the result in memory for the Cyprus calendar day, including during dry runs. The demo and offline fallback use a local [NOAA approximation](https://www.gml.noaa.gov/grad/solcalc/solareqns.PDF). LightHA retries failed lookups hourly. Daylight uses `Asia/Nicosia` with summer time. The journal and other rules use `HOME_TZ`.

**The solar guard overrides manual thermostat modes and individual device pauses.** Pause the guard itself to suspend it. Pausing or disabling the rule leaves the devices in their current states. Direct manual commands and external controllers can still change devices between checks. After release, normal rules resume and may change the state again. The guard never sends a boiler-on command.

LightHA stores the active guard and pending restores in SQLite. It catches up after a missed sunset when connectivity returns. Each floor must confirm both power and the schedule mode, `schedule_mode: auto` for ZHT or `preset: program` for BHT. Only failed restores retry, up to twice at one-minute intervals. Inspect failures in the journal and check the affected devices. A dry run cannot trigger a later live restore.

### Install the guard

This rule is separate from the six heating controls and six weekly schedules. In the project directory, update the application, verify the card IDs and copy the example without overwriting local edits.

```sh
git pull --ff-only
docker compose build app
mkdir -p config/automations
cp -n examples/automations/solar-guard.yaml config/automations/
docker compose run --rm --no-deps app check
docker compose up -d --wait
```

Set `AUTOMATIONS=1` and check the home time zone. In **Automations**, enable **Limassol solar guard** with `dry_run: true`. Preview the decision and review daylight checks before switching to live operation. Verify that each thermostat supports writing both power and automatic mode and has the intended weekly program. Keep existing global settings for other rules. Live writes require `ALLOW_CONTROL=1`, `AUTOMATION_DRY_RUN=0` and `dry_run: false` in the local guard file.
