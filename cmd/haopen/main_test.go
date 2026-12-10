package main

import (
	"strings"
	"testing"

	"haopen/internal/ewelink"
)

func TestCommandLines(t *testing.T) {
	light := ewelink.Device{
		Name: "Bedroom", Route: ewelink.RouteLAN, Channels: 1,
		Traits: []string{"light"},
	}
	got := commandLines(light)
	if len(got) != 3 || got[2] != "  haopen Bedroom white <brightness 1-100> <warmth 0-255>" {
		t.Fatalf("%q", got)
	}
	pump := ewelink.Device{Name: "Main Pump (New)", Route: ewelink.RouteLAN, Channels: 1}
	if commandLines(pump)[0] != `  haopen "Main Pump (New)" on` {
		t.Fatal(commandLines(pump))
	}
	four := ewelink.Device{
		Name: "Outside", Route: ewelink.RouteLAN, Channels: 4,
		Names: []string{"a", "b", "c", "d"},
	}
	lines := commandLines(four)
	if lines[0] != "  haopen Outside on <1-4>" || lines[1] != "  haopen Outside off <1-4>" {
		t.Fatal(lines)
	}
	if len(lines) != 6 || lines[2] != "    1  a" {
		t.Fatal(lines)
	}
	virt := commandLines(ewelink.Device{Name: "EnableIrregation", Route: ewelink.RouteVirtual})
	if len(virt) != 1 || virt[0] != "EnableIrregation is a virtual switch in the eWeLink app" {
		t.Fatal(virt)
	}
	btn := commandLines(ewelink.Device{Name: "R5 Bedroom", Route: ewelink.RouteButton})
	if len(btn) != 1 || btn[0] != "R5 Bedroom is a scene button and has no on/off" {
		t.Fatal(btn)
	}
}

func TestUnavailableBeforeParse(t *testing.T) {
	btn := ewelink.Device{Name: "R5 Bedroom", Route: ewelink.RouteButton, Channels: 6}
	err := runSwitch(ewelink.Store{}, btn, true, nil)
	if err == nil || !strings.Contains(err.Error(), "scene button") || strings.Contains(err.Error(), "usage") {
		t.Fatal(err)
	}
	virt := ewelink.Device{Name: "EnableIrregation", Route: ewelink.RouteVirtual}
	err = runWhite(ewelink.Store{}, virt, []string{"40", "80"})
	if err == nil || !strings.Contains(err.Error(), "virtual switch") || strings.Contains(err.Error(), "brightness") {
		t.Fatal(err)
	}
}

func TestWhere(t *testing.T) {
	cases := []struct {
		d    ewelink.Device
		want string
	}{
		{ewelink.Device{Route: ewelink.RouteLAN, IP: "10.3.1.9"}, "lan 10.3.1.9:8081"},
		{ewelink.Device{Route: ewelink.RouteLAN}, "lan"},
		{ewelink.Device{Route: ewelink.RouteCloud, IP: "192.168.1.9"}, "cloud"},
		{ewelink.Device{Route: ewelink.RouteOffline, IP: "10.3.1.1"}, "offline"},
		{ewelink.Device{Route: ewelink.RouteButton, IP: "10.3.1.1"}, "button"},
		{ewelink.Device{Route: ewelink.RouteVirtual, IP: "10.3.1.1"}, "virtual"},
	}
	for _, tc := range cases {
		if got := where(tc.d); got != tc.want {
			t.Fatalf("%+v: got %q", tc.d.Route, got)
		}
	}
}
