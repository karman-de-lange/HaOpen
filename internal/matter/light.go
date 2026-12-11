package matter

import (
	"context"
	"fmt"
	"os"
	"time"

	"thingfabric.dev/go-fabric/cluster/light"
	ccdef "thingfabric.dev/go-fabric/cluster/spec/colorcontrol"
	"thingfabric.dev/go-fabric/device"

	"keep/internal/ewelink"
)

// B02-BL is a warm-cool bulb, 6500 K down to 2700 K. Matter states that
// as mireds: a low value is cool, a high value is warm. The bulb's warmth
// is 0 warm to 100 cool. These bulbs have no hue.
const (
	coolMireds      = 153
	warmMireds      = 370
	maxWarmth       = 100
	startBrightness = 100
	startWarmth     = 50
)

func levelToBrightness(level uint8) int {
	if level < 1 {
		return 1
	}
	if level > 254 {
		level = 254
	}
	return 1 + int(level-1)*99/253
}

func brightnessToLevel(br int) uint8 {
	if br < 1 {
		br = 1
	}
	if br > 100 {
		br = 100
	}
	return 1 + uint8((br-1)*253/99)
}

func warmthToMireds(ct int) uint16 {
	if ct < 0 {
		ct = 0
	}
	if ct > maxWarmth {
		ct = maxWarmth
	}
	return warmMireds - uint16(ct)*(warmMireds-coolMireds)/maxWarmth
}

func miredsToWarmth(m uint16) int {
	if m <= coolMireds {
		return maxWarmth
	}
	if m >= warmMireds {
		return 0
	}
	return int((warmMireds - m) * maxWarmth / (warmMireds - coolMireds))
}

// bulb is one white light. Home's brightness and colour temperature both
// become the eWeLink white command, which always carries both numbers.
// listeners is how a change on the bulb itself — the eWeLink app, the
// wall, the web — reaches Home's brightness slider. The level server
// watches it. Colour temperature is told to its own server.
type bulb struct {
	listeners
	b      *bridge
	name   string
	dev    ewelink.Device
	outlet int
	br     int
	ct     int
}

// lightView is one bulb Home is showing, with the colour server that
// holds the warmth slider. Brightness is read from the bulb.
type lightView struct {
	id    string
	bulb  *bulb
	color *light.ColorControlServer
}

func newBulb(b *bridge, a accessory) *bulb {
	br, ct := startBrightness, startWarmth
	if a.Device.Brightness != nil {
		br = *a.Device.Brightness
	}
	if a.Device.Warmth != nil {
		ct = *a.Device.Warmth
	}
	return &bulb{
		b: b, name: a.Name, dev: a.Device, outlet: a.Outlet,
		br: br, ct: ct,
	}
}

func (s *bulb) SetOnOff(ctx context.Context, on bool) error {
	return s.b.turn(ctx, s.name, s.dev, s.outlet, on)
}

func (s *bulb) Level() (uint8, bool) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	return brightnessToLevel(s.br), true
}

func (s *bulb) Stop(context.Context) error { return nil }

// Ramp is a Home brightness change. The lighting minimum on a move that
// also switches the light is off, so that step does not send white: white
// would turn the bulb on for the coupling to turn it straight off.
func (s *bulb) Ramp(ctx context.Context, level uint8, _ time.Duration, withOnOff bool) error {
	if withOnOff && level <= 1 {
		return s.SetOnOff(ctx, false)
	}
	return s.apply(ctx, levelToBrightness(level), true, 0, false)
}

func (s *bulb) SetColorTemperatureMireds(ctx context.Context, mireds uint16) error {
	return s.apply(ctx, 0, false, miredsToWarmth(mireds), true)
}

func (s *bulb) apply(ctx context.Context, br int, setBr bool, ct int, setCt bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	order := s.b.deviceOrder(s.dev.ID)
	order.Lock()
	defer order.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.b.mu.Lock()
	if !setBr {
		br = s.br
	}
	if !setCt {
		ct = s.ct
	}
	s.b.mu.Unlock()
	dev, store := s.b.routed(s.dev)
	p, err := dev.WhitePayload(br, ct)
	if err != nil {
		return err
	}
	if err := dev.Send(store, p); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", s.name, err)
		return err
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.br = br
	s.ct = ct
	s.b.remember(s.name, s.dev, s.outlet, "on")
	fmt.Printf("%s white %d %d\n", s.name, br, ct)
	return nil
}

// noteLight remembers the bulb and its colour server. The level server
// already reads the bulb, so a later LAN brightness only has to change
// the bulb and tell the listeners.
func (b *bridge) noteLight(id string, lamp *bulb, d *device.Device) {
	if b == nil || lamp == nil || id == "" {
		return
	}
	view := lightView{id: id, bulb: lamp}
	if d != nil {
		if color, ok := d.Server(ccdef.ClusterID).(*light.ColorControlServer); ok {
			view.color = color
		}
	}
	b.lights = append(b.lights, view)
}

// showLight copies a brightness or warmth that arrived outside Home onto
// the sliders. It does not send anything to the bulb. A Home drag holds
// the device, and that reading is left alone so the drag is not undone.
// False means the slider was not updated, including when a command still
// holds the order lock. holdSwitch runs only after that command returns.
func (b *bridge) showLight(id string) bool {
	if b == nil || id == "" {
		return false
	}
	order := b.deviceOrder(id)
	if !order.TryLock() {
		return false
	}
	defer order.Unlock()
	b.mu.Lock()
	if b.switchHeld(id, time.Now()) {
		b.mu.Unlock()
		return false
	}
	dev, ok := deviceByID(b.store.Devices, id)
	if !ok {
		b.mu.Unlock()
		return false
	}
	var view lightView
	found := false
	for _, v := range b.lights {
		if v.id == id && v.bulb != nil {
			view = v
			found = true
			break
		}
	}
	if !found {
		b.mu.Unlock()
		return false
	}
	br, ct := view.bulb.br, view.bulb.ct
	brChanged, ctChanged := false, false
	if dev.Brightness != nil && *dev.Brightness != br {
		br = *dev.Brightness
		brChanged = true
		view.bulb.br = br
	}
	if dev.Warmth != nil && *dev.Warmth != ct {
		ct = *dev.Warmth
		ctChanged = true
		view.bulb.ct = ct
	}
	b.mu.Unlock()
	if brChanged {
		view.bulb.poke()
	}
	if ctChanged && view.color != nil {
		view.color.Set(ccdef.Color{
			Mode:                   light.ColorModeColorTemperature,
			ColorTemperatureMireds: warmthToMireds(ct),
		})
	}
	return true
}
