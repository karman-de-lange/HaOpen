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

	"haopen/internal/ewelink"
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

	again := b.absorbPlain("p", found, plain)
	if len(again.switches) != 0 || len(again.power) != 0 || len(again.climate) != 0 {
		t.Fatalf("repeat %+v", again)
	}

	b.holdSwitch("p")
	b.deliver(b.absorbPlain("p", ewelink.Found{IP: "10.3.1.118", Port: 8081, Raw: "off", IV: "iv2"}, `{"switch":"off"}`))
	if !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
		t.Fatal("a lan advert undid a home tap")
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
	if len(again.switches) != 0 || !b.switches[0].srv.OnOff() || b.store.Devices[0].Switches[0] != "on" {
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
