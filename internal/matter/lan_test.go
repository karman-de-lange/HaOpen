package matter

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"thingfabric.dev/go-fabric/cluster/levelcontrol"
	colorcontroldef "thingfabric.dev/go-fabric/cluster/spec/colorcontrol"
	levelcontroldef "thingfabric.dev/go-fabric/cluster/spec/levelcontrol"
	"thingfabric.dev/go-fabric/contract"
	"thingfabric.dev/go-fabric/device"

	"keep/internal/ewelink"
	"keep/internal/reading"
)

func TestLANAdvertisementReachesHome(t *testing.T) {
	dev := ewelink.Device{
		ID: "p", Name: "Plug", UIID: 190, Key: "k",
		Route: ewelink.RouteCloud, Channels: 1,
		Traits:   []string{"switch", "power", "temperature"},
		Switches: []string{"off"},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/0", Name: "Plug", Vendor: "Sonoff", Outlet: 0, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/temp", Name: "Plug temperature", Vendor: "Sonoff", Kind: kindTemp, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	var powerN, climateN int
	b.meters[0].OnMatterValueChanged(func() { powerN++ })
	b.probes[0].OnMatterValueChanged(func() { climateN++ })

	plain := `{"switch":"on","power":200,"currentTemperature":"21.5"}`
	found := ewelink.Found{IP: "10.3.1.118", Port: 8081, Raw: "body", IV: "iv"}
	b.deliver(b.absorbPlain("p", found, plain))

	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatalf("switch home %v store %v", b.switches[0].srv.OnOff(), b.store.Devices[0].Switches)
	}
	watts := b.store.Devices[0].Meter(0).Watts
	if watts == nil || *watts != 2 {
		t.Fatalf("watts %v", watts)
	}
	if powerN != 1 {
		t.Fatalf("power notifications %d", powerN)
	}
	celsius := b.store.Devices[0].Celsius
	if celsius == nil || *celsius != 21.5 || climateN != 1 {
		t.Fatalf("celsius %v notifications %d", celsius, climateN)
	}
	if b.store.Devices[0].Route != ewelink.RouteLAN || b.store.Devices[0].IP != "10.3.1.118" {
		t.Fatalf("route %s %s", b.store.Devices[0].Route, b.store.Devices[0].IP)
	}
	got := b.latest["p"]
	if got.Switch == nil || !*got.Switch || got.Power == nil || got.Power.Watts == nil || *got.Power.Watts != 2 {
		t.Fatalf("latest switch %v power %v", got.Switch, got.Power)
	}
	if got.Climate == nil || got.Climate.Celsius == nil || *got.Climate.Celsius != 21.5 {
		t.Fatalf("latest climate %v", got.Climate)
	}

	again := b.absorbPlain("p", found, plain)
	if len(again) != 0 {
		t.Fatalf("repeat %+v", again)
	}

	b.holdSwitch("p")
	b.deliver(b.absorbPlain("p", ewelink.Found{IP: "10.3.1.118", Port: 8081, Raw: "off", IV: "iv2"}, `{"switch":"off"}`))
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatal("a lan advert undid a home tap")
	}
	if got := b.latest["p"]; got.Switch == nil || !*got.Switch {
		t.Fatal("quiet window stored the ignored switch")
	}

	button := ewelink.Device{ID: "btn", Route: ewelink.RouteButton}
	b.store.Devices = append(b.store.Devices, button)
	b.absorbPlain("btn", ewelink.Found{IP: "10.3.1.9", Port: 8081}, "")
	if b.store.Devices[1].Route != ewelink.RouteButton || b.store.Devices[1].IP != "" {
		t.Fatalf("button %s %s", b.store.Devices[1].Route, b.store.Devices[1].IP)
	}
}

func TestOlderSequenceDoesNotRewindTheLight(t *testing.T) {
	dev := ewelink.Device{
		ID: "bed", Name: "Bedroom", Key: "k",
		Route: ewelink.RouteLAN, IP: "10.3.1.100", Port: 8081,
		Channels: 1, Switches: []string{"off"},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "bed/0", Name: "Bedroom", Vendor: "Sonoff", Outlet: 0, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	on := ewelink.Found{IP: "10.3.1.100", Port: 8081, Raw: "on", IV: "1", Seq: 191}
	b.deliver(b.absorbPlain("bed", on, `{"switch":"on"}`))
	if !b.switches[0].srv.OnOff() {
		t.Fatal("newer status did not turn the tile on")
	}
	stale := ewelink.Found{IP: "10.3.1.100", Port: 8081, Raw: "off", IV: "0", Seq: 190}
	again := b.absorbPlain("bed", stale, `{"switch":"off"}`)
	if len(again) != 0 || !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatalf("older status rewound the tile: %+v store %v", again, b.store.Devices[0].Switches)
	}
	b.lanAt["bed"] = time.Now().Add(-seqHold - time.Second)
	b.deliver(b.absorbPlain("bed", ewelink.Found{IP: "10.3.1.100", Port: 8081, Raw: "reset", IV: "2", Seq: 1}, `{"switch":"off"}`))
	if b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "off" {
		t.Fatal("a restarted counter was ignored")
	}
}

func TestCloudLeavesAFreshLANReading(t *testing.T) {
	w := 2.0
	other := 1.0
	dev := ewelink.Device{
		ID: "p", Name: "Plug", Switches: []string{"on"},
		Meters: []ewelink.Meter{{Watts: &w}},
	}
	quiet := ewelink.Device{
		ID: "q", Name: "Other", Switches: []string{"off"},
		Meters: []ewelink.Meter{{Watts: &other}},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev, quiet}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/0", Name: "Plug", Vendor: "Sonoff", Outlet: 0, On: true, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "q/0", Name: "Other", Vendor: "Sonoff", Outlet: 0, Device: quiet,
	}); err != nil {
		t.Fatal(err)
	}
	b.touchLAN("p")

	cloudW := 9.0
	cloudQ := 4.0
	b.takeCloud([]ewelink.Device{
		{ID: "p", Switches: []string{"off"}, Meters: []ewelink.Meter{{Watts: &cloudW}}},
		{ID: "q", Switches: []string{"on"}, Meters: []ewelink.Meter{{Watts: &cloudQ}}},
	})
	if got := b.store.Devices[0].Meter(0).Watts; got == nil || *got != 2 {
		t.Fatalf("fresh watts %v", got)
	}
	if b.store.Devices[0].Switches[0] != "on" || !b.switches[0].srv.OnOff() {
		t.Fatalf("fresh switch store %v home %v", b.store.Devices[0].Switches, b.switches[0].srv.OnOff())
	}
	if got := b.store.Devices[1].Meter(0).Watts; got == nil || *got != 4 {
		t.Fatalf("cloud watts %v", got)
	}
	if b.store.Devices[1].Switches[0] != "on" || !b.switches[1].srv.OnOff() {
		t.Fatalf("cloud switch store %v home %v", b.store.Devices[1].Switches, b.switches[1].srv.OnOff())
	}

	b.lanAt["p"] = time.Now().Add(-lanFreshFor)
	b.takeCloud([]ewelink.Device{
		{ID: "p", Switches: []string{"off"}, Meters: []ewelink.Meter{{Watts: &cloudW}}},
	})
	if got := b.store.Devices[0].Meter(0).Watts; got == nil || *got != 9 {
		t.Fatalf("stale watts %v", got)
	}
	if b.store.Devices[0].Switches[0] != "off" || b.switches[0].srv.OnOff() {
		t.Fatalf("stale switch store %v home %v", b.store.Devices[0].Switches, b.switches[0].srv.OnOff())
	}
}

func TestStaleCloudDoesNotReplaceALANReading(t *testing.T) {
	dev := ewelink.Device{
		ID: "p", Name: "Plug", UIID: 190, Key: "k",
		Route: ewelink.RouteCloud, Channels: 1,
		Traits:   []string{"switch", "power"},
		Switches: []string{"off"},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/0", Name: "Plug", Vendor: "Sonoff", Outlet: 0, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	cloudW := 9.0
	batch := b.cloudUpdates([]ewelink.Device{{
		ID: "p", Switches: []string{"off"},
		Meters: []ewelink.Meter{{Watts: &cloudW}},
	}})
	if len(batch) == 0 {
		t.Fatal("no cloud batch")
	}
	b.deliver(b.absorbPlain("p", ewelink.Found{IP: "10.3.1.118", Port: 8081, Raw: "lan", IV: "iv"}, `{"switch":"on","power":200}`))
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatal("lan switch")
	}
	b.applyReadings(batch)
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatalf("stale cloud undid the switch store %v home %v", b.store.Devices[0].Switches, b.switches[0].srv.OnOff())
	}
	got := b.latest["p"]
	if got.Switch == nil || !*got.Switch {
		t.Fatalf("latest switch %v", got.Switch)
	}
	if got.Power == nil || got.Power.Watts == nil || *got.Power.Watts != 2 {
		t.Fatalf("latest power %v", got.Power)
	}
}

func TestStaleCloudDrawsPowerTheSwitchAdvertLeftAlone(t *testing.T) {
	old := 1.0
	dev := ewelink.Device{
		ID: "p", Name: "Plug", UIID: 190, Key: "k",
		Route: ewelink.RouteCloud, Channels: 1,
		Traits:   []string{"switch", "power"},
		Switches: []string{"off"},
		Meters:   []ewelink.Meter{{Watts: &old}},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/0", Name: "Plug", Vendor: "Sonoff", Outlet: 0, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	var powerN int
	b.meters[0].OnMatterValueChanged(func() { powerN++ })
	cloudW := 9.0
	batch := b.cloudUpdates([]ewelink.Device{{
		ID: "p", Switches: []string{"off"},
		Meters: []ewelink.Meter{{Watts: &cloudW}},
	}})
	if powerN != 0 {
		t.Fatalf("cloud copy poked %d", powerN)
	}
	b.deliver(b.absorbPlain("p", ewelink.Found{IP: "10.3.1.118", Port: 8081, Raw: "sw", IV: "iv"}, `{"switch":"on"}`))
	if powerN != 0 {
		t.Fatalf("switch advert poked power %d", powerN)
	}
	if !b.switches[0].srv.OnOff() {
		t.Fatal("lan switch")
	}
	b.applyReadings(batch)
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatalf("stale cloud undid the switch store %v home %v", b.store.Devices[0].Switches, b.switches[0].srv.OnOff())
	}
	if powerN != 1 {
		t.Fatalf("power notifications %d", powerN)
	}
	if got, ok := b.meters[0].ActivePower(); !ok || got != 9 {
		t.Fatalf("tile watts %v %v", got, ok)
	}
	got := b.latest["p"]
	if got.Switch == nil || !*got.Switch {
		t.Fatalf("latest switch %v", got.Switch)
	}
	if got.Power == nil || got.Power.Watts == nil || *got.Power.Watts != 9 {
		t.Fatalf("latest power %v", got.Power)
	}
}

func TestStaleCloudDrawsPowerAfterARepeatAdvert(t *testing.T) {
	old := 1.0
	dev := ewelink.Device{
		ID: "p", Name: "Plug", UIID: 190, Key: "k",
		Route: ewelink.RouteCloud, Channels: 1,
		Traits:   []string{"switch", "power"},
		Switches: []string{"off"},
		Meters:   []ewelink.Meter{{Watts: &old}},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/0", Name: "Plug", Vendor: "Sonoff", Outlet: 0, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	var powerN int
	b.meters[0].OnMatterValueChanged(func() { powerN++ })
	found := ewelink.Found{IP: "10.3.1.118", Port: 8081, Raw: "body", IV: "iv"}
	b.deliver(b.absorbPlain("p", found, `{"switch":"on","power":200}`))
	if !b.switches[0].srv.OnOff() || powerN != 1 {
		t.Fatalf("lan home %v pokes %d", b.switches[0].srv.OnOff(), powerN)
	}
	b.lanAt["p"] = time.Now().Add(-lanFreshFor - time.Second)
	cloudW := 9.0
	batch := b.cloudUpdates([]ewelink.Device{{
		ID: "p", Switches: []string{"off"},
		Meters: []ewelink.Meter{{Watts: &cloudW}},
	}})
	again := b.absorbPlain("p", found, `{"switch":"on","power":200}`)
	if len(again) != 0 {
		t.Fatalf("repeat %+v", again)
	}
	b.applyReadings(batch)
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatalf("repeat let the cloud switch through store %v home %v", b.store.Devices[0].Switches, b.switches[0].srv.OnOff())
	}
	if powerN != 2 {
		t.Fatalf("power notifications %d", powerN)
	}
	if got, ok := b.meters[0].ActivePower(); !ok || got != 9 {
		t.Fatalf("tile watts %v %v", got, ok)
	}
	got := b.latest["p"]
	if got.Switch == nil || !*got.Switch {
		t.Fatalf("latest switch %v", got.Switch)
	}
	if got.Power == nil || got.Power.Watts == nil || *got.Power.Watts != 9 {
		t.Fatalf("latest power %v", got.Power)
	}
}

func TestStaleCloudLevelWaitsForTheSlider(t *testing.T) {
	br, ct := 40, 10
	dev := ewelink.Device{
		ID: "bed", Name: "Bedroom", UIID: 135,
		Route: ewelink.RouteCloud, Channels: 1, Traits: []string{"light"},
		Switches: []string{"on"}, Brightness: &br, Warmth: &ct,
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "bed/0", Name: "Bedroom", Vendor: "Sonoff", Outlet: 0, On: true, Light: true, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	b.applyReading(reading.Update{ID: "bed", Level: &reading.Level{Brightness: &br, Warmth: &ct}})
	cloudBr, cloudCt := 5, 80
	batch := b.cloudUpdates([]ewelink.Device{{
		ID: "bed", Switches: []string{"on"},
		Brightness: &cloudBr, Warmth: &cloudCt,
	}})
	if len(batch) == 0 {
		t.Fatal("no cloud level")
	}
	b.touchLAN("bed")
	order := b.deviceOrder("bed")
	order.Lock()
	b.applyReadings(batch)
	if b.lights[0].bulb.br != 40 || b.lights[0].bulb.ct != 10 {
		t.Fatalf("slider moved during the command %d %d", b.lights[0].bulb.br, b.lights[0].bulb.ct)
	}
	got := b.latest["bed"]
	if got.Level == nil || got.Level.Brightness == nil || *got.Level.Brightness != 40 || got.Level.Warmth == nil || *got.Level.Warmth != 10 {
		t.Fatalf("busy command stored the cloud level %v", got.Level)
	}
	order.Unlock()
	b.applyReadings(batch)
	if b.lights[0].bulb.br != 5 || b.lights[0].bulb.ct != 80 {
		t.Fatalf("slider after the command %d %d", b.lights[0].bulb.br, b.lights[0].bulb.ct)
	}
	got = b.latest["bed"]
	if got.Level == nil || got.Level.Brightness == nil || *got.Level.Brightness != 5 || got.Level.Warmth == nil || *got.Level.Warmth != 80 {
		t.Fatalf("latest after the command %v", got.Level)
	}
}

func TestLatestMergeLeavesUnsetFields(t *testing.T) {
	on := true
	w := 2.0
	c := 21.5
	dev := ewelink.Device{
		ID: "p", Name: "Plug", UIID: 190, Channels: 1,
		Switches: []string{"on"},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	if _, err := openAccessory(context.Background(), b, accessory{
		Key: "p/0", Name: "Plug", Vendor: "Sonoff", Outlet: 0, On: true, Device: dev,
	}); err != nil {
		t.Fatal(err)
	}
	b.applyReading(reading.Update{
		ID:      "p",
		Switch:  &on,
		Power:   &reading.Power{Watts: &w},
		Climate: &reading.Climate{Celsius: &c},
	})
	full := b.latest["p"]
	if full.Switch == nil || full.Power == nil || full.Climate == nil {
		t.Fatalf("full %+v", full)
	}
	off := false
	b.applyReading(reading.Update{ID: "p", Switch: &off})
	got := b.latest["p"]
	if got.Power != full.Power || got.Climate != full.Climate {
		t.Fatal("partial switch replaced power or climate")
	}
	if got.Switch == nil || *got.Switch || b.switches[0].srv.OnOff() {
		t.Fatal("switch was not stored")
	}
	sw := got.Switch
	w2 := 5.0
	b.applyReading(reading.Update{ID: "p", Power: &reading.Power{Watts: &w2}})
	got = b.latest["p"]
	if got.Switch != sw || got.Climate != full.Climate {
		t.Fatal("partial power replaced switch or climate")
	}
	if got.Power == nil || got.Power.Watts == nil || *got.Power.Watts != 5 {
		t.Fatalf("power %v", got.Power)
	}
	b.applyReading(reading.Update{ID: "p", Switch: &on})
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatal("did not turn back on")
	}
	held := b.latest["p"].Switch
	b.applyReading(reading.Update{ID: "p", Power: &reading.Power{Watts: &w2}})
	if b.latest["p"].Switch != held {
		t.Fatal("nil switch replaced the stored switch")
	}
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatal("nil switch adopted off")
	}
	b.applyReading(reading.Update{ID: "gang", Outlet: 0, Switch: &on})
	b.applyReading(reading.Update{ID: "gang", Outlet: 1, Switch: &off})
	if g := b.latest["gang"]; g.Switch == nil || !*g.Switch || g.Outlet != 0 {
		t.Fatalf("outlet 0 %+v", g)
	}
	if g := b.latest["gang/1"]; g.Switch == nil || *g.Switch || g.Outlet != 1 {
		t.Fatalf("outlet 1 %+v", g)
	}
	if _, ok := b.latest["gang/0"]; ok {
		t.Fatal("outlet 0 stored under gang/0")
	}
}

func TestLANCommandUsesThePlug(t *testing.T) {
	t.Chdir(t.TempDir())
	const key = "test-device-key"
	gotPath := make(chan string, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath <- r.URL.Path
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":0}`))
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	dev := ewelink.Device{
		ID: "p", Name: "River pump", UIID: 190, Key: key,
		Route: ewelink.RouteCloud, Channels: 1, Switches: []string{"off"},
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	b.absorbPlain("p", ewelink.Found{IP: host, Port: port}, "")
	if err := b.turn(context.Background(), "River pump", dev, 0, true); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-gotPath:
		if path != "/zeroconf/switches" {
			t.Fatalf("path %s", path)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the plug was not asked")
	}
	if b.store.Devices[0].Route != ewelink.RouteLAN || b.store.Devices[0].Switches[0] != "on" {
		t.Fatalf("after command %+v", b.store.Devices[0])
	}
}

func TestWebBrightnessReachesHome(t *testing.T) {
	hits := make(chan string, 4)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hits <- r.URL.Path:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":0}`))
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	noCommand := func() {
		t.Helper()
		select {
		case path := <-hits:
			t.Fatalf("the bulb was commanded on %s", path)
		default:
		}
	}

	br, ct := 5, 0
	dev := ewelink.Device{
		ID: "bed", Name: "Bedroom", Key: "test-device-key", UIID: 135,
		Route: ewelink.RouteLAN, IP: host, Port: port,
		Channels: 1, Traits: []string{"light"},
		Switches: []string{"on"}, Brightness: &br, Warmth: &ct,
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{dev}}}
	d, err := openAccessory(context.Background(), b, accessory{
		Key: "bed/0", Name: "Bedroom", Vendor: "Sonoff", Outlet: 0, On: true, Light: true, Device: dev,
	})
	if err != nil {
		t.Fatal(err)
	}
	levelSrv, ok := d.Server(levelcontroldef.ClusterID).(*levelcontrol.Server)
	if !ok {
		t.Fatalf("level server %T", d.Server(levelcontroldef.ClusterID))
	}
	var notes, reports int
	stopNotes := levelSrv.OnMatterValueChanged(func() { notes++ })
	t.Cleanup(stopNotes)
	stopReports := levelSrv.OnAttributeChange(func(contract.Change) { reports++ })
	t.Cleanup(stopReports)

	found := func(raw string, seq int64) ewelink.Found {
		return ewelink.Found{IP: host, Port: port, Raw: raw, IV: "iv", Seq: seq}
	}
	plain := `{"switch":"on","ltype":"nightLight","nightLight":{"br":40,"ct":10},"white":{"br":5,"ct":0}}`
	b.deliver(b.absorbPlain("bed", found("bright", 191), plain))
	if got := currentLevel(t, d); got != brightnessToLevel(40) {
		t.Fatalf("level %d", got)
	}
	if notes != 1 || reports != 1 {
		t.Fatalf("notifications notes %d reports %d", notes, reports)
	}
	if got := colorcontroldef.Wrap(d.Server(colorcontroldef.ClusterID)).Get().ColorTemperatureMireds; got != warmthToMireds(10) {
		t.Fatalf("colour %d", got)
	}
	if !b.switches[0].srv.OnOff() {
		t.Fatal("the tile is off")
	}
	if brt, warm := storedLevel(t, b, "bed"); brt != 40 || warm != 10 {
		t.Fatalf("latest level %d %d", brt, warm)
	}
	noCommand()

	again := b.absorbPlain("bed", found("bright", 191), plain)
	if len(again) != 0 || notes != 1 {
		t.Fatalf("repeat notes %+v count %d", again, notes)
	}

	stale := b.absorbPlain("bed", found("old", 190), `{"ltype":"nightLight","nightLight":{"br":5,"ct":0}}`)
	if len(stale) != 0 || currentLevel(t, d) != brightnessToLevel(40) {
		t.Fatalf("older brightness rewound the slider: %+v", stale)
	}

	order := b.deviceOrder("bed")
	order.Lock()
	b.deliver(b.absorbPlain("bed", found("busy", 192), `{"ltype":"nightLight","nightLight":{"br":80,"ct":20}}`))
	order.Unlock()
	if currentLevel(t, d) != brightnessToLevel(40) || notes != 1 {
		t.Fatalf("a brightness advert arrived during a command, level %d notes %d", currentLevel(t, d), notes)
	}
	if brt, warm := storedLevel(t, b, "bed"); brt != 40 || warm != 10 {
		t.Fatalf("busy command stored level %d %d", brt, warm)
	}
	noCommand()

	b.deliver(b.absorbPlain("bed", found("after", 193), `{"ltype":"nightLight","nightLight":{"br":60,"ct":10}}`))
	if currentLevel(t, d) != brightnessToLevel(60) || notes != 2 {
		t.Fatalf("later brightness level %d notes %d", currentLevel(t, d), notes)
	}
	if brt, warm := storedLevel(t, b, "bed"); brt != 60 || warm != 10 {
		t.Fatalf("latest after the advert %d %d", brt, warm)
	}
	noCommand()

	b.holdSwitch("bed")
	b.deliver(b.absorbPlain("bed", found("quiet", 194), `{"ltype":"nightLight","nightLight":{"br":30,"ct":10}}`))
	if currentLevel(t, d) != brightnessToLevel(60) {
		t.Fatalf("quiet brightness moved the slider to %d", currentLevel(t, d))
	}
	if brt, warm := storedLevel(t, b, "bed"); brt != 60 || warm != 10 {
		t.Fatalf("quiet window stored level %d %d", brt, warm)
	}
	noCommand()

	b.quiet["bed"] = time.Now().Add(-time.Second)
	b.deliver(b.absorbPlain("bed", found("off", 195), `{"switch":"off","ltype":"nightLight","nightLight":{"br":45,"ct":15}}`))
	if currentLevel(t, d) != brightnessToLevel(45) {
		t.Fatalf("level after quiet %d", currentLevel(t, d))
	}
	if got := colorcontroldef.Wrap(d.Server(colorcontroldef.ClusterID)).Get().ColorTemperatureMireds; got != warmthToMireds(15) {
		t.Fatalf("colour after quiet %d", got)
	}
	if b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "off" {
		t.Fatal("on/off stopped following")
	}
	noCommand()
}

func TestCloudBrightnessReachesHome(t *testing.T) {
	bedBr, bedCt := 5, 0
	kitBr, kitCt := 20, 0
	bed := ewelink.Device{
		ID: "bed", Name: "Bedroom", Traits: []string{"light"},
		Switches: []string{"on"}, Brightness: &bedBr, Warmth: &bedCt,
	}
	kit := ewelink.Device{
		ID: "kit", Name: "Kitchen", Traits: []string{"light"},
		Switches: []string{"on"}, Brightness: &kitBr, Warmth: &kitCt,
	}
	b := &bridge{store: ewelink.Store{Devices: []ewelink.Device{bed, kit}}}
	bedDev, err := openAccessory(context.Background(), b, accessory{
		Key: "bed/0", Name: "Bedroom", Vendor: "Sonoff", Outlet: 0, On: true, Light: true, Device: bed,
	})
	if err != nil {
		t.Fatal(err)
	}
	kitDev, err := openAccessory(context.Background(), b, accessory{
		Key: "kit/0", Name: "Kitchen", Vendor: "Sonoff", Outlet: 0, On: true, Light: true, Device: kit,
	})
	if err != nil {
		t.Fatal(err)
	}
	levelSrv, ok := kitDev.Server(levelcontroldef.ClusterID).(*levelcontrol.Server)
	if !ok {
		t.Fatalf("level server %T", kitDev.Server(levelcontroldef.ClusterID))
	}
	var notes int
	stop := levelSrv.OnMatterValueChanged(func() { notes++ })
	t.Cleanup(stop)
	b.touchLAN("bed")

	cloudBedBr, cloudBedCt := 90, 90
	cloudKitBr, cloudKitCt := 70, 80
	b.takeCloud([]ewelink.Device{
		{ID: "bed", Switches: []string{"off"}, Brightness: &cloudBedBr, Warmth: &cloudBedCt},
		{ID: "kit", Switches: []string{"on"}, Brightness: &cloudKitBr, Warmth: &cloudKitCt},
	})
	if currentLevel(t, bedDev) != brightnessToLevel(5) || !b.switches[0].srv.OnOff() {
		t.Fatalf("fresh bedroom level %d on %v", currentLevel(t, bedDev), b.switches[0].srv.OnOff())
	}
	if got := b.store.Devices[0].Brightness; got == nil || *got != 5 {
		t.Fatalf("fresh bedroom store %v", got)
	}
	if currentLevel(t, kitDev) != brightnessToLevel(70) || notes != 1 {
		t.Fatalf("kitchen level %d notes %d", currentLevel(t, kitDev), notes)
	}
	if got := colorcontroldef.Wrap(kitDev.Server(colorcontroldef.ClusterID)).Get().ColorTemperatureMireds; got != warmthToMireds(80) {
		t.Fatalf("kitchen colour %d", got)
	}
}

func storedLevel(t *testing.T, b *bridge, id string) (int, int) {
	t.Helper()
	lv := b.latest[id].Level
	if lv == nil || lv.Brightness == nil || lv.Warmth == nil {
		t.Fatalf("latest level %v", lv)
	}
	return *lv.Brightness, *lv.Warmth
}

func currentLevel(t *testing.T, d *device.Device) uint8 {
	t.Helper()
	level := levelcontroldef.Wrap(d.Server(levelcontroldef.ClusterID)).Get().CurrentLevel
	if level == nil {
		t.Fatal("level missing")
	}
	return *level
}
