package matter

import (
	"context"
	"fmt"
	"os"
	"slices"
	"time"

	"haopen/internal/ewelink"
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

// switchNote is one device whose on/off changed on the LAN.
type switchNote struct {
	id       string
	switches []string
}

// lanNotes is what one advertisement changed, split by kind.
type lanNotes struct {
	switches []switchNote
	power    []string
	climate  []string
	lights   []string
}

// followLAN watches the local network on its own goroutines. Sightings
// come in on one channel. Switch, power, temperature, and light updates
// go out on their own channels. The Matter run loop is separate from all
// of them.
func (b *bridge) followLAN(ctx context.Context) {
	if b == nil || ctx.Err() != nil {
		return
	}
	sightings := make(chan ewelink.Sighting, 64)
	switches := make(chan switchNote, 16)
	power := make(chan string, 32)
	climate := make(chan string, 32)
	lights := make(chan string, 16)
	go b.queryLAN(ctx, sightings)
	go b.listenLAN(ctx, sightings)
	go b.decodeLAN(ctx, sightings, switches, power, climate, lights)
	go b.serveLANSwitches(ctx, switches)
	go b.serveLANPower(ctx, power)
	go b.serveLANClimate(ctx, climate)
	go b.serveLANLights(ctx, lights)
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

func (b *bridge) decodeLAN(ctx context.Context, in <-chan ewelink.Sighting, switches chan<- switchNote, power, climate, lights chan<- string) {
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
			notes := b.absorbPlain(s.ID, s.Found, plain)
			if !b.emit(ctx, notes, switches, power, climate, lights) {
				return
			}
		}
	}
}

func (b *bridge) emit(ctx context.Context, notes lanNotes, switches chan<- switchNote, power, climate, lights chan<- string) bool {
	for _, note := range notes.switches {
		select {
		case <-ctx.Done():
			return false
		case switches <- note:
		}
	}
	for _, id := range notes.power {
		select {
		case <-ctx.Done():
			return false
		case power <- id:
		}
	}
	for _, id := range notes.climate {
		select {
		case <-ctx.Done():
			return false
		case climate <- id:
		}
	}
	for _, id := range notes.lights {
		select {
		case <-ctx.Done():
			return false
		case lights <- id:
		}
	}
	return true
}

func (b *bridge) serveLANSwitches(ctx context.Context, in <-chan switchNote) {
	for {
		select {
		case <-ctx.Done():
			return
		case note := <-in:
			b.adoptSwitches([]ewelink.Device{{ID: note.id, Switches: note.switches}})
		}
	}
}

func (b *bridge) serveLANPower(ctx context.Context, in <-chan string) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-in:
			b.pokePower(id)
		}
	}
}

func (b *bridge) serveLANClimate(ctx context.Context, in <-chan string) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-in:
			b.pokeClimate(id)
		}
	}
}

func (b *bridge) serveLANLights(ctx context.Context, in <-chan string) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-in:
			b.showLight(id)
		}
	}
}

// deliver applies notes the same way the channel consumers do. Tests use
// it so they do not have to wait on the network.
func (b *bridge) deliver(notes lanNotes) {
	for _, note := range notes.switches {
		b.adoptSwitches([]ewelink.Device{{ID: note.id, Switches: note.switches}})
	}
	for _, id := range notes.power {
		b.pokePower(id)
	}
	for _, id := range notes.climate {
		b.pokeClimate(id)
	}
	for _, id := range notes.lights {
		b.showLight(id)
	}
}

func (b *bridge) pokePower(id string) {
	b.mu.Lock()
	meters := slices.Clone(b.meters)
	b.mu.Unlock()
	for _, m := range meters {
		if m != nil && m.id == id {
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
func (b *bridge) absorbPlain(id string, f ewelink.Found, plain string) lanNotes {
	if b == nil || id == "" {
		return lanNotes{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	i := deviceIndex(b.store.Devices, id)
	if i < 0 {
		return lanNotes{}
	}
	cur := &b.store.Devices[i]
	noteAddress(cur, f)
	if plain == "" {
		return lanNotes{}
	}
	// A query that was already in flight answers with the previous status,
	// and that packet can arrive after the new one. The sequence is the
	// device's own clock for that status.
	if f.Seq > 0 && b.lanSeq[id] > f.Seq && time.Since(b.lanAt[id]) < seqHold {
		return lanNotes{}
	}
	sig := f.Raw + "\n" + f.IV
	if f.Raw != "" && b.lanTxt[id] == sig {
		b.touchLAN(id)
		return lanNotes{}
	}
	next := cloneDevice(*cur)
	ewelink.ApplyAdvertised(&next, plain)
	var notes lanNotes
	if !sameWords(cur.Switches, next.Switches) {
		notes.switches = []switchNote{{id: id, switches: slices.Clone(next.Switches)}}
	}
	if !metersEqual(cur.Meters, next.Meters) {
		cur.Meters = next.Meters
		notes.power = []string{id}
	}
	if !sameFloat(cur.Celsius, next.Celsius) || !sameFloat(cur.Humidity, next.Humidity) {
		cur.Celsius = next.Celsius
		cur.Humidity = next.Humidity
		cur.Temp = next.Temp
		cur.Hum = next.Hum
		notes.climate = []string{id}
	}
	if !sameInt(cur.Brightness, next.Brightness) || !sameInt(cur.Warmth, next.Warmth) {
		cur.Brightness = next.Brightness
		cur.Warmth = next.Warmth
		notes.lights = []string{id}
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
	return notes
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
