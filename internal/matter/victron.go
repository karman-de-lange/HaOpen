package matter

import (
	"context"
	"fmt"
	"os"
	"sync"

	bdbidef "thingfabric.dev/go-fabric/cluster/spec/bridgeddevicebasicinformation"
	psdef "thingfabric.dev/go-fabric/cluster/spec/powersource"
	smokedef "thingfabric.dev/go-fabric/cluster/spec/smokecoalarm"
	"thingfabric.dev/go-fabric/contract"
	"thingfabric.dev/go-fabric/device"
	"thingfabric.dev/go-fabric/node"

	"keep/internal/reading"
)

// vxTiles is the GX as Home shows it. Serve prints these names.
// The supply part of the smoke tile is not its own row.
var vxTiles = []struct {
	id, name, serial string
	dc, battery      bool
	smoke            bool
}{
	{reading.IDSolar, "Solar", "victron-solar", false, false, false},
	{reading.IDHouse, "House", "victron-house", false, false, false},
	{reading.IDBattery, "Battery", "victron-battery", true, true, false},
	{reading.IDGrid, "Grid", "victron-grid", false, false, false},
	{reading.IDOverload, "Inverter overload", "victron-overload", false, false, true},
}

// gx is the Victron tiles. Each meter holds the one reading it serves.
// Tree topology is the plug meter's class, so a solar watt is not
// painted onto every other tile.
type gx struct {
	meters  []*gxMeter
	devices []*device.Device
	alarm   *gxAlarm
	battery *psdef.Server

	mu     sync.Mutex
	pctOK  bool
	pct    uint8
	charge psdef.BatChargeStateEnum
}

// gxMeter is one watt tile. Current is milliamps. HasEnergy is false:
// the GX poll does not read a lifetime watt-hour counter.
type gxMeter struct {
	listeners
	id string
	dc bool
	mu sync.Mutex
	// have is false until the first reading, including a blank one.
	have  bool
	power reading.Power
}

func (m *gxMeter) MatterMeasurementClass() contract.MeasurementClass { return plugClass }

func (m *gxMeter) MatterElectricalCurrent() contract.WiredCurrent {
	if m != nil && m.dc {
		return contract.WiredCurrentDC
	}
	return contract.WiredCurrentAC
}

func (m *gxMeter) MatterFloatValue() (float64, bool) { return m.ActivePower() }

func (m *gxMeter) snapshot() (reading.Power, bool) {
	if m == nil {
		return reading.Power{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.power, m.have
}

func (m *gxMeter) ActivePower() (float64, bool) {
	p, ok := m.snapshot()
	if !ok || p.Watts == nil {
		return 0, false
	}
	return *p.Watts, true
}

func (m *gxMeter) Voltage() (float64, bool) {
	p, ok := m.snapshot()
	if !ok || p.Volts == nil {
		return 0, false
	}
	return *p.Volts, true
}

func (m *gxMeter) Current() (float64, bool) {
	p, ok := m.snapshot()
	if !ok || p.Amps == nil {
		return 0, false
	}
	return *p.Amps * 1000, true
}

func (m *gxMeter) Frequency() (float64, bool) { return 0, false }

func (m *gxMeter) Energy() (float64, bool) { return 0, false }

func (m *gxMeter) HasEnergy() bool { return false }

// store replaces this tile's reading. A nil power is not in the update.
// A non-nil power with nil watts clears the number.
func (m *gxMeter) store(p *reading.Power) {
	if m == nil || p == nil {
		return
	}
	m.mu.Lock()
	changed := !m.have || !samePower(m.power, *p)
	m.power = *p
	m.have = true
	m.mu.Unlock()
	if changed {
		m.poke()
	}
}

func samePower(a, b reading.Power) bool {
	return sameFloat(a.Watts, b.Watts) && sameFloat(a.Volts, b.Volts) && sameFloat(a.Amps, b.Amps)
}

// gxAlarm is the inverter overload, shown as a smoke sensor because
// that is the alert Apple delivers through silent mode. It stays Normal
// until a read says alarm. Warning is not critical. The zero value is
// Normal, so a restart does not alarm before the first read.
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
// A nil severity is unknown and leaves the tile as it was.
func (a *gxAlarm) store(sev *reading.Alarm) (changed, on bool) {
	if a == nil || sev == nil {
		return false, false
	}
	next := smokedef.AlarmStateNormal
	if *sev == reading.AlarmCritical {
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
	for _, tile := range vxTiles {
		if tile.smoke {
			alarm, err := device.NewSmokeCoAlarm(ctx, victronOptions(tile.id, tile.name),
				smokedef.Declare{Features: smokedef.FeatureSmokeAlarm, StateSource: g.alarm},
				victronInfo(tile.name, tile.serial),
			)
			if err != nil {
				return err
			}
			// The smoke device type is composed with a power source. Without
			// that part the endpoint is incomplete and Home can ignore the alert.
			supply, err := device.NewPowerSource(ctx, victronOptions(tile.id+"-supply", tile.name), wiredSupply())
			if err != nil {
				return err
			}
			if err := alarm.AddPart(supply.Device); err != nil {
				return err
			}
			g.devices = append(g.devices, alarm.Device)
			if err := n.Aggregator().Add(ctx, alarm); err != nil {
				return err
			}
			continue
		}
		m := &gxMeter{id: tile.id, dc: tile.dc}
		decls := []device.Declaration{device.Measurement(m), victronInfo(tile.name, tile.serial)}
		if tile.battery {
			decls = append(decls, batteryPower())
		}
		d, err := device.NewElectricalSensor(ctx, victronOptions(tile.id, tile.name), decls...)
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
	return nil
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

// apply draws one reading onto the tile it names.
func (g *gx) apply(u reading.Update) {
	if g == nil {
		return
	}
	for _, m := range g.meters {
		if m != nil && m.id == u.ID {
			m.store(u.Power)
		}
	}
	if u.ID == reading.IDOverload {
		if changed, on := g.alarm.store(u.Alarm); changed {
			if on {
				fmt.Println("inverter overload")
			} else {
				fmt.Println("inverter overload cleared")
			}
		}
	}
	if u.ID == reading.IDBattery {
		g.setBattery(u.Battery)
	}
}

func (g *gx) setBattery(b *reading.Battery) {
	if g == nil || g.battery == nil || b == nil || b.Percent == nil {
		return
	}
	pct := *b.Percent * 2
	if pct > 200 {
		pct = 200
	}
	if pct < 0 {
		pct = 0
	}
	percent := uint8(pct)
	charge := chargeOf(b)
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

func chargeOf(b *reading.Battery) psdef.BatChargeStateEnum {
	if b == nil || b.State == nil {
		return psdef.BatChargeStateUnknown
	}
	switch *b.State {
	case 1:
		return psdef.BatChargeStateIsCharging
	case 2:
		return psdef.BatChargeStateIsNotCharging
	default:
		if b.Percent != nil && *b.Percent >= 99 {
			return psdef.BatChargeStateIsAtFullCharge
		}
		return psdef.BatChargeStateIsNotCharging
	}
}
