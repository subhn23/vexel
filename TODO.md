# Vexel TODO

Ideas and planned work. Nothing here is implemented or tested on a TV unless stated.

## Rollout (next)

- [ ] **Launch all**: one button that opens the browser player on every approved TV.
- [ ] **Auto-launch**: open the player when an approved TV comes online. Per-TV switch, off by default, with a delay between retries. Check port 3001 rather than relying on SSDP.
- [ ] Do not interrupt: check which app is on screen before auto-launching.
- [ ] Scheduled wake (Wake-on-LAN) and scheduled power off.
- [ ] Start the server automatically with Windows (or as a service).
- [ ] Add a TV's IP address by hand, for networks where SSDP scan cannot reach.

## LG remote control (SSAP, port 3001)

Already in the code: launch browser or app, power off, on-screen message.

Support varies by model and webOS version. Some actions need extra pairing permissions.

- [ ] Show which app is on screen.
- [ ] Switch HDMI input or TV channel.
- [ ] Change TV volume and mute when the player is not open (`SetVolume` and `SetMute` exist in `internal/lg/ssap.go` but are not wired up).
- [ ] Close apps.
- [ ] List installed apps and TV details (model, webOS version).
- [ ] Send remote button presses (dismiss pop-ups, possibly unblock sound).
- [ ] Turn the screen off while the TV stays on (supported models only).

## Fixes

- [ ] Older webOS: `player.js` uses `?.` (needs Chromium 80+) and the styles use `inset` (Chromium 87+). Chromium 53 and older also need transpiling.
- [ ] Shared enrolment token creates a new TV record on every player reload, losing name and settings.
- [ ] Launch Browser uses the request host when `TVCTRL_PUBLIC_HOST` is unset, which can send TVs a `localhost` or wrong-port address.
- [ ] Re-approving a TV whose address differs between SSDP and the player connection creates duplicate records.
- [ ] `TestSecurityCommandAndXFFValidation` reads the TV record before the server has registered it (fails on Windows).
- [ ] `TestStoreAutoMergeAndEffectivePlaySpec` expects Unix file permissions (fails on Windows).

## Content and management

- [ ] Publish to a group of TVs (groups currently only control user access).
- [ ] Per-TV playlists with several items from the admin screen.
- [ ] Content scheduling.
- [ ] Cache media on the player so it survives a server outage.

## HDMI output (needs a suitable receiver first)

- [ ] Test one receiver: it must accept a standard stream (RTSP, UDP/MPEG-TS or HLS) without its own transmitter, play for a day and recover after a power cut.
- [ ] Per-TV output type: browser or stream.
- [ ] Convert videos and photos to one streaming format at upload.
- [ ] Handle pause, next and status on the server for stream outputs.
- [ ] Measure server processor and network load.
