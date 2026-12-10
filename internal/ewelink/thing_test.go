package ewelink

import "testing"

func TestDeviceFromItem(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		link  string
		about string
		state string
	}{
		{
			name: "bulb",
			raw: `{
				"name": "Bedroom ",
				"deviceid": "10016c50fa",
				"devicekey": "k",
				"productModel": "B02-BL",
				"online": true,
				"extra": {"model": "BL1-ALL-LED", "uiid": 135},
				"params": {"fwVersion": "1.4.1", "switch": "off", "ltype": "nightLight"}
			}`,
			link:  "lan",
			about: "B02-BL light",
			state: "off",
		},
		{
			name: "virtual",
			raw: `{
				"name": "EnableIrregation",
				"deviceid": "aca8000a89",
				"devicekey": "k",
				"productModel": "NON-OTA-GL(264)",
				"online": true,
				"extra": {"model": "NON-OTA-GL", "uiid": 264},
				"params": {"switches": [{"switch": "on", "outlet": 0}]}
			}`,
			link:  "cloud",
			about: "virtual switch",
			state: "on",
		},
		{
			name: "remote",
			raw: `{
				"name": "R5 Bedroom",
				"deviceid": "abd8000616",
				"productModel": "NON-OTA-GL(174)",
				"online": true,
				"extra": {"model": "NON-OTA-GL", "uiid": 174},
				"params": {"parentid": "1001776718", "key": 0, "outlet": 1},
				"tags": {"channelName": [
					{"id": 0}, {"id": 1}, {"id": 2}, {"id": 3}, {"id": 4}, {"id": 5}
				]}
			}`,
			link:  "remote",
			about: "6 buttons",
			state: "",
		},
		{
			name: "meter",
			raw: `{
				"name": "Float",
				"deviceid": "100171ef83",
				"productModel": "DUALR3",
				"online": true,
				"extra": {"uiid": 126},
				"params": {
					"fwVersion": "1.6.1",
					"current_00": 0,
					"switches": [
						{"switch": "off", "outlet": 0},
						{"switch": "on", "outlet": 1}
					]
				},
				"tags": {"ck_channel_name": {"0": "Tank Full", "1": "Tank empty"}}
			}`,
			link:  "lan",
			about: "DUALR3 2ch power",
			state: "Tank Full off, Tank empty on",
		},
		{
			name: "probe",
			raw: `{
				"name": "Dehydrator",
				"deviceid": "1001720aee",
				"productModel": "THR320D",
				"online": false,
				"extra": {"uiid": 181},
				"params": {
					"fwVersion": "1.3.0",
					"switch": "off",
					"currentTemperature": 21.4,
					"currentHumidity": "unavailable",
					"tempUnit": 0
				}
			}`,
			link:  "lan",
			about: "THR320D temperature",
			state: "off, 21.4C",
		},
		{
			name: "blank probe",
			raw: `{
				"name": "Plug 2",
				"deviceid": "1000000002",
				"productModel": "THR316D",
				"online": true,
				"extra": {"uiid": 181},
				"params": {
					"fwVersion": "1.3.0",
					"switch": "off",
					"currentTemperature": "unavailable",
					"currentHumidity": null
				}
			}`,
			link:  "lan",
			about: "THR316D temperature",
			state: "off",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, ok := deviceFromItem([]byte(tc.raw))
			if !ok {
				t.Fatal("rejected")
			}
			if d.Name == "Bedroom " {
				t.Fatal("name kept trailing space")
			}
			if d.Link != tc.link || d.About() != tc.about || d.State() != tc.state {
				t.Fatalf("link %s about %q state %q", d.Link, d.About(), d.State())
			}
		})
	}
}

func TestViaCloud(t *testing.T) {
	napier := Device{Name: "Bedroom", Home: "Napier", IP: "10.3.1.100"}
	other := Device{Name: "THR316D", Home: "Red Tin Housey", Online: true, Link: "lan"}
	missed := Device{Name: "Kitchen", Home: "Napier", Online: true, Link: "lan"}
	all := []Device{napier, other, missed}
	if !other.ViaCloud(all) {
		t.Fatal("other subnet should use the cloud")
	}
	if missed.ViaCloud(all) {
		t.Fatal("a missed device on a visible home must stay on the LAN")
	}
	if napier.ViaCloud(all) {
		t.Fatal("a device with an address must stay on the LAN")
	}
}

func TestCommands(t *testing.T) {
	light := Device{Name: "Bedroom", Link: "lan", Channels: 1, Traits: []string{"switch", "light"}}
	got := light.Commands()
	if len(got) != 3 || got[2] != "haopen Bedroom white <brightness 1-100> <warmth 0-255>" {
		t.Fatalf("%v", got)
	}
	multi := Device{Name: "Main Pump (New)", Link: "lan", Channels: 1}
	if multi.Commands()[0] != `haopen "Main Pump (New)" on` {
		t.Fatalf("%v", multi.Commands())
	}
	four := Device{Name: "Outside", Link: "lan", Channels: 4}
	if four.Commands()[0] != "haopen Outside on <1-4>" {
		t.Fatalf("%v", four.Commands())
	}
	if cmds := (Device{Name: "EnableIrregation", Link: "cloud"}).Commands(); cmds != nil {
		t.Fatalf("%v", cmds)
	}
}

func TestRefuseLAN(t *testing.T) {
	if err := (Device{Name: "EnableIrregation", Link: "cloud"}).RefuseLAN(); err == nil {
		t.Fatal("virtual switch accepted a LAN command")
	}
	if err := (Device{Name: "R5 Bedroom", Link: "remote"}).RefuseLAN(); err == nil {
		t.Fatal("scene button accepted a LAN command")
	}
	if err := (Device{Name: "Bedroom", Link: "lan"}).RefuseLAN(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyAdvertised(t *testing.T) {
	d := Device{Switches: []string{"on", "on", "on", "on"}}
	ApplyAdvertised(&d, `{"switches":[{"switch":"off","outlet":2}]}`)
	if d.Switches[2] != "off" || d.Switches[0] != "on" {
		t.Fatalf("%v", d.Switches)
	}
}
