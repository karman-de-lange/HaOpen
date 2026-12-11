package matter

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	bdbidef "thingfabric.dev/go-fabric/cluster/spec/bridgeddevicebasicinformation"
	psdef "thingfabric.dev/go-fabric/cluster/spec/powersource"
	smokedef "thingfabric.dev/go-fabric/cluster/spec/smokecoalarm"
	"thingfabric.dev/go-fabric/contract"
	"thingfabric.dev/go-fabric/device"
	"thingfabric.dev/go-fabric/node"

	"keep/internal/victron"
)

const victronEvery = time.Second

// gx is the Victron GX as Home sees it. The meters share one poll.
// Tree topology is the plug meter's class, so a solar watt does not
// get painted onto every other tile.
type gx struct {
	meters  []*gxMeter
	devices []*device.Device
	alarm   *gxAlarm
	battery *psdef.Server

	mu       sync.Mutex
	down     bool
	seen     bool
	alarming bool
	pctOK    bool
	pct      uint8
	charge   psdef.BatChargeStateEnum
}

type gxKind uint8

const (
	gxSolar gxKind = iota
	gxHouse
	gxGrid
	gxBattery
)

// gxMeter is one watt tile. Current is milliamps. HasEnergy is false:
// the GX poll does not read a lifetime watt-hour counter.
type gxMeter struct {
	listeners
	mu   sync.Mutex
	kind gxKind
	snap victron.Snapshot
}

func (m *gxMeter) MatterMeasurementClass() contract.MeasurementClass { return plugClass }

func (m *gxMeter) MatterElectricalCurrent() contract.WiredCurrent {
	if m != nil && m.kind == gxBattery {
		return contract.WiredCurrentDC
	}
	return contract.WiredCurrentAC
}

func (m *gxMeter) MatterFloatValue() (float64, bool) { return m.ActivePower() }

func (m *gxMeter) snapshot() victron.Snapshot {
	if m == nil {
		return victron.Snapshot{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap
}

func (m *gxMeter) ActivePower() (float64, bool) {
	s := m.snapshot()
	switch m.kind {
	case gxSolar:
		return s.SolarW, s.SolarOK
	case gxHouse:
		return s.HouseW, s.HouseOK
	case gxGrid:
		return s.GridW, s.GridOK
	case gxBattery:
		return s.BatteryW, s.BatteryOK
	default:
		return 0, false
	}
}

func (m *gxMeter) Voltage() (float64, bool) {
	if m == nil || m.kind != gxBattery {
		return 0, false
	}
	s := m.snapshot()
	return s.Volts, s.VoltsOK
}

func (m *gxMeter) Current() (float64, bool) {
	if m == nil || m.kind != gxBattery {
		return 0, false
	}
	s := m.snapshot()
	if !s.AmpsOK {
		return 0, false
	}
	return s.Amps * 1000, true
}

func (m *gxMeter) Frequency() (float64, bool) { return 0, false }

func (m *gxMeter) Energy() (float64, bool) { return 0, false }

func (m *gxMeter) HasEnergy() bool { return false }

func (m *gxMeter) store(s victron.Snapshot) {
	if m == nil {
		return
	}
	m.mu.Lock()
	prev := m.snap
	m.snap = s
	m.mu.Unlock()
	if meterChanged(m.kind, prev, s) {
		m.poke()
	}
}

// meterChanged is this tile's own reading. A solar change must not mark
// the house tile dirty: Apple drops a burst of reports that share one
// moment.
func meterChanged(kind gxKind, a, b victron.Snapshot) bool {
	switch kind {
	case gxSolar:
		return a.SolarOK != b.SolarOK || a.SolarW != b.SolarW
	case gxHouse:
		return a.HouseOK != b.HouseOK || a.HouseW != b.HouseW
	case gxGrid:
		return a.GridOK != b.GridOK || a.GridW != b.GridW
	case gxBattery:
		return a.BatteryOK != b.BatteryOK || a.BatteryW != b.BatteryW ||
			a.VoltsOK != b.VoltsOK || a.Volts != b.Volts ||
			a.AmpsOK != b.AmpsOK || a.Amps != b.Amps
	default:
		return false
	}
}

func (m *gxMeter) clear() {
	if m == nil {
		return
	}
	m.mu.Lock()
	was := m.snap.SolarOK || m.snap.HouseOK || m.snap.GridOK || m.snap.BatteryOK
	m.snap = victron.Snapshot{}
	m.mu.Unlock()
	if was {
		m.poke()
	}
}

// gxAlarm is the inverter overload, shown as a smoke sensor because
// that is the alert Apple delivers through silent mode. It stays Normal
// until a read says the overload register is Alarm. A warning does not.
type gxAlarm struct {
	listeners
	mu    sync.Mutex
	state smokedef.AlarmStateEnum
}

func (a *gxAlarm) SmokeCOState() smokedef.State {
	if a == nil {
		return smokedef.State{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return smokedef.State{SmokeState: a.state}
}

// store returns whether the alarm changed, and whether it is now on.
func (a *gxAlarm) store(s victron.Snapshot) (changed, on bool) {
	if a == nil || !s.OverloadOK {
		return false, false
	}
	next := smokedef.AlarmStateNormal
	if s.Overload {
		next = smokedef.AlarmStateCritical
	}
	a.mu.Lock()
	changed = a.state != next
	a.state = next
	a.mu.Unlock()
	if changed {
		a.poke()
	}
	return changed, next == smokedef.AlarmStateCritical
}

// mount adds the GX tiles. Stable keys are fixed so a restart does not
// move the Sonoff endpoints. Nothing is read here, so a quiet GX still
// leaves the tiles in place.
func (g *gx) mount(ctx context.Context, n *node.Node) error {
	if g.alarm == nil {
		g.alarm = &gxAlarm{}
	}
	tiles := []struct {
		key, name, serial string
		kind              gxKind
		battery           bool
	}{
		{"victron/solar", "Solar", "victron-solar", gxSolar, false},
		{"victron/house", "House", "victron-house", gxHouse, false},
		{"victron/battery", "Battery", "victron-battery", gxBattery, true},
		{"victron/grid", "Grid", "victron-grid", gxGrid, false},
	}
	for _, tile := range tiles {
		m := &gxMeter{kind: tile.kind}
		decls := []device.Declaration{device.Measurement(m), victronInfo(tile.name, tile.serial)}
		if tile.battery {
			decls = append(decls, batteryPower())
		}
		d, err := device.NewElectricalSensor(ctx, victronOptions(tile.key, tile.name), decls...)
		if err != nil {
			return err
		}
		if tile.battery {
			g.battery = d.PowerSource()
		}
		if err := n.Aggregator().Add(ctx, d); err != nil {
			return err
		}
		g.meters = append(g.meters, m)
		g.devices = append(g.devices, d.Device)
	}
	alarm, err := device.NewSmokeCoAlarm(ctx, victronOptions("victron/overload", "Inverter overload"),
		smokedef.Declare{Features: smokedef.FeatureSmokeAlarm, StateSource: g.alarm},
		victronInfo("Inverter overload", "victron-overload"),
	)
	if err != nil {
		return err
	}
	// The smoke device type is composed with a power source. Without that
	// part the endpoint is incomplete and Home can ignore the alert.
	supply, err := device.NewPowerSource(ctx, victronOptions("victron/overload-supply", "Inverter overload"), wiredSupply())
	if err != nil {
		return err
	}
	if err := alarm.AddPart(supply.Device); err != nil {
		return err
	}
	g.devices = append(g.devices, alarm.Device)
	return n.Aggregator().Add(ctx, alarm)
}

func wiredSupply() psdef.Declare {
	order := uint8(1)
	status := psdef.PowerSourceStatusActive
	ac := psdef.WiredCurrentTypeAc
	return psdef.Declare{
		Features: psdef.FeatureWired,
		Initial: psdef.Patch{
			Order:            &order,
			Status:           &status,
			WiredCurrentType: &ac,
		},
	}
}

func victronOptions(key, name string) device.Options {
	return device.Options{
		StableKey: device.StringKey(key),
		Name:      name,
		Vendor:    "Victron",
		DeviceKey: device.KeyOf("victron"),
	}
}

func victronInfo(name, serial string) bdbidef.Declare {
	model := "GX"
	return bdbidef.Declare{Initial: bdbidef.Patch{
		ProductName:  &model,
		ProductLabel: &name,
		SerialNumber: &serial,
	}}
}

func batteryPower() psdef.Declare {
	order := uint8(0)
	needed := false
	unknown := psdef.BatChargeStateUnknown
	desc := "House battery"
	initial := psdef.Patch{
		Order:                &order,
		Description:          &desc,
		BatReplacementNeeded: &needed,
		BatChargeState:       &unknown,
	}
	// Naming the percent serves it. Null leaves it blank until the
	// first read, so Home does not show 0% at startup.
	initial.Null = append(initial.Null, psdef.AttrBatPercentRemaining)
	return psdef.Declare{
		Features: psdef.FeatureBattery | psdef.FeatureRechargeable,
		Initial:  initial,
	}
}

// run polls the GX until ctx ends. The first good read is printed.
// Later reads move the tiles. Three missed reads blank the watts and
// leave the overload as it was.
func (g *gx) run(ctx context.Context) {
	var client *victron.Client
	fails := 0
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		if client == nil {
			c, err := victron.Dial(ctx, victron.Addr)
			if err != nil {
				g.noteDown(err)
				if !sleep(ctx, victronEvery) {
					return
				}
				continue
			}
			client = c
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		snap, err := victron.Read(rctx, client)
		cancel()
		if snap.SolarOK || snap.HouseOK || snap.BatteryOK || snap.GridOK {
			g.apply(snap)
			fails = 0
		}
		if err != nil {
			_ = client.Close()
			client = nil
			g.noteDown(err)
			if !snap.SolarOK && !snap.HouseOK && !snap.BatteryOK && !snap.GridOK {
				fails++
				if fails >= 3 {
					g.blank()
				}
			}
			if !sleep(ctx, victronEvery) {
				return
			}
			continue
		}
		if !sleep(ctx, victronEvery) {
			return
		}
	}
}

func (g *gx) apply(s victron.Snapshot) {
	for _, m := range g.meters {
		m.store(s)
	}
	if changed, on := g.alarm.store(s); changed {
		g.mu.Lock()
		g.alarming = on
		g.mu.Unlock()
		if on {
			fmt.Println("inverter overload")
		} else {
			fmt.Println("inverter overload cleared")
		}
	}
	g.noteUp(s)
	if g.battery == nil || !s.SocOK {
		return
	}
	pct := s.Soc * 2
	if pct > 200 {
		pct = 200
	}
	percent := uint8(pct)
	charge := batteryCharge(s)
	g.mu.Lock()
	same := g.pctOK && g.pct == percent && g.charge == charge
	g.pct, g.charge, g.pctOK = percent, charge, true
	g.mu.Unlock()
	if same {
		return
	}
	if err := g.battery.Set(psdef.Patch{
		BatPercentRemaining: &percent,
		BatChargeState:      &charge,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "victron battery: %v\n", err)
	}
}

func batteryCharge(s victron.Snapshot) psdef.BatChargeStateEnum {
	if !s.StateOK {
		return psdef.BatChargeStateUnknown
	}
	switch s.State {
	case 1:
		return psdef.BatChargeStateIsCharging
	case 2:
		return psdef.BatChargeStateIsNotCharging
	default:
		if s.SocOK && s.Soc >= 99 {
			return psdef.BatChargeStateIsAtFullCharge
		}
		return psdef.BatChargeStateIsNotCharging
	}
}

func (g *gx) blank() {
	for _, m := range g.meters {
		m.clear()
	}
}

func (g *gx) noteDown(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.down {
		return
	}
	g.down = true
	fmt.Fprintf(os.Stderr, "victron: %v\n", err)
}

func (g *gx) noteUp(s victron.Snapshot) {
	g.mu.Lock()
	first := !g.seen
	wasDown := g.down
	g.seen = true
	g.down = false
	g.mu.Unlock()
	if wasDown && !first {
		fmt.Fprintln(os.Stderr, "victron: reading again")
	}
	if !first {
		return
	}
	fmt.Printf("victron solar %.0f W, house %.0f W, grid %.0f W, battery %.0f W", s.SolarW, s.HouseW, s.GridW, s.BatteryW)
	if s.SocOK {
		fmt.Printf(", %d%%", s.Soc)
	}
	fmt.Println()
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
