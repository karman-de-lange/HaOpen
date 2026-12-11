package ewelink

import (
	"encoding/json"
	"strings"
	"testing"
)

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
				"params": {"fwVersion": "1.4.1", "switch": "off", "ltype": "nightLight", "white": {"br": 3, "ct": 5}}
			}`,
			link:  "",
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
			link:  "virtual",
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
			link:  "button",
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
			link:  "",
			about: "DUALR3 2ch power",
			state: "Tank Full off, Tank empty on",
		},
		{
			name: "minir3",
			raw: `{
				"name": "Outside",
				"deviceid": "1001776718",
				"productModel": "MINIR3",
				"online": true,
				"extra": {"model": "BL1-S04-01", "uiid": 138},
				"params": {
					"fwVersion": "1.0.0",
					"switches": [
						{"switch": "on", "outlet": 0},
						{"switch": "off", "outlet": 1},
						{"switch": "off", "outlet": 2},
						{"switch": "off", "outlet": 3}
					]
				}
			}`,
			link:  "",
			about: "MINIR3",
			state: "on",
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
			link:  "",
			about: "THR320D temperature humidity",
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
			link:  "",
			about: "THR316D temperature humidity",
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
			if d.Route != tc.link || d.About() != tc.about || d.State() != tc.state {
				t.Fatalf("route %s about %q state %q", d.Route, d.About(), d.State())
			}
			if tc.name == "bulb" && (d.Brightness == nil || *d.Brightness != 3 || d.Warmth == nil || *d.Warmth != 5) {
				t.Fatalf("white br %v ct %v", d.Brightness, d.Warmth)
			}
		})
	}
}

func TestSceneBrightnessWins(t *testing.T) {
	d := Device{}
	ApplyAdvertised(&d, `{"ltype":"nightLight","nightLight":{"br":40,"ct":10},"white":{"br":3,"ct":5}}`)
	if d.Brightness == nil || *d.Brightness != 40 || d.Warmth == nil || *d.Warmth != 10 {
		t.Fatalf("nightLight br %v ct %v", d.Brightness, d.Warmth)
	}
	ApplyAdvertised(&d, `{"switch":"on"}`)
	if d.Brightness == nil || *d.Brightness != 40 || d.Warmth == nil || *d.Warmth != 10 {
		t.Fatalf("switch cleared the level br %v ct %v", d.Brightness, d.Warmth)
	}
	ApplyAdvertised(&d, `{"ltype":"nightLight","nightLight":{"br":7,"ct":0}}`)
	if d.Brightness == nil || *d.Brightness != 7 || d.Warmth == nil || *d.Warmth != 0 {
		t.Fatalf("warm end br %v ct %v", d.Brightness, d.Warmth)
	}
	ApplyAdvertised(&d, `{"ltype":"bright","bright":{"br":80,"ct":255},"white":{"br":3,"ct":5}}`)
	if d.Brightness == nil || *d.Brightness != 80 || d.Warmth == nil || *d.Warmth != 5 {
		t.Fatalf("bright br %v ct %v", d.Brightness, d.Warmth)
	}
	ApplyAdvertised(&d, `{"ltype":"nightLight","white":{"br":3,"ct":5}}`)
	if d.Brightness == nil || *d.Brightness != 3 || d.Warmth == nil || *d.Warmth != 5 {
		t.Fatalf("fallback br %v ct %v", d.Brightness, d.Warmth)
	}
}

func TestAbsorbScanStampsRoute(t *testing.T) {
	devices := []Device{
		{ID: "a", Name: "Bedroom", Home: "Napier", IP: "10.3.1.9", Port: 80},
		{ID: "b", Name: "Kitchen", Home: "Napier", IP: "10.3.1.8", Port: 8081},
		{ID: "c", Name: "Hall", Home: "Napier"},
		{ID: "d", Name: "Tin", Home: "Red Tin Housey", IP: "192.168.1.9", Port: 8081, Online: true},
		{ID: "e", Name: "EnableIrregation", Home: "Napier", Route: RouteVirtual, Online: true},
		{ID: "f", Name: "R5 Bedroom", Home: "Napier", Route: RouteButton},
	}
	found := map[string]Found{
		"a": {IP: "10.3.1.50"},
	}
	AbsorbScan(devices, found)
	if devices[0].Route != RouteLAN || devices[0].IP != "10.3.1.50" || devices[0].Port != 8081 {
		t.Fatalf("answered device: %+v", devices[0])
	}
	if devices[1].Route != RouteLAN || devices[1].IP != "10.3.1.8" {
		t.Fatalf("missed device on a LAN home lost its address: %+v", devices[1])
	}
	if devices[2].Route != RouteOffline || devices[2].IP != "" {
		t.Fatalf("lan home, no address: %+v", devices[2])
	}
	if devices[3].Route != RouteCloud || devices[3].IP != "192.168.1.9" {
		t.Fatalf("other subnet should be cloud and keep its address: %+v", devices[3])
	}
	if devices[4].Route != RouteVirtual {
		t.Fatalf("virtual: %+v", devices[4])
	}
	if devices[5].Route != RouteButton {
		t.Fatalf("button: %+v", devices[5])
	}
}

func TestAbsorbScanSilenceKeepsStamp(t *testing.T) {
	devices := []Device{
		{ID: "a", Name: "Bedroom", Home: "Napier", Route: RouteLAN, IP: "10.3.1.9", Port: 8081},
		{ID: "b", Name: "Hall", Home: "Napier", Route: RouteOffline},
		{ID: "c", Name: "Tin", Home: "Red Tin Housey", Route: RouteCloud, IP: "192.168.1.9"},
		{ID: "d", Name: "New", Home: "Napier", IP: "10.3.1.4"},
		{ID: "e", Name: "Bare", Home: "Napier"},
	}
	AbsorbScan(devices, map[string]Found{})
	if devices[0].Route != RouteLAN || devices[0].IP != "10.3.1.9" {
		t.Fatalf("stored lan: %+v", devices[0])
	}
	if devices[1].Route != RouteOffline {
		t.Fatalf("stored offline: %+v", devices[1])
	}
	if devices[2].Route != RouteCloud || devices[2].IP != "192.168.1.9" {
		t.Fatalf("stored cloud: %+v", devices[2])
	}
	if devices[3].Route != RouteLAN || devices[3].IP != "10.3.1.4" {
		t.Fatalf("unstamped with an address: %+v", devices[3])
	}
	if devices[4].Route != "" {
		t.Fatalf("unstamped with no address: %+v", devices[4])
	}
}

func TestAbsorbScanTXTAnswers(t *testing.T) {
	devices := []Device{
		{ID: "a", Name: "Bedroom", Home: "Napier", Route: RouteLAN, IP: "10.3.1.9", Port: 8081},
		{ID: "b", Name: "Hall", Home: "Napier"},
		{ID: "c", Name: "Tin", Home: "Red Tin Housey", Route: RouteLAN, IP: "192.168.1.9"},
	}
	AbsorbScan(devices, map[string]Found{
		"a": {Raw: "txt"},
	})
	if devices[0].Route != RouteLAN || devices[0].IP != "10.3.1.9" {
		t.Fatalf("txt-only answer: %+v", devices[0])
	}
	if devices[1].Route != RouteOffline {
		t.Fatalf("same home, no address: %+v", devices[1])
	}
	if devices[2].Route != RouteCloud || devices[2].IP != "192.168.1.9" {
		t.Fatalf("other home: %+v", devices[2])
	}
	srv := []Device{
		{ID: "a", Name: "Bedroom", Home: "Napier", Route: RouteLAN, IP: "10.3.1.9", Port: 8081},
		{ID: "b", Name: "Hall", Home: "Napier"},
		{ID: "c", Name: "Tin", Home: "Red Tin Housey", Route: RouteLAN, IP: "192.168.1.9"},
	}
	AbsorbScan(srv, map[string]Found{
		"a": {Port: 8082},
	})
	if srv[0].Route != RouteLAN || srv[0].IP != "10.3.1.9" || srv[0].Port != 8082 {
		t.Fatalf("srv-only answer: %+v", srv[0])
	}
	if srv[1].Route != RouteOffline {
		t.Fatalf("srv sibling with no address: %+v", srv[1])
	}
	if srv[2].Route != RouteCloud || srv[2].IP != "192.168.1.9" {
		t.Fatalf("srv other home: %+v", srv[2])
	}
}

func TestCommands(t *testing.T) {
	light := Device{Name: "Bedroom", Route: RouteLAN, Channels: 1, Traits: []string{"switch", "light"}}
	got := light.Commands()
	if len(got) != 3 || got[0].Name != "on" || got[0].Channel || got[2].Name != "white" {
		t.Fatalf("%+v", got)
	}
	multi := Device{Name: "Main Pump (New)", Route: RouteLAN, Channels: 1}
	if multi.Commands()[0].Name != "on" || multi.Commands()[0].Channel {
		t.Fatalf("%+v", multi.Commands())
	}
	four := Device{Name: "Strip", Route: RouteLAN, Channels: 4}
	if four.Commands()[0].Name != "on" || !four.Commands()[0].Channel {
		t.Fatalf("%+v", four.Commands())
	}
	if cmds := (Device{Name: "EnableIrregation", Route: RouteVirtual}).Commands(); cmds != nil {
		t.Fatalf("%v", cmds)
	}
	if cmds := (Device{Name: "R5 Bedroom", Route: RouteButton}).Commands(); cmds != nil {
		t.Fatalf("%v", cmds)
	}
	cloud := Device{Name: "Tin", Route: RouteCloud, Channels: 1}
	if len(cloud.Commands()) != 2 || cloud.Commands()[0].Name != "on" {
		t.Fatalf("cloud home should list on/off: %+v", cloud.Commands())
	}
}

func TestPayloadAndPath(t *testing.T) {
	one := Device{Name: "Bedroom", Channels: 1}
	b, err := json.Marshal(one.SwitchPayload(true, 1))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"switch":"on"}` || one.lanPath(one.SwitchPayload(true, 1)) != "switch" {
		t.Fatalf("body %s path %s", b, one.lanPath(one.SwitchPayload(true, 1)))
	}
	four := Device{Name: "Strip", Channels: 4}
	mini := Device{Name: "Outside", Channels: 1, UIID: 138}
	b, err = json.Marshal(mini.SwitchPayload(true, 3))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"switches":[{"switch":"on","outlet":0}]}` || mini.lanPath(mini.SwitchPayload(true, 3)) != "switches" {
		t.Fatalf("mini body %s path %s", b, mini.lanPath(mini.SwitchPayload(true, 3)))
	}
	b, err = json.Marshal(four.SwitchPayload(false, 0))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"switches":[{"switch":"off","outlet":0}]}` || four.lanPath(four.SwitchPayload(false, 0)) != "switches" {
		t.Fatalf("body %s path %s", b, four.lanPath(four.SwitchPayload(false, 0)))
	}
	b, err = json.Marshal(four.SwitchPayload(false, 1))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"switches":[{"switch":"off","outlet":1}]}` {
		t.Fatal(string(b))
	}
	powr := Device{Name: "River pump", Channels: 1, UIID: 190}
	b, err = json.Marshal(powr.SwitchPayload(true, 3))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"switches":[{"switch":"on","outlet":0}],"operSide":1}` || powr.lanPath(powr.SwitchPayload(true, 3)) != "switches" {
		t.Fatalf("powr body %s path %s", b, powr.lanPath(powr.SwitchPayload(true, 3)))
	}
	light := Device{Name: "Bedroom", Channels: 1, Traits: []string{"light"}}
	wp, err := light.WhitePayload(40, 0)
	if err != nil {
		t.Fatal(err)
	}
	if light.lanPath(wp) != "dimmable" {
		t.Fatal(light.lanPath(wp))
	}
	b, err = json.Marshal(wp)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"ltype":"white","white":{"br":40,"ct":0}}` {
		t.Fatal(string(b))
	}
	if _, err := light.WhitePayload(1, 0); err != nil {
		t.Fatal(err)
	}
	top, err := light.WhitePayload(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	b, err = json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"ltype":"white","white":{"br":100,"ct":100}}` {
		t.Fatal(string(b))
	}
	if _, err := (Device{Name: "Plug", Channels: 1}).WhitePayload(40, 80); err == nil || !strings.Contains(err.Error(), "brightness") {
		t.Fatal(err)
	}
	if _, err := light.WhitePayload(0, 10); err == nil || !strings.Contains(err.Error(), "brightness") {
		t.Fatal(err)
	}
	if _, err := light.WhitePayload(101, 10); err == nil || !strings.Contains(err.Error(), "brightness") {
		t.Fatal(err)
	}
	if _, err := light.WhitePayload(40, -1); err == nil || !strings.Contains(err.Error(), "warmth") {
		t.Fatal(err)
	}
	if _, err := light.WhitePayload(40, 101); err == nil || !strings.Contains(err.Error(), "warmth") {
		t.Fatal(err)
	}
}

func TestWithIP(t *testing.T) {
	off := Device{Name: "Kitchen", Route: RouteOffline}
	got := off.WithIP("10.3.1.20")
	if got.Route != RouteLAN || got.IP != "10.3.1.20" || got.Port != 8081 {
		t.Fatalf("%+v", got)
	}
	if off.Route != RouteOffline {
		t.Fatal("WithIP mutated the caller")
	}
	virt := Device{Name: "EnableIrregation", Route: RouteVirtual}
	if got := virt.WithIP("10.0.0.1"); got.Route != RouteVirtual || got.IP != "" {
		t.Fatalf("%+v", got)
	}
	btn := Device{Name: "R5 Bedroom", Route: RouteButton}
	if got := btn.WithIP("10.0.0.1"); got.Route != RouteButton || got.IP != "" {
		t.Fatalf("%+v", got)
	}
	cloud := Device{Name: "Tin", Route: RouteCloud, IP: "192.168.1.5"}
	got = cloud.WithIP("10.9.9.9")
	if got.Route != RouteCloud || got.IP != "192.168.1.5" {
		t.Fatalf("cloud home followed --ip: %+v", got)
	}
	got = cloud.WithIP("")
	if got.Route != RouteCloud || got.IP != "192.168.1.5" {
		t.Fatalf("missing --ip changed the route: %+v", got)
	}
	lan := Device{Name: "Bedroom", Route: RouteLAN, IP: "10.3.1.10", Port: 8081}
	got = lan.WithIP("10.3.1.50")
	if got.Route != RouteLAN || got.IP != "10.3.1.50" || got.Port != 8081 {
		t.Fatalf("%+v", got)
	}
}

func TestSendRoute(t *testing.T) {
	// A bad region fails in apiHost before any dial. A LAN or refused
	// route must not mention it, or the stamp fell through to the cloud.
	s := Store{Region: "nope", AT: "x", AppID: "y"}
	p := Payload{Switch: "on"}
	virt := Device{Name: "EnableIrregation", Route: RouteVirtual, Online: true, IP: "10.0.0.8", Key: "k"}
	if err := virt.Send(s, p); err == nil || !strings.Contains(err.Error(), "virtual switch") || strings.Contains(err.Error(), "region") {
		t.Fatal(err)
	}
	btn := Device{Name: "R5 Bedroom", Route: RouteButton, Online: true, IP: "10.0.0.8", Key: "k"}
	if err := btn.Send(s, p); err == nil || !strings.Contains(err.Error(), "scene button") || strings.Contains(err.Error(), "region") {
		t.Fatal(err)
	}
	off := Device{Name: "Kitchen", Route: RouteOffline, Online: true, Key: "k", Home: "Napier"}
	if err := off.Send(s, p); err == nil || !strings.Contains(err.Error(), "is offline") || strings.Contains(err.Error(), "region") {
		t.Fatal(err)
	}
	plain := Device{Name: "Bedroom", IP: "10.3.1.9", Key: "k", Online: true}
	if err := plain.Send(s, p); err == nil || !strings.Contains(err.Error(), "no route") || strings.Contains(err.Error(), "region") {
		t.Fatal(err)
	}
	missed := Device{Name: "Kitchen", Route: RouteLAN, Online: true, Key: "k", Home: "Napier"}
	err := missed.Send(s, p)
	if err == nil || strings.Contains(err.Error(), "region") || !strings.Contains(err.Error(), "not visible") {
		t.Fatal(err)
	}
	cloudOff := Device{Name: "Tin", Route: RouteCloud, Online: false, IP: "192.168.1.9", Key: "k"}
	if err := cloudOff.Send(s, p); err == nil || strings.Contains(err.Error(), "region") {
		t.Fatal(err)
	}
	cloud := Device{Name: "Tin", Route: RouteCloud, Online: true, IP: "192.168.1.9", Key: "k"}
	err = cloud.Send(s, p)
	if err == nil || !strings.Contains(err.Error(), "region") {
		t.Fatalf("cloud stamp did not use the cloud path: %v", err)
	}
}

func TestApplyAdvertised(t *testing.T) {
	d := Device{Switches: []string{"on", "on", "on", "on"}}
	ApplyAdvertised(&d, `{"switches":[{"switch":"off","outlet":2}]}`)
	if d.Switches[2] != "off" || d.Switches[0] != "on" {
		t.Fatalf("%v", d.Switches)
	}
	mini := Device{UIID: 138, Channels: 1, Switches: []string{"off"}}
	ApplyAdvertised(&mini, `{"switches":[{"switch":"on","outlet":0},{"switch":"on","outlet":1}]}`)
	if mini.Channels != 1 || len(mini.Switches) != 1 || mini.Switches[0] != "on" {
		t.Fatalf("%d %+v", mini.Channels, mini.Switches)
	}
}

func TestReadSensors(t *testing.T) {
	raw := `{
		"name": "River pump",
		"deviceid": "p",
		"productModel": "POWR320D",
		"extra": {"uiid": 190},
		"params": {
			"switches": [{"switch": "on", "outlet": 0}],
			"power": 1250,
			"voltage": 23000,
			"current": 100,
			"monthKwh": 2087
		}
	}`
	d, ok := deviceFromItem([]byte(raw))
	if !ok {
		t.Fatal("rejected")
	}
	m := d.Meter(0)
	if m.Watts == nil || *m.Watts != 12.5 || m.Volts == nil || *m.Volts != 230 || m.Amps == nil || *m.Amps != 1 {
		t.Fatalf("%+v", m)
	}
	if m.Wh == nil || *m.Wh != 20870 {
		t.Fatalf("wh %+v", m.Wh)
	}
	if d.Celsius != nil || d.Humidity != nil {
		t.Fatal("a meter is not a probe")
	}

	probe := `{
		"name": "Dehydrator",
		"deviceid": "t",
		"productModel": "THR320D",
		"extra": {"uiid": 181},
		"params": {"switch": "off", "currentTemperature": "70", "tempUnit": "1", "currentHumidity": "40"}
	}`
	p, ok := deviceFromItem([]byte(probe))
	if !ok {
		t.Fatal("probe rejected")
	}
	if p.Celsius == nil || *p.Celsius < 21.1 || *p.Celsius > 21.2 || p.Humidity == nil || *p.Humidity != 40 {
		t.Fatalf("celsius %v humidity %v", p.Celsius, p.Humidity)
	}
	if p.Temp != "70F" || p.Hum != "40%" {
		t.Fatalf("shown %q %q", p.Temp, p.Hum)
	}

	dual := Device{ID: "f", UIID: 126, Channels: 2, Switches: []string{"on", "off"}}
	ApplyAdvertised(&dual, `{"actPow_00":1150,"actPow_01":"200","voltage_00":23000,"current_00":100,"kwh_00":3.5,"power":9900}`)
	if dual.Switches[0] != "on" || dual.Switches[1] != "off" {
		t.Fatalf("switch changed %v", dual.Switches)
	}
	if g := dual.Meter(0); g.Watts == nil || *g.Watts != 11.5 || g.Volts == nil || *g.Volts != 230 || g.Wh == nil || *g.Wh != 3500 {
		t.Fatalf("outlet 0 %+v", g)
	}
	if g := dual.Meter(1); g.Watts == nil || *g.Watts != 2 || g.Wh != nil {
		t.Fatalf("outlet 1 %+v", g)
	}
}

func TestCopyReadingsKeepsTheSwitch(t *testing.T) {
	w := 9.0
	c := 18.0
	dst := []Device{{ID: "a", Switches: []string{"on"}, Meters: []Meter{{Watts: &w}}}}
	src := []Device{{ID: "a", Switches: []string{"off"}, Celsius: &c, Meters: []Meter{{Watts: &w}}}}
	fresh := 4.0
	src[0].Meters[0].Watts = &fresh
	CopyReadings(dst, src)
	if dst[0].Switches[0] != "on" {
		t.Fatalf("switch %v", dst[0].Switches)
	}
	if dst[0].Celsius == nil || *dst[0].Celsius != 18 || dst[0].Meter(0).Watts == nil || *dst[0].Meter(0).Watts != 4 {
		t.Fatalf("%+v", dst[0])
	}
}
