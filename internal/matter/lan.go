package matter

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"keep/internal/ewelink"
	"keep/internal/reading"
)

const (
	// lanQueryWait is how long one ask sits open for replies.
	lanQueryWait = 1500 * time.Millisecond
	// lanQueryGap is the pause between asks. A switch change is also
	// announced on its own, so this ask is what carries watts.
	lanQueryGap = 500 * time.Millisecond
	// lanFreshFor is how long a LAN advertisement keeps the cloud from
	// replacing that device.
	lanFreshFor = 45 * time.Second
	// seqHold is how long an older sequence is still older. A plug that
	// rebooted and started its counter again is accepted after this.
	seqHold = 5 * time.Second
)

// followLAN watches the local network. Sightings are decrypted here.
// Home is updated from the readings channel, not in this goroutine.
func (b *bridge) followLAN(ctx context.Context, out chan<- reading.Update) {
	if b == nil || ctx.Err() != nil {
		return
	}
	sightings := make(chan ewelink.Sighting, 64)
	go b.queryLAN(ctx, sightings)
	go b.listenLAN(ctx, sightings)
	go b.decodeLAN(ctx, sightings, out)
}

func (b *bridge) listenLAN(ctx context.Context, out chan<- ewelink.Sighting) {
	ready := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		errc <- ewelink.ListenLAN(ctx, out, ready)
	}()
	select {
	case <-ctx.Done():
		return
	case <-ready:
		fmt.Println("Listening for plugs on the LAN.")
	case err := <-errc:
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "lan listen: %v\n", err)
			fmt.Fprintln(os.Stderr, "asking each plug on the LAN")
		}
		return
	}
	err := <-errc
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "lan listen: %v\n", err)
	}
}

func (b *bridge) queryLAN(ctx context.Context, out chan<- ewelink.Sighting) {
	logged := false
	for {
		if ctx.Err() != nil {
			return
		}
		found, err := ewelink.ScanLAN(lanQueryWait)
		if err != nil {
			if !logged {
				fmt.Fprintf(os.Stderr, "lan scan: %v\n", err)
				logged = true
			}
		} else {
			for id, f := range found {
				select {
				case <-ctx.Done():
					return
				case out <- ewelink.Sighting{ID: id, Found: f}:
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(lanQueryGap):
		}
	}
}

func (b *bridge) decodeLAN(ctx context.Context, in <-chan ewelink.Sighting, out chan<- reading.Update) {
	for {
		select {
		case <-ctx.Done():
			return
		case s := <-in:
			b.mu.Lock()
			dev, found := deviceByID(b.store.Devices, s.ID)
			b.mu.Unlock()
			plain := ""
			if found {
				plain = ewelink.DecryptTXT(s.Found, dev.Key)
			}
			if !b.sendReadings(ctx, out, b.absorbPlain(s.ID, s.Found, plain)) {
				return
			}
		}
	}
}

func (b *bridge) sendReadings(ctx context.Context, out chan<- reading.Update, batch []reading.Update) bool {
	for _, u := range batch {
		select {
		case <-ctx.Done():
			return false
		case out <- u:
		}
	}
	return true
}

// runReadings stores each update and draws it onto the tile it names.
func (b *bridge) runReadings(ctx context.Context, in <-chan reading.Update) {
	if b == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case u, ok := <-in:
			if !ok {
				return
			}
			b.applyReading(u)
		}
	}
}

// deliver applies readings the same way the channel consumer does. Tests
// use it so they do not have to wait on the network.
func (b *bridge) deliver(batch []reading.Update) {
	b.applyReadings(batch)
}

func (b *bridge) applyReadings(batch []reading.Update) {
	for _, u := range batch {
		b.applyReading(u)
	}
}

func (b *bridge) applyReading(u reading.Update) {
	if b == nil || u.ID == "" {
		return
	}
	// Cloud is the snapshot time. touchLAN runs before the LAN switch is
	// applied, so this checks the stamp rather than the 45s window.
	// CopyReadings has already stored meters, climate, and level. A
	// switch-only advert or a repeat TXT does not poke those tiles, so
	// they are drawn from the store. The captured on/off is not adopted
	// and is not written into latest: that would put the LAN switch back.
	if !u.Cloud.IsZero() {
		b.mu.Lock()
		heard := b.lanAt[u.ID].After(u.Cloud)
		b.mu.Unlock()
		if heard {
			if u.Power != nil {
				b.pokeOutlet(u.ID, u.Outlet)
			}
			if u.Climate != nil {
				b.pokeClimate(u.ID)
			}
			if u.Level != nil && !b.showLight(u.ID) {
				// The order lock is held for the whole command, and the
				// quiet flag is set only after it returns. Leave the stored
				// level alone or latest keeps the cloud brightness while
				// the slider does not.
				u.Level = nil
			}
			b.syncLatestFromStore(u)
			return
		}
	}
	// holdSwitch runs only after the command returns, so a quiet-window
	// check here would still store a level the slider refused for the
	// whole send. Level is written after showLight accepts it.
	level := u.Level
	u.Level = nil
	b.keepLatest(u)
	if strings.HasPrefix(u.ID, "victron/") {
		if b.gx != nil {
			b.gx.apply(u)
		}
		return
	}
	if u.Switch != nil {
		b.adoptOutlet(u.ID, u.Outlet, *u.Switch)
	}
	if u.Power != nil {
		b.pokeOutlet(u.ID, u.Outlet)
	}
	if u.Climate != nil {
		b.pokeClimate(u.ID)
	}
	if level != nil && b.showLight(u.ID) {
		u.Level = level
		b.keepLatest(u)
	}
}

// keepLatest merges a reading onto the last value for its id. A nil field
// is not in this update, so it leaves what was already stored.
func (b *bridge) keepLatest(u reading.Update) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.latest == nil {
		b.latest = map[string]reading.Update{}
	}
	key := latestKey(u)
	prev := b.latest[key]
	prev.ID = u.ID
	prev.Outlet = u.Outlet
	if u.Power != nil {
		prev.Power = u.Power
	}
	// A Home tap holds the device quiet and the tile keeps the tap.
	// Storing this on/off would put the tap back for a later output.
	if u.Switch != nil && !b.switchHeld(u.ID, time.Now()) {
		prev.Switch = u.Switch
	}
	// Only a level showLight already applied is passed in. Checking
	// switchHeld here would still record one during the send.
	if u.Level != nil {
		prev.Level = u.Level
	}
	if u.Climate != nil {
		prev.Climate = u.Climate
	}
	if u.Alarm != nil {
		prev.Alarm = u.Alarm
	}
	if u.Battery != nil {
		prev.Battery = u.Battery
	}
	b.latest[key] = prev
}

// syncLatestFromStore copies power, climate, and level from the store
// after a stale cloud update was drawn. The cloud payload is not used:
// a LAN write after the snapshot can already have replaced it. The
// switch is left as it was. Level is nil when the slider was not moved.
func (b *bridge) syncLatestFromStore(u reading.Update) {
	if u.Power == nil && u.Climate == nil && u.Level == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	dev, ok := deviceByID(b.store.Devices, u.ID)
	if !ok {
		return
	}
	if b.latest == nil {
		b.latest = map[string]reading.Update{}
	}
	key := latestKey(u)
	prev := b.latest[key]
	prev.ID = u.ID
	prev.Outlet = u.Outlet
	if u.Power != nil {
		prev.Power = powerOf(dev.Meter(u.Outlet))
	}
	if u.Climate != nil {
		prev.Climate = &reading.Climate{
			Celsius:  cloneFloat(dev.Celsius),
			Humidity: cloneFloat(dev.Humidity),
		}
	}
	if u.Level != nil {
		prev.Level = &reading.Level{
			Brightness: cloneInt(dev.Brightness),
			Warmth:     cloneInt(dev.Warmth),
		}
	}
	b.latest[key] = prev
}

func latestKey(u reading.Update) string {
	if u.Outlet == 0 {
		return u.ID
	}
	return u.ID + "/" + itoa(u.Outlet)
}

func (b *bridge) adoptOutlet(id string, outlet int, on bool) {
	word := "off"
	if on {
		word = "on"
	}
	switches := make([]string, outlet+1)
	switches[outlet] = word
	b.adoptSwitches([]ewelink.Device{{ID: id, Switches: switches}})
}

func (b *bridge) pokeOutlet(id string, outlet int) {
	b.mu.Lock()
	meters := slices.Clone(b.meters)
	b.mu.Unlock()
	for _, m := range meters {
		if m != nil && m.id == id && m.outlet == outlet {
			m.poke()
		}
	}
}

func (b *bridge) pokeClimate(id string) {
	b.mu.Lock()
	probes := slices.Clone(b.probes)
	b.mu.Unlock()
	for _, p := range probes {
		if p != nil && p.id == id {
			p.poke()
		}
	}
}

// absorbPlain folds one decrypted advertisement into the store. Switches
// are left for adoptSwitches, and a bulb's brightness is left for
// showLight, so a Home drag is not undone. Meters and probes are written
// here. An IP promotes that one device onto the LAN. Other devices stay
// as they are.
func (b *bridge) absorbPlain(id string, f ewelink.Found, plain string) []reading.Update {
	if b == nil || id == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	i := deviceIndex(b.store.Devices, id)
	if i < 0 {
		return nil
	}
	cur := &b.store.Devices[i]
	noteAddress(cur, f)
	if plain == "" {
		return nil
	}
	// A query that was already in flight answers with the previous status,
	// and that packet can arrive after the new one. The sequence is the
	// device's own clock for that status.
	if f.Seq > 0 && b.lanSeq[id] > f.Seq && time.Since(b.lanAt[id]) < seqHold {
		return nil
	}
	sig := f.Raw + "\n" + f.IV
	if f.Raw != "" && b.lanTxt[id] == sig {
		b.touchLAN(id)
		return nil
	}
	next := cloneDevice(*cur)
	ewelink.ApplyAdvertised(&next, plain)
	var updates []reading.Update
	if !sameWords(cur.Switches, next.Switches) {
		n := len(next.Switches)
		if len(cur.Switches) > n {
			n = len(cur.Switches)
		}
		for i := 0; i < n; i++ {
			var prev, word string
			if i < len(cur.Switches) {
				prev = cur.Switches[i]
			}
			if i < len(next.Switches) {
				word = next.Switches[i]
			}
			if prev == word || (word != "on" && word != "off") {
				continue
			}
			on := word == "on"
			updates = append(updates, reading.Update{ID: id, Outlet: i, Switch: &on})
		}
	}
	if !metersEqual(cur.Meters, next.Meters) {
		old := cur.Meters
		cur.Meters = next.Meters
		n := len(next.Meters)
		if len(old) > n {
			n = len(old)
		}
		for i := 0; i < n; i++ {
			var a, c ewelink.Meter
			if i < len(old) {
				a = old[i]
			}
			if i < len(next.Meters) {
				c = next.Meters[i]
			}
			if meterOne(a, c) {
				continue
			}
			updates = append(updates, reading.Update{ID: id, Outlet: i, Power: powerOf(c)})
		}
	}
	if !sameFloat(cur.Celsius, next.Celsius) || !sameFloat(cur.Humidity, next.Humidity) {
		cur.Celsius = next.Celsius
		cur.Humidity = next.Humidity
		cur.Temp = next.Temp
		cur.Hum = next.Hum
		updates = append(updates, reading.Update{ID: id, Climate: &reading.Climate{
			Celsius:  cloneFloat(next.Celsius),
			Humidity: cloneFloat(next.Humidity),
		}})
	}
	if !sameInt(cur.Brightness, next.Brightness) || !sameInt(cur.Warmth, next.Warmth) {
		cur.Brightness = next.Brightness
		cur.Warmth = next.Warmth
		updates = append(updates, reading.Update{ID: id, Level: &reading.Level{
			Brightness: cloneInt(next.Brightness),
			Warmth:     cloneInt(next.Warmth),
		}})
	}
	b.touchLAN(id)
	if f.Seq > 0 {
		if b.lanSeq == nil {
			b.lanSeq = map[string]int64{}
		}
		b.lanSeq[id] = f.Seq
	}
	if f.Raw != "" {
		if b.lanTxt == nil {
			b.lanTxt = map[string]string{}
		}
		b.lanTxt[id] = sig
	}
	return updates
}

func powerOf(m ewelink.Meter) *reading.Power {
	return &reading.Power{
		Watts: cloneFloat(m.Watts),
		Volts: cloneFloat(m.Volts),
		Amps:  cloneFloat(m.Amps),
	}
}

func meterOne(a, b ewelink.Meter) bool {
	return sameFloat(a.Watts, b.Watts) && sameFloat(a.Volts, b.Volts) &&
		sameFloat(a.Amps, b.Amps) && sameFloat(a.Wh, b.Wh)
}

func noteAddress(d *ewelink.Device, f ewelink.Found) {
	if d == nil || f.IP == "" {
		return
	}
	if d.Route == ewelink.RouteButton || d.Route == ewelink.RouteVirtual {
		return
	}
	d.IP = f.IP
	d.Port = ewelink.ListenPort(f.Port)
	d.Route = ewelink.RouteLAN
}

func (b *bridge) touchLAN(id string) {
	if b.lanAt == nil {
		b.lanAt = map[string]time.Time{}
	}
	b.lanAt[id] = time.Now()
}

func (b *bridge) heardOnLAN(id string, now time.Time) bool {
	if b == nil || b.lanAt == nil {
		return false
	}
	t, ok := b.lanAt[id]
	return ok && now.Sub(t) < lanFreshFor
}

func deviceIndex(devices []ewelink.Device, id string) int {
	for i := range devices {
		if devices[i].ID == id {
			return i
		}
	}
	return -1
}

func cloneDevice(d ewelink.Device) ewelink.Device {
	d.Meters = slices.Clone(d.Meters)
	d.Switches = slices.Clone(d.Switches)
	return d
}

func cloneReadings(d ewelink.Device) ewelink.Device {
	return ewelink.Device{
		Temp:       d.Temp,
		Hum:        d.Hum,
		Celsius:    d.Celsius,
		Humidity:   d.Humidity,
		Brightness: d.Brightness,
		Warmth:     d.Warmth,
		Meters:     slices.Clone(d.Meters),
		Switches:   slices.Clone(d.Switches),
	}
}

func restoreReadings(dst *ewelink.Device, prev ewelink.Device) {
	dst.Temp = prev.Temp
	dst.Hum = prev.Hum
	dst.Celsius = prev.Celsius
	dst.Humidity = prev.Humidity
	dst.Brightness = prev.Brightness
	dst.Warmth = prev.Warmth
	dst.Meters = prev.Meters
	dst.Switches = prev.Switches
}

func sameWords(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func metersEqual(a, b []ewelink.Meter) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameFloat(a[i].Watts, b[i].Watts) || !sameFloat(a[i].Volts, b[i].Volts) ||
			!sameFloat(a[i].Amps, b[i].Amps) || !sameFloat(a[i].Wh, b[i].Wh) {
			return false
		}
	}
	return true
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
