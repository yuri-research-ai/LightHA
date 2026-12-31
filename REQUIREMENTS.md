# LightHA requirements

## Platform and interface

- Support Zigbee2MQTT only. Connect to the existing MQTT broker as a separate client alongside Home Assistant.
- Use Go for the backend and `FROM scratch` for the final Docker image. Preserve history when containers are recreated.
- Open the dashboard without authentication. Show all sensor temperatures and the last update time. Refresh readings without reloading the page.
- Keep the interface minimal and responsive on phones and desktops. Support touch and mouse input for cards, charts and time selection. Avoid horizontal page scrolling on narrow screens.
- Show temperature history alongside floor heating and water heating intervals. Show on and off transitions and distinguish missing observations from periods when equipment was off.
- Support new switching logic without introducing a custom rule language. Layout and logic can live in code, with parameters in configuration files.

## Home devices

- Show the boiler switch and separate tank temperature sensor together. Distinguish power from active heating.
- Include one temperature and humidity sensor in the bedroom and another outdoors.
- Show six individual thermostats, three in the living room and one each in the kitchen, bedroom and en suite bathroom. Keep the bedroom air sensor separate from the bedroom thermostat.
- Show each thermostat’s actual temperature (**Now**) and setpoint (**Target**) together on the dashboard and in the detail view. Use a dash for missing values.
- Provide a dedicated power button for the boiler and each thermostat in both views. Tapping the reading opens the chart. Distinguish an enabled thermostat from one actively heating.
- Use card layout A on desktops and phones. Indicate power with colour and text and chart selection with a border. Each thermostat card needs **−** and **+** setpoint controls that respect the model’s range and step. Changing the setpoint must leave power unchanged.

## History and resolution

- Allow arbitrary start and end dates and times. Support mouse-wheel and two-finger zoom. Keep the chart, heating tracks, durations and journal in sync as the visible interval changes. **All** shows every temperature, six floor heating tracks and the boiler relay.
- Compare any combination of temperature sensors on one chart. Keep line colours stable when the selection changes. Remember the selection in the browser.
- Store and display every reading from the last three calendar months with its original precision and timestamp, including repeated values. Charts and the API must use raw points regardless of screen width or selected range.
- Use aggregates only for data older than three months. Join older summaries and recent readings without gaps or double counting across the boundary. Delete raw data only after successfully storing the summaries.

## Proposals for review

- Start in read-only mode. Keep the unauthenticated dashboard on a trusted LAN. Decide which system controls each device before enabling automations.
- Use 15-minute summaries from three months to three years and hourly summaries thereafter. Keep hourly summaries and exact switching events indefinitely. Do not archive full MQTT messages.
- Store receipt time separately from device event time when available. Record commands and state reports separately. After a connection gap, assign an exact switching time only if the device provides one.
- Check real messages to identify which devices report active heating and which report only a mode or relay state.

## Automations

- Provide an optional tab listing each rule’s schedule, action, toggle and journal. Edit rules through YAML only, one file per automation.
- Scan the directory once a minute. Highlight invalid files in red with an error message. Keep other rules running. Persist the last valid version, enabled state and pending starts in SQLite. New rules start disabled.
- At 19:00, use the separate tank sensor and a rate of six minutes per degree to plan heating to 50 °C by 22:00. Independently switch on at 21:45 if the temperature is below 45 °C. Use a separate rule to turn off an enabled relay when power consumption is zero. Configure hold durations in YAML.
