# Keep

Small local hub for stock eWeLink plugs. The phone UI is the Apple Home app. `./keep serve` prints a Matter setup code and bridges each switch into Home. On and off from the command already works, and the same commands run when Home toggles a switch.

Sonoff firmware stays stock. One sign-in stores each device key. Later commands go to the plug on the LAN. The eWeLink app keeps working.

## Layout

| Path | What it is |
| --- | --- |
| `cmd/keep` | The command |
| `internal/ewelink` | Account login, mDNS discovery, encrypted LAN switch |
| `internal/matter` | Apple Home bridge, on [go-fabric](https://thingfabric.dev/go-fabric). Draws tiles from readings |
| `internal/victron` | Victron GX poll, Modbus TCP, read only. Publishes readings |
| `internal/reading` | One reading passed from an input to Home |
| `data/` | Token, device keys, the Matter setup secret, and the commissioned fabric. Gitignored. A rebuild must not delete it |

The only module dependency is `thingfabric.dev/go-fabric`. It speaks Matter. Everything else is the Go standard library.

## Run

From this directory, so `data/` stays next to the source:

```bash
go build -o keep ./cmd/keep
./keep login
./keep serve
./keep list
./keep Bedroom
./keep Bedroom on
./keep Bedroom off
./keep Bedroom white 40 80
./keep Outside on 2
```

`./keep Bedroom` prints the device and the commands it accepts. Channel numbers start at 1. Brightness is 1 to 100. Warmth is 0 (warm) to 100 (cool), and only a white bulb has that command. If a plug does not answer discovery:

```bash
./keep Bedroom on --ip 10.3.1.100
```

`serve` stays running. In the Home app: Add Accessory, More options, then the setup code. The code is stored in `data/matter.json` and does not change on a rebuild. Once Home has added the hub, that commissioning stays in `data/fabric.db`. Each plug and each channel of a multi-gang plug shows up as its own switch. A white bulb shows up as a light with brightness and warm-to-cool colour. `./keep Bedroom white 40 80` sets the same brightness, 1 to 100, and warmth, 0 warm to 100 cool. A temperature probe shows its own temperature tile, and a humidity tile when the probe reports humidity. A plug with a power meter shows watts on that plug.

A Victron GX on the LAN, at venus.local with Modbus TCP on, shows Solar, House, Battery, and Grid watts, and the battery percent on Battery. Battery watts are negative while the battery supplies the house. The poll lives in `internal/victron` and publishes a reading; Home draws the tiles from that reading. An inverter alarm raises a critical alert named Inverter overload. A warning does not. The phone titles that alert as smoke and puts the accessory name beside it. Allow Critical Alerts when the phone asks. The hub only reads the GX.

`login` asks for the app id and app secret from [dev.ewelink.cc](https://dev.ewelink.cc), then opens the eWeLink sign-in page. A Standard Role app cannot use password login. The redirect URL in that app must be exactly `http://127.0.0.1:18765/callback`. The password is not saved. The app id, token, and device keys go in `data/auth.json`.

`list` reads every home on the account and says what each device is. The thing API returns only the current home unless a home is named, so the command asks for the home list first. A home with a device on this subnet is switched on the LAN. A home on another IP range did not answer discovery, so its commands go through the eWeLink cloud. A firmware version means it can be switched on the LAN. A button paired to another device cannot. A record with neither is a virtual switch that lives in the eWeLink app.

The plugs and this machine must be on the same LAN. LAN control has to be enabled on the device in the eWeLink app.

## Tests

```bash
go test ./...
```
