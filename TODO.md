# Vexel TODO

Ideas and planned work.

## Check on real TVs

Everything below is built and tested against a simulated TV only. Tick each one off after trying it on a real LG TV.

- [ ] Remote: pairing, arrow keys, volume, inputs, apps, screen off, power off.
- [ ] Auto-launch: opens from the home screen, does not interrupt an app or HDMI input.
- [ ] Scheduled wake and power off.
- [ ] Player on the oldest webOS version in use.
- [ ] Playback carries on when the server is stopped, including video.

## On hold: HDMI output

**Do not work on these unless explicitly asked to.** They need a suitable receiver first and are kept for reference.

- [ ] Test one receiver: it must accept a standard stream (RTSP, UDP/MPEG-TS or HLS) without its own transmitter, play for a day and recover after a power cut.
- [ ] Per-TV output type: browser or stream.
- [ ] Convert videos and photos to one streaming format at upload.
- [ ] Handle pause, next and status on the server for stream outputs.
- [ ] Measure server processor and network load.
