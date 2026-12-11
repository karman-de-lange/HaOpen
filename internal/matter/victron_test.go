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

	"keep/internal/reading"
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

	solar, house, grid, batW := 1125.0, 1144.0, 0.0, -509.0
	volts, amps := 54.7, -9.3
	soc, state := 100, 2
	warn, crit, okSev := reading.AlarmWarning, reading.AlarmCritical, reading.AlarmOK
	g.apply(reading.Update{ID: reading.IDSolar, Power: &reading.Power{Watts: &solar}})
	g.apply(reading.Update{ID: reading.IDHouse, Power: &reading.Power{Watts: &house}})
	g.apply(reading.Update{ID: reading.IDGrid, Power: &reading.Power{Watts: &grid}})
	g.apply(reading.Update{
		ID:      reading.IDBattery,
		Power:   &reading.Power{Watts: &batW, Volts: &volts, Amps: &amps},
		Battery: &reading.Battery{Percent: &soc, State: &state},
	})
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &okSev})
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
	if g.meters[2].MatterElectricalCurrent() != contract.WiredCurrentDC {
		t.Fatal("battery current is not DC")
	}
	if g.meters[0].MatterElectricalCurrent() != contract.WiredCurrentAC {
		t.Fatal("solar current is not AC")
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

	// Warning is not a critical alert. Only alarm (2) raises the tile.
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &warn})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("warning raised %d", got)
	}
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &crit, Power: &reading.Power{Watts: &solar}})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateCritical) {
		t.Fatalf("overload %d", got)
	}
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &okSev})
	g.apply(reading.Update{ID: reading.IDSolar, Power: &reading.Power{Watts: &solar}})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("cleared %d", got)
	}
	// A missed alarm register must not clear an alarm that is still true,
	// and a warning must not raise one. Warning does clear a real alarm:
	// the register is no longer alarm.
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &crit})
	g.apply(reading.Update{ID: reading.IDSolar, Power: &reading.Power{Watts: &solar}})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateCritical) {
		t.Fatalf("blip cleared the alarm to %d", got)
	}
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &warn})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("warning left the alarm at %d", got)
	}
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &crit})
	g.apply(reading.Update{ID: reading.IDOverload})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateCritical) {
		t.Fatalf("unknown overload changed the alarm to %d", got)
	}
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &okSev})
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("alarm stayed at %d after the register cleared", got)
	}

	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &crit})
	g.apply(reading.Update{ID: reading.IDBattery, Power: &reading.Power{}})
	assertElectricalBlank(t, g.meters[2])
	st = g.battery.Get()
	if st.BatPercentRemaining == nil || *st.BatPercentRemaining != 200 {
		t.Fatalf("blank cleared percent %v", st.BatPercentRemaining)
	}
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateCritical) {
		t.Fatalf("blank cleared the alarm to %d", got)
	}
	// One update names one id. The nil power is the battery tile; the
	// alarm change is the smoke tile. Neither may refill the blank watts.
	g.apply(reading.Update{ID: reading.IDBattery})
	g.apply(reading.Update{ID: reading.IDOverload, Alarm: &okSev})
	assertElectricalBlank(t, g.meters[2])
	if got := smokeState(t, smoke); got != uint8(smokedef.AlarmStateNormal) {
		t.Fatalf("alarm stayed %d", got)
	}
	g.apply(reading.Update{ID: reading.IDBattery, Power: &reading.Power{Watts: &batW, Volts: &volts, Amps: &amps}})
	if got := activeMilliWatts(t, g.meters[2]); got != -509000 {
		t.Fatalf("watts did not return: %d", got)
	}
	g.apply(reading.Update{ID: reading.IDBattery})
	if got := activeMilliWatts(t, g.meters[2]); got != -509000 {
		t.Fatalf("nil power cleared watts to %d", got)
	}

	charging := 1
	idle := 0
	pct150, pct99, pct50 := 150, 99, 50
	g.apply(reading.Update{ID: reading.IDBattery, Battery: &reading.Battery{Percent: &pct150, State: &charging}})
	st = g.battery.Get()
	if st.BatChargeState != psdef.BatChargeStateIsCharging || st.BatPercentRemaining == nil || *st.BatPercentRemaining != 200 {
		t.Fatalf("charging %v percent %v", st.BatChargeState, st.BatPercentRemaining)
	}
	g.apply(reading.Update{ID: reading.IDBattery, Battery: &reading.Battery{Percent: &pct99, State: &idle}})
	st = g.battery.Get()
	if st.BatChargeState != psdef.BatChargeStateIsAtFullCharge {
		t.Fatalf("full %v", st.BatChargeState)
	}
	g.apply(reading.Update{ID: reading.IDBattery, Battery: &reading.Battery{Percent: &pct50, State: &idle}})
	st = g.battery.Get()
	if st.BatChargeState != psdef.BatChargeStateIsNotCharging || st.BatPercentRemaining == nil || *st.BatPercentRemaining != 100 {
		t.Fatalf("idle %v percent %v", st.BatChargeState, st.BatPercentRemaining)
	}
	if got := activeMilliWatts(t, g.meters[2]); got != -509000 {
		t.Fatalf("charge update cleared watts to %d", got)
	}
}

func assertElectricalBlank(t *testing.T, m *gxMeter) {
	t.Helper()
	if _, ok := m.ActivePower(); ok {
		t.Fatal("active power still ok")
	}
	if _, ok := m.Voltage(); ok {
		t.Fatal("voltage still ok")
	}
	if _, ok := m.Current(); ok {
		t.Fatal("current still ok")
	}
	for _, srv := range plugMeters(m, contract.MeasurementContext{}) {
		if srv.MatterDescribe().ID != epmdef.ClusterID {
			continue
		}
		for _, pair := range []struct {
			name string
			read func() (any, bool)
		}{
			{"power", func() (any, bool) {
				return srv.MatterRead(context.Background(), epmdef.AttrActivePower)
			}},
			{"voltage", func() (any, bool) {
				return srv.MatterRead(context.Background(), epmdef.AttrVoltage)
			}},
			{"current", func() (any, bool) {
				return srv.MatterRead(context.Background(), epmdef.AttrActiveCurrent)
			}},
		} {
			v, ok := pair.read()
			if !ok || v != nil {
				t.Fatalf("%s (%v, %v), want null", pair.name, v, ok)
			}
		}
		return
	}
	t.Fatal("no power cluster")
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
