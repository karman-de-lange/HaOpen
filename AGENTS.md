# AGENTS.md

Rules for working in this repo. Follow them.

## Scope

- Do only what was asked.
- The user does not edit config. Change Go code and rebuild. No YAML and no runtime config file.
- Secrets are the exception. One sign-in writes `data/auth.json`. Never put tokens, app secrets, or device keys in source. Never delete `data/` on a rebuild.

## What this is

- One small Go process for a 1 GB, 32-bit box. A few megabytes of RAM.
- The only module dependency is `thingfabric.dev/go-fabric`, which speaks Matter. Do not add Home Assistant, gohome, Zigbee2MQTT, or a second Home library.
- Sonoff stays on stock eWeLink firmware. Never DIY mode. The eWeLink cloud app must keep working. Local control uses the device key from that one sign-in.
- Each link keeps its own protocol. Do not force one protocol onto a link it does not fit.
  - Apple TV: Matter, through `thingfabric.dev/go-fabric`. `internal/matter` prints the setup code and bridges the eWeLink switches. No Bluetooth radio.
  - Stock Sonoff: eWeLink LAN. That code is `internal/ewelink`.
  - Victron GX: Modbus TCP reads in `internal/victron`. The poll publishes one reading. Home draws solar, house, battery, and grid watts from that reading and does not import the GX. A warning stays a warning. Only an inverter alarm raises the critical alert. Do not write a GX register until a setting is named.
  - `motioncamotion`: a LAN HTTP POST, later. Leave the camera as a stub until asked.
- iHost is a last-resort Zigbee driver, not part of the core.
- Rules (person on a camera, empty tank runs the pump) live in Go when they are added. The pump gets a maximum run time.
- The phone does not run a VPN. Tailscale is for admin on the box.

## Layout

- `cmd/keep` is the command. Keep prompts and argument parsing there.
- `internal/ewelink` is the account, discovery, and LAN switch. Keep the protocol there.
- `internal/matter` is the Apple Home speaker. It draws tiles from readings. Keep the Matter protocol there.
- `internal/victron` reads the GX and publishes readings. Keep Modbus there. It has no write function.
- `internal/reading` is that reading: one update, nil fields not in this update.
- Run and test from the repo root: `go build -o keep ./cmd/keep`, `./keep list`, `go test ./...`.
- The command is device-first: `./keep list`, `./keep <device>`, `./keep <device> on`.

## Do not

- Paper over a missing device key or a failed LAN command by switching the plug through the cloud. A home with no device on this subnet is the exception: that home is controlled with POST /v2/device/thing/status. A home that already answered discovery stays on the LAN.
- Copy another project's app id or app secret into this repo.
- Add a second way to talk to the same plug.
- Add features that were not asked for.
