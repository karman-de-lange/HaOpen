package matter

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"thingfabric.dev/go-fabric/contract"
	"thingfabric.dev/go-fabric/device"

	"keep/internal/ewelink"
	"keep/internal/reading"
)

const (
	// readingEvery is how often the cloud is asked for a device that has
	// not announced on the LAN recently. The power attributes themselves
	// will not report faster than once a second.
	readingEvery = 5 * time.Second
	// switchQuiet is how long a Home tap keeps an outside reading from
	// writing that device's switch back. The outside copy can still show
	// the old position after the plug has already moved.
	switchQuiet = 20 * time.Second
)

func openTemperature(ctx context.Context, b *bridge, a accessory) (*device.Device, error) {
	c := &climate{b: b, id: a.Device.ID, class: contract.MeasurementTemperature}
	d, err := device.NewTemperatureSensor(ctx, accessoryOptions(a), device.Measurement(c), basicInfo(a))
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.probes = append(b.probes, c)
	}
	return d.Device, nil
}

func openHumidity(ctx context.Context, b *bridge, a accessory) (*device.Device, error) {
	c := &climate{b: b, id: a.Device.ID, class: contract.MeasurementHumidity}
	d, err := device.NewHumiditySensor(ctx, accessoryOptions(a), device.Measurement(c), basicInfo(a))
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.probes = append(b.probes, c)
	}
	return d.Device, nil
}

// climate is one probe. Temperature is degrees Celsius. Humidity is
// percent relative humidity. The library scales both.
type climate struct {
	listeners
	b     *bridge
	id    string
	class contract.MeasurementClass
}

func (c *climate) MatterMeasurementClass() contract.MeasurementClass {
	if c == nil {
		return contract.MeasurementNone
	}
	return c.class
}

func (c *climate) MatterFloatValue() (float64, bool) {
	if c == nil || c.b == nil {
		return 0, false
	}
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	dev, ok := deviceByID(c.b.store.Devices, c.id)
	if !ok {
		return 0, false
	}
	v := dev.Celsius
	if c.class == contract.MeasurementHumidity {
		v = dev.Humidity
	}
	if v == nil {
		return 0, false
	}
	return *v, true
}

// listeners is the subscription list for one reading. poke calls them
// with no lock held: a callback may take the bridge lock, and a reading
// takes that lock.
type listeners struct {
	mu   sync.Mutex
	subs []func()
}

func (l *listeners) OnMatterValueChanged(cb func()) func() {
	if cb == nil {
		return func() {}
	}
	l.mu.Lock()
	l.subs = append(l.subs, cb)
	i := len(l.subs) - 1
	l.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			if i < len(l.subs) {
				l.subs[i] = nil
			}
			l.mu.Unlock()
		})
	}
}

func (l *listeners) poke() {
	l.mu.Lock()
	subs := slices.Clone(l.subs)
	l.mu.Unlock()
	for _, cb := range subs {
		if cb != nil {
			cb()
		}
	}
}

// plugMeter is one channel's electrical reading. Home reads it on the
// plug. Watts, volts and watt-hours are the ordinary units. Current is
// milliamps, which is the unit the power cluster expects.
type plugMeter struct {
	listeners
	b      *bridge
	id     string
	outlet int
	// hasEnergy is fixed at construction from a watt-hour reading. The
	// energy cluster cannot be added on a later poll.
	hasEnergy bool
}

func (m *plugMeter) reading() ewelink.Meter {
	if m == nil || m.b == nil {
		return ewelink.Meter{}
	}
	m.b.mu.Lock()
	defer m.b.mu.Unlock()
	dev, ok := deviceByID(m.b.store.Devices, m.id)
	if !ok {
		return ewelink.Meter{}
	}
	return dev.Meter(m.outlet)
}

func (m *plugMeter) MatterFloatValue() (float64, bool) {
	r := m.reading()
	if r.Watts == nil {
		return 0, false
	}
	return *r.Watts, true
}

func (m *plugMeter) ActivePower() (float64, bool) { return m.MatterFloatValue() }

func (m *plugMeter) Voltage() (float64, bool) {
	r := m.reading()
	if r.Volts == nil {
		return 0, false
	}
	return *r.Volts, true
}

func (m *plugMeter) Current() (float64, bool) {
	r := m.reading()
	if r.Amps == nil {
		return 0, false
	}
	return *r.Amps * 1000, true
}

func (m *plugMeter) Frequency() (float64, bool) { return 0, false }

func (m *plugMeter) Energy() (float64, bool) {
	r := m.reading()
	if r.Wh == nil {
		return 0, false
	}
	return *r.Wh, true
}

func (m *plugMeter) HasEnergy() bool { return m.hasEnergy }

func (b *bridge) watch(ctx context.Context, out chan<- reading.Update) {
	if b == nil || b.store.AT == "" {
		return
	}
	b.mu.Lock()
	idle := len(b.meters) == 0 && len(b.probes) == 0 && len(b.switches) == 0
	b.mu.Unlock()
	if idle {
		return
	}
	t := time.NewTicker(readingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !b.sendReadings(ctx, out, b.poll()) {
				return
			}
		}
	}
}

func (b *bridge) poll() []reading.Update {
	b.mu.Lock()
	snap := b.store
	// MergeAddresses copies each previous device while this runs unlocked.
	// Only the address fields are needed, and a switch write must not race that copy.
	snap.Devices = make([]ewelink.Device, len(b.store.Devices))
	for i, d := range b.store.Devices {
		snap.Devices[i] = ewelink.Device{ID: d.ID, IP: d.IP, Port: d.Port, Route: d.Route}
	}
	b.mu.Unlock()
	next, err := ewelink.RefreshDevices(snap)
	if err != nil {
		fmt.Fprintf(os.Stderr, "readings: %v\n", err)
		return nil
	}
	return b.cloudUpdates(next.Devices)
}

// takeCloud copies a cloud snapshot onto devices this subnet has not
// announced lately, then draws the changes. A failed refresh never
// reaches here, so a LAN reading stays while the internet is down.
func (b *bridge) takeCloud(fresh []ewelink.Device) {
	b.applyReadings(b.cloudUpdates(fresh))
}

// cloudUpdates copies a cloud snapshot onto devices this subnet has not
// announced lately. It does not touch Home; the readings channel does.
func (b *bridge) cloudUpdates(fresh []ewelink.Device) []reading.Update {
	b.mu.Lock()
	now := time.Now()
	taken := now
	kept := map[string]ewelink.Device{}
	before := map[string]storedLight{}
	for _, d := range b.store.Devices {
		if b.heardOnLAN(d.ID, now) {
			kept[d.ID] = cloneReadings(d)
			continue
		}
		before[d.ID] = storedLight{br: cloneInt(d.Brightness), ct: cloneInt(d.Warmth)}
	}
	ewelink.CopyReadings(b.store.Devices, fresh)
	for i := range b.store.Devices {
		prev, ok := kept[b.store.Devices[i].ID]
		if !ok {
			continue
		}
		restoreReadings(&b.store.Devices[i], prev)
	}
	var lights []string
	for i := range b.store.Devices {
		id := b.store.Devices[i].ID
		prev, ok := before[id]
		if !ok {
			continue
		}
		if !sameInt(prev.br, b.store.Devices[i].Brightness) || !sameInt(prev.ct, b.store.Devices[i].Warmth) {
			lights = append(lights, id)
		}
	}
	meters := make([]*plugMeter, 0, len(b.meters))
	for _, m := range b.meters {
		if _, ok := kept[m.id]; !ok {
			meters = append(meters, m)
		}
	}
	probes := make([]*climate, 0, len(b.probes))
	for _, p := range b.probes {
		if _, ok := kept[p.id]; !ok {
			probes = append(probes, p)
		}
	}
	now = time.Now()
	cloud := make([]ewelink.Device, 0, len(fresh))
	for _, d := range fresh {
		if b.heardOnLAN(d.ID, now) {
			continue
		}
		cloud = append(cloud, d)
	}
	var updates []reading.Update
	for _, d := range cloud {
		for i, word := range d.Switches {
			if word != "on" && word != "off" {
				continue
			}
			on := word == "on"
			updates = append(updates, reading.Update{ID: d.ID, Outlet: i, Switch: &on, Cloud: taken})
		}
	}
	for _, id := range lights {
		dev, ok := deviceByID(b.store.Devices, id)
		if !ok {
			continue
		}
		updates = append(updates, reading.Update{ID: id, Level: &reading.Level{
			Brightness: cloneInt(dev.Brightness),
			Warmth:     cloneInt(dev.Warmth),
		}, Cloud: taken})
	}
	for _, m := range meters {
		if m == nil {
			continue
		}
		p := &reading.Power{}
		if dev, ok := deviceByID(b.store.Devices, m.id); ok {
			p = powerOf(dev.Meter(m.outlet))
		}
		updates = append(updates, reading.Update{ID: m.id, Outlet: m.outlet, Power: p, Cloud: taken})
	}
	seen := map[string]struct{}{}
	for _, p := range probes {
		if p == nil {
			continue
		}
		if _, ok := seen[p.id]; ok {
			continue
		}
		seen[p.id] = struct{}{}
		c := &reading.Climate{}
		if dev, ok := deviceByID(b.store.Devices, p.id); ok {
			c.Celsius = cloneFloat(dev.Celsius)
			c.Humidity = cloneFloat(dev.Humidity)
		}
		updates = append(updates, reading.Update{ID: p.id, Climate: c, Cloud: taken})
	}
	b.mu.Unlock()
	return updates
}

type storedLight struct {
	br *int
	ct *int
}

func cloneInt(v *int) *int {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

func cloneFloat(v *float64) *float64 {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

// adoptSwitches copies a switch that moved outside Home onto the tile.
// The OnOff server is told with Set, which reports the value and does
// not send it back to the plug. A Home tap holds the device quiet so a
// stale reading cannot undo it.
func (b *bridge) adoptSwitches(fresh []ewelink.Device) {
	if b == nil || len(fresh) == 0 {
		return
	}
	byID := make(map[string]ewelink.Device, len(fresh))
	for _, d := range fresh {
		byID[d.ID] = d
	}
	type step struct {
		view switchView
		on   bool
	}
	var steps []step
	b.mu.Lock()
	now := time.Now()
	for _, view := range b.switches {
		if b.switchHeld(view.id, now) {
			continue
		}
		n, ok := byID[view.id]
		if !ok || view.outlet < 0 || view.outlet >= len(n.Switches) {
			continue
		}
		word := n.Switches[view.outlet]
		if word != "on" && word != "off" {
			continue
		}
		on := word == "on"
		if view.srv.OnOff() == on && b.storedOn(view.id, view.outlet) == on {
			continue
		}
		steps = append(steps, step{view: view, on: on})
	}
	b.mu.Unlock()
	for _, step := range steps {
		order := b.deviceOrder(step.view.id)
		if !order.TryLock() {
			continue
		}
		b.mu.Lock()
		if b.switchHeld(step.view.id, time.Now()) {
			b.mu.Unlock()
			order.Unlock()
			continue
		}
		b.setStoredSwitch(step.view.id, step.view.outlet, step.on)
		b.mu.Unlock()
		if step.view.srv.OnOff() != step.on {
			step.view.srv.Set(step.on)
		}
		order.Unlock()
	}
}

func (b *bridge) switchHeld(id string, now time.Time) bool {
	until, ok := b.quiet[id]
	return ok && now.Before(until)
}

func (b *bridge) holdSwitch(id string) {
	if b.quiet == nil {
		b.quiet = map[string]time.Time{}
	}
	b.quiet[id] = time.Now().Add(switchQuiet)
}

func (b *bridge) storedOn(id string, outlet int) bool {
	dev, ok := deviceByID(b.store.Devices, id)
	if !ok || outlet < 0 || outlet >= len(dev.Switches) {
		return false
	}
	return dev.Switches[outlet] == "on"
}

func (b *bridge) setStoredSwitch(id string, outlet int, on bool) {
	word := "off"
	if on {
		word = "on"
	}
	for i := range b.store.Devices {
		if b.store.Devices[i].ID != id {
			continue
		}
		d := &b.store.Devices[i]
		for len(d.Switches) <= outlet {
			d.Switches = append(d.Switches, "off")
		}
		d.Switches[outlet] = word
		return
	}
}

func deviceByID(devices []ewelink.Device, id string) (ewelink.Device, bool) {
	for _, d := range devices {
		if d.ID == id {
			return d, true
		}
	}
	return ewelink.Device{}, false
}
