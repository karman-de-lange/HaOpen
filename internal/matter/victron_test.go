package matter

import (
	"context"
	"path/filepath"
	"testing"

	epmdef "thingfabric.dev/go-fabric/cluster/spec/electricalpowermeasurement"
	onoffdef "thingfabric.dev/go-fabric/cluster/spec/onoff"
	psdef "thingfabric.dev/go-fabric/cluster/spec/powersource"
	ptdef "thingfabric.dev/go-fabric/cluster/spec/powertopology"
	smokedef "thingfabric.dev/go-fabric/cluster/spec/smokecoalarm"
	"thingfabric.dev/go-fabric/contract"
	"thingfabric.dev/go-fabric/device"

	"keep/internal/victron"
)

func TestVictronTiles(t *testing.T) {
	ctx := context.Background()
	n, err := newHub(ctx, Identity{
		Passcode: 20202021, Discriminator: 3840, VendorID: testVendorID, ProductID: testProductID,
	}, filepath.Join(t.TempDir(), "fabric.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Stop(context.Background()) })
	g := &gx{}
	if err := g.mount(ctx, n); err != nil {
		t.Fatal(err)
	}
	if len(g.devices) != 5 || len(g.meters) != 4 {
		t.Fatalf("devices %d meters %d", len(g.devices), len(g.meters))
	}
	for i, d := range g.devices[:4] {
		if d.MatterDeviceType() != device.ElectricalSensorID {
			t.Fatalf("tile %d type %04x", i, d.MatterDeviceType())
		}
		if d.Server(onoffdef.ClusterID) != nil {
			t.Fatalf("tile %d has a switch", i)
		}
		// The power clusters are built when the endpoint is assembled.
		// The same builder the assembler calls is what keeps each tile's
		// watts on that tile.
		got, ok := topologyFeature(plugMeters(g.meters[i], contract.MeasurementContext{}))
		if !ok || got != uint32(ptdef.FeatureTreeTopology) {
			t.Fatalf("tile %d topology %v %v", i, got, ok)
		}
		if g.meters[i].HasEnergy() {
			t.Fatalf("tile %d carries energy", i)
		}
	}
	smoke := g.devices[4]
	if smoke.MatterDeviceType() != device.SmokeCoAlarmID {
		t.Fatalf("alarm type %04x", smoke.MatterDeviceType())
	}
	if len(smoke.Spec().Parts) != 1 || smoke.Spec().Parts[0].DeviceType != device.PowerSourceID {
		t.Fatalf("alarm parts %v", smoke.Spec().Parts)
	}
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("alarm starts at %d", got)
	}

	g.apply(victron.Snapshot{
		SolarW: 1125, SolarOK: true,
		HouseW: 1144, HouseOK: true,
		GridOK:   true,
		BatteryW: -509, BatteryOK: true,
		Volts: 54.7, VoltsOK: true,
		Amps: -9.3, AmpsOK: true,
		Soc: 100, SocOK: true,
		State: 2, StateOK: true,
		OverloadOK: true,
	})
	want := []int64{1125000, 1144000, -509000, 0}
	for i, w := range want {
		if got := activeMilliWatts(t, g.meters[i]); got != w {
			t.Fatalf("tile %d %d mW, want %d", i, got, w)
		}
	}
	if v, ok := g.meters[0].Voltage(); ok {
		t.Fatalf("solar volts %v", v)
	}
	if got, ok := g.meters[2].Current(); !ok || got != -9300 {
		t.Fatalf("battery current %v %v", got, ok)
	}
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("clear overload raised %d", got)
	}
	if g.battery == nil {
		t.Fatal("no battery percent")
	}
	st := g.battery.Get()
	if st.BatPercentRemaining == nil || *st.BatPercentRemaining != 200 {
		t.Fatalf("percent %v", st.BatPercentRemaining)
	}
	if st.BatChargeState != psdef.BatChargeStateIsNotCharging {
		t.Fatalf("charge %v", st.BatChargeState)
	}

	g.apply(victron.Snapshot{Overload: true, OverloadOK: true, SolarW: 1125, SolarOK: true})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateCritical) {
		t.Fatalf("overload %d", got)
	}
	g.apply(victron.Snapshot{OverloadOK: true, SolarOK: true})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("cleared %d", got)
	}
	// A missed alarm register must not clear an alarm that is still true,
	// and a warning must not raise one.
	g.apply(victron.Snapshot{Overload: true, OverloadOK: true})
	g.apply(victron.Snapshot{SolarOK: true})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateCritical) {
		t.Fatalf("blip cleared the alarm to %d", got)
	}
	g.apply(victron.Snapshot{OverloadOK: true})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("alarm stayed at %d after the register cleared", got)
	}
}

func activeMilliWatts(t *testing.T, m *gxMeter) int64 {
	t.Helper()
	for _, srv := range plugMeters(m, contract.MeasurementContext{}) {
		if srv.MatterDescribe().ID != epmdef.ClusterID {
			continue
		}
		v, ok := srv.MatterRead(context.Background(), epmdef.AttrActivePower)
		if !ok {
			t.Fatal("no active power")
		}
		n, ok := v.(int64)
		if !ok {
			t.Fatalf("power %T %v", v, v)
		}
		return n
	}
	t.Fatal("no power cluster")
	return 0
}

func smokeState(t *testing.T, d *device.Device) uint8 {
	t.Helper()
	v, ok := d.Server(smokedef.ClusterID).MatterRead(context.Background(), smokedef.AttrSmokeState)
	if !ok {
		t.Fatal("no smoke state")
	}
	n, ok := v.(uint8)
	if !ok {
		t.Fatalf("smoke %T %v", v, v)
	}
	return n
}
