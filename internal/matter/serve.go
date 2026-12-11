package matter

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"thingfabric.dev/go-fabric/cluster/onoff"
	basicdef "thingfabric.dev/go-fabric/cluster/spec/basicinformation"
	bdbidef "thingfabric.dev/go-fabric/cluster/spec/bridgeddevicebasicinformation"
	colorcontroldef "thingfabric.dev/go-fabric/cluster/spec/colorcontrol"
	levelcontroldef "thingfabric.dev/go-fabric/cluster/spec/levelcontrol"
	onoffdef "thingfabric.dev/go-fabric/cluster/spec/onoff"
	"thingfabric.dev/go-fabric/datatype"
	"thingfabric.dev/go-fabric/device"
	"thingfabric.dev/go-fabric/node"
	"thingfabric.dev/go-fabric/tlv"

	"keep/internal/ewelink"
	"keep/internal/reading"
)

const fabricPath = "data/fabric.db"

// Serve advertises this hub and bridges the eWeLink switches into it.
// The setup code comes from data/matter.json. Commissioning is kept in
// data/fabric.db, so a restart does not make Home ask for the code again.
// readings is the bus: eWeLink and the caller both send on it, and one
// loop draws the tiles.
func Serve(ctx context.Context, s ewelink.Store, readings chan reading.Update) error {
	id, err := LoadOrCreate()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(fabricPath), 0700); err != nil {
		return err
	}
	n, err := newHub(ctx, id, fabricPath)
	if err != nil {
		return err
	}
	if err := adoptName(ctx, n); err != nil {
		fmt.Fprintf(os.Stderr, "bridge name: %v\n", err)
	}
	stop := func() {
		_ = n.Stop(context.WithoutCancel(ctx))
	}
	b := &bridge{store: s}
	list := accessories(s.Devices)
	for _, a := range list {
		if err := addAccessory(ctx, n, b, a); err != nil {
			stop()
			return err
		}
	}
	payload, err := n.SetupPayload()
	if err != nil {
		stop()
		return err
	}
	fmt.Printf("Setup code: %s\n", payload.Manual)
	fmt.Printf("QR: %s\n", payload.QR)
	if len(list) == 0 {
		fmt.Println("No switches to bridge yet. The hub can still be added.")
		fmt.Println("Run keep login, then keep serve again, to show the plugs.")
	} else {
		fmt.Printf("Bridging %d.\n", len(list))
		for _, a := range list {
			fmt.Printf("  %s\n", a.Name)
		}
	}
	gx := &gx{}
	if err := gx.mount(ctx, n); err != nil {
		stop()
		return err
	}
	b.gx = gx
	fmt.Println("Victron GX")
	for _, tile := range vxTiles {
		fmt.Printf("  %s\n", tile.name)
	}
	fmt.Println("Leave this running. Home app, Add Accessory, More options, then enter the setup code.")
	go b.watch(ctx, readings)
	go b.followLAN(ctx, readings)
	go b.runReadings(ctx, readings)
	return n.Run(ctx)
}

func newHub(ctx context.Context, id Identity, path string) (*node.Node, error) {
	salt := make([]byte, node.PBKDFSaltMax)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return node.New(ctx, node.Config{
		Commissioning: node.Commissioning{
			Passcode:        id.Passcode,
			Discriminator:   id.Discriminator,
			PBKDFIterations: 1000,
			Salt:            salt,
		},
		ProductDescription: node.ProductDescription{
			Name:      "Keep",
			VendorID:  datatype.VendorID(id.VendorID),
			ProductID: id.ProductID,
		},
		BasicInformation: node.BasicInformation{
			VendorName:   "Keep",
			ProductName:  "Keep",
			NodeLabel:    "Keep",
			SerialNumber: "keep",
		},
		Store: node.StorePath{Path: path},
	})
}

// adoptName renames a bridge that was paired while the hub was called
// HaOpen. A name written in the Home app is left as it is. The stored
// label is restored over the config, so the config alone cannot do this.
func adoptName(ctx context.Context, n *node.Node) error {
	if n == nil || n.Root() == nil || n.Root().BasicInformation == nil {
		return nil
	}
	v, ok := n.Root().BasicInformation.MatterRead(ctx, basicdef.AttrNodeLabel)
	if !ok {
		return nil
	}
	label, ok := nodeLabel(v)
	if !ok || (label != "HaOpen" && label != "haopen") {
		return nil
	}
	return n.SetNodeLabel(ctx, "Keep")
}

func nodeLabel(v any) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case tlv.BoundedString:
		return s.Value, true
	default:
		return "", false
	}
}

func addAccessory(ctx context.Context, n *node.Node, b *bridge, a accessory) error {
	d, err := openAccessory(ctx, b, a)
	if err != nil {
		return err
	}
	return n.Aggregator().Add(ctx, d)
}

func openAccessory(ctx context.Context, b *bridge, a accessory) (*device.Device, error) {
	switch a.Kind {
	case kindTemp:
		return openTemperature(ctx, b, a)
	case kindHum:
		return openHumidity(ctx, b, a)
	}
	on := a.On
	decl := onoffdef.Declare{Initial: onoffdef.Patch{OnOff: &on}}
	var level levelcontroldef.Declare
	var color colorcontroldef.Declare
	var lamp *bulb
	if a.Light {
		lamp = newBulb(b, a)
		decl.Sink = lamp
		minM, maxM := uint16(coolMireds), uint16(warmMireds)
		start := warmthToMireds(lamp.ct)
		level = levelcontroldef.Declare{Ramp: lamp}
		color = colorcontroldef.Declare{
			ColorTemperatureWriter: lamp,
			Initial: colorcontroldef.Patch{
				ColorTempPhysicalMinMireds: &minM,
				ColorTempPhysicalMaxMireds: &maxM,
				ColorTemperatureMireds:     &start,
			},
		}
	} else {
		decl.Sink = sink{b: b, name: a.Name, dev: a.Device, outlet: a.Outlet}
	}
	opts := accessoryOptions(a)
	info := basicInfo(a)
	if a.Light {
		d, err := device.NewColorTemperatureLight(ctx, opts, decl, level, color, info)
		if err != nil {
			return nil, err
		}
		b.noteSwitch(a, d.Device)
		b.noteLight(a.Device.ID, lamp, d.Device)
		return d.Device, nil
	}
	var meter *plugMeter
	if b != nil && a.Device.HasTrait("power") {
		opts.DeviceTypes = []datatype.DeviceTypeID{device.ElectricalSensorID}
		meter = &plugMeter{
			b: b, id: a.Device.ID, outlet: a.Outlet,
			hasEnergy: a.Device.Meter(a.Outlet).Wh != nil,
		}
	}
	decls := []device.Declaration{decl, info}
	if meter != nil {
		decls = append(decls, device.Measurement(meter))
	}
	d, err := device.NewOnOffPlugInUnit(ctx, opts, decls...)
	if err != nil {
		return nil, err
	}
	if meter != nil {
		b.meters = append(b.meters, meter)
	}
	b.noteSwitch(a, d.Device)
	return d.Device, nil
}

func (b *bridge) noteSwitch(a accessory, d *device.Device) {
	if b == nil || d == nil {
		return
	}
	srv, ok := d.Server(onoffdef.ClusterID).(*onoff.Server)
	if !ok {
		return
	}
	b.switches = append(b.switches, switchView{id: a.Device.ID, outlet: a.Outlet, srv: srv})
}

func accessoryOptions(a accessory) device.Options {
	return device.Options{
		StableKey: device.StringKey(a.Key),
		Name:      a.Name,
		Vendor:    a.Vendor,
		DeviceKey: device.KeyOf(a.Device.ID),
	}
}

// basicInfo is what Home's detail page reads. VendorID stays unset: the
// test vendor id makes Home drop the accessory.
func basicInfo(a accessory) bdbidef.Declare {
	model := a.Model
	if model == "" {
		model = a.Name
	}
	serial := a.Serial
	if serial == "" {
		serial = clipName(a.Key)
	}
	label := a.Name
	return bdbidef.Declare{Initial: bdbidef.Patch{
		ProductName:  &model,
		ProductLabel: &label,
		SerialNumber: &serial,
	}}
}

// bridge turns a Home on/off into the eWeLink command for that channel
// and keeps the readings Home asks for.
type bridge struct {
	mu     sync.Mutex
	store  ewelink.Store
	meters []*plugMeter
	probes []*climate
	// switches are the OnOff servers Home is showing. A cloud poll writes
	// a change from the eWeLink app through them.
	switches []switchView
	// lights are the bulbs Home is showing. A brightness or warmth from
	// outside Home is written onto the slider through them.
	lights []lightView
	// quiet is the time until which an outside switch is ignored for that
	// device, because Home just sent one.
	quiet map[string]time.Time
	// order queues Send and remember for one device. mu stays off the post,
	// so without this a later command can store an older on/off or colour.
	order map[string]*sync.Mutex
	// lanAt is when a decrypted LAN advertisement last landed for that
	// device. A cloud backup leaves a recent one alone.
	lanAt map[string]time.Time
	// lanTxt is the last advertisement body. A repeat is not reported again.
	lanTxt map[string]string
	// lanSeq is the newest advertisement sequence applied for that device.
	lanSeq map[string]int64
	// gx is the Victron tiles. Nil in a test that only bridges plugs.
	gx *gx
	// latest is the newest reading for each id. A later output can start
	// from it. Nil fields were not in that update.
	latest map[string]reading.Update
}

type switchView struct {
	id     string
	outlet int
	srv    *onoff.Server
}

type sink struct {
	b      *bridge
	name   string
	dev    ewelink.Device
	outlet int
}

func (s sink) SetOnOff(ctx context.Context, on bool) error {
	return s.b.turn(ctx, s.name, s.dev, s.outlet, on)
}

// routed is the device a command should use. Home keeps the device it
// bridged at startup, and a later LAN advertisement may have moved that
// plug onto this subnet. The caller holds the per-device order lock and
// does not hold b.mu.
func (b *bridge) routed(fallback ewelink.Device) (ewelink.Device, ewelink.Store) {
	if b == nil {
		return fallback, ewelink.Store{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if fallback.ID != "" {
		for _, d := range b.store.Devices {
			if d.ID == fallback.ID {
				return d, b.store
			}
		}
	}
	return fallback, b.store
}

func (b *bridge) deviceOrder(id string) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.order == nil {
		b.order = map[string]*sync.Mutex{}
	}
	m := b.order[id]
	if m == nil {
		m = &sync.Mutex{}
		b.order[id] = m
	}
	return m
}

func (b *bridge) turn(ctx context.Context, name string, dev ewelink.Device, outlet int, on bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Held until Send fails or remember returns. mu is not held across the post.
	order := b.deviceOrder(dev.ID)
	order.Lock()
	defer order.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	dev, store := b.routed(dev)
	if err := dev.Send(store, dev.SwitchPayload(on, outlet)); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		return err
	}
	word := "off"
	if on {
		word = "on"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.remember(name, dev, outlet, word)
	fmt.Printf("%s %s\n", name, word)
	return nil
}

// remember stores the channel after a command that already succeeded.
// The caller holds b.mu. An unchanged channel is not written out again,
// so a colour drag does not rewrite the account file on every step.
func (b *bridge) remember(name string, dev ewelink.Device, outlet int, word string) {
	b.holdSwitch(dev.ID)
	changed := false
	for i := range b.store.Devices {
		if b.store.Devices[i].ID != dev.ID {
			continue
		}
		d := &b.store.Devices[i]
		for len(d.Switches) <= outlet {
			d.Switches = append(d.Switches, "off")
			changed = true
		}
		if d.Switches[outlet] != word {
			d.Switches[outlet] = word
			changed = true
		}
	}
	if !changed {
		return
	}
	if err := ewelink.SaveStore(b.store); err != nil {
		fmt.Fprintf(os.Stderr, "%s switched %s, but the saved state was not updated: %v\n", name, word, err)
	}
}
