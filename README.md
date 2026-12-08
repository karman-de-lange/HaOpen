# HaOpen

Small local hub for stock eWeLink plugs. The phone UI will be the Apple Home app, through a Matter speaker written in this repo. That part is not built yet. What runs today is on/off over the LAN.

Sonoff firmware stays stock. One sign-in stores each device key. Later commands go to the plug on the LAN. The eWeLink app keeps working.

## Layout

| Path | What it is |
| --- | --- |
| `cmd/haopen` | The command |
| `internal/ewelink` | Account login, mDNS discovery, encrypted LAN switch |
| `data/` | Token and device keys. Gitignored. A rebuild must not delete it |

No third-party modules. Go standard library only.

## Run

From this directory, so `data/` stays next to the source:

```bash
go run ./cmd/haopen login
go run ./cmd/haopen devices
go run ./cmd/haopen on Yard
go run ./cmd/haopen off Yard
go run ./cmd/haopen on Yard 2
```

Channel numbers start at 1. If a plug does not answer discovery:

```bash
go run ./cmd/haopen on Yard --ip 10.3.1.100
```

`login` asks for the eWeLink account and, the first time, an app id and app secret from [dev.ewelink.cc](https://dev.ewelink.cc). The password is not saved. The app id, token, and device keys go in `data/auth.json`.

The plugs and this machine must be on the same LAN. LAN control has to be enabled on the device in the eWeLink app.

## Tests

```bash
go test ./...
```
