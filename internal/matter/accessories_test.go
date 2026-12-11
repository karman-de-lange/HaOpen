package matter

import (
	"testing"

	"haopen/internal/ewelink"
)

func TestAccessories(t *testing.T) {
	got := accessories([]ewelink.Device{
		{Name: "Bedroom", ID: "a1", Route: ewelink.RouteLAN, Channels: 1, Traits: []string{"light"}, Switches: []string{"on"}},
		{Name: "Outside", ID: "p4", Route: ewelink.RouteLAN, Channels: 4, Names: []string{"gate", "", "pond", "lamp"}, Switches: []string{"off", "on"}},
		{Name: "EnableIrregation", ID: "v", Route: ewelink.RouteVirtual},
		{Name: "R5 Bedroom", ID: "b", Route: ewelink.RouteButton, Channels: 6},
		{Name: "no id", Route: ewelink.RouteLAN},
	})
	if len(got) != 5 {
		t.Fatalf("got %d accessories", len(got))
	}
	if !got[0].Light || !got[0].On || got[0].Key != "a1/0" || got[0].Name != "Bedroom" || got[0].Vendor != "Sonoff" || got[0].Model != "Bedroom" || got[0].Serial != "a1" {
		t.Fatalf("light: %+v", got[0])
	}
	if got[1].Name != "gate" || got[1].On || got[1].Light || got[1].Key != "p4/0" || got[1].Serial != "p4-1" {
		t.Fatalf("ch1: %+v", got[1])
	}
	if got[2].Name != "Outside 2" || !got[2].On || got[2].Outlet != 1 {
		t.Fatalf("ch2: %+v", got[2])
	}
	if got[3].Name != "pond" || got[4].Name != "lamp" {
		t.Fatalf("names: %+v %+v", got[3], got[4])
	}
}

func TestSensorTiles(t *testing.T) {
	got := accessories([]ewelink.Device{
		{Name: "Dehydrator", ID: "t1", Route: ewelink.RouteLAN, Channels: 1, Traits: []string{"switch", "temperature", "humidity"}, Switches: []string{"off"}},
		{Name: "River pump", ID: "p1", Route: ewelink.RouteLAN, Channels: 1, Traits: []string{"switch", "power"}, Switches: []string{"on"}},
	})
	if len(got) != 4 {
		t.Fatalf("got %d accessories", len(got))
	}
	if got[0].Key != "t1/0" || got[0].Kind != kindPlug || got[0].Name != "Dehydrator" {
		t.Fatalf("plug %+v", got[0])
	}
	if got[1].Name != "Dehydrator temperature" || got[1].Key != "t1/temp" || got[1].Kind != kindTemp || got[1].Serial != "t1-t" {
		t.Fatalf("temp %+v", got[1])
	}
	if got[2].Name != "Dehydrator humidity" || got[2].Key != "t1/hum" || got[2].Kind != kindHum || got[2].Serial != "t1-h" {
		t.Fatalf("hum %+v", got[2])
	}
	if got[3].Key != "p1/0" || got[3].Kind != kindPlug || got[3].Name != "River pump" {
		t.Fatalf("meter %+v", got[3])
	}
}

func TestClipName(t *testing.T) {
	long := "abcdefghijklmnopqrstuvwxyz0123456789"
	if got := clipName(long); len(got) != 32 || got != long[:32] {
		t.Fatalf("%q", got)
	}
	if clipName("") != "device" {
		t.Fatal(clipName(""))
	}
}
