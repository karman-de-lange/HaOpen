package matter

import (
	"unicode/utf8"

	"haopen/internal/ewelink"
)

// accessory is one Home endpoint backed by an eWeLink channel.
type accessory struct {
	Key    string
	Name   string
	Vendor string
	Model  string
	Serial string
	Device ewelink.Device
	Outlet int
	On     bool
	Light  bool
	Kind   kind
}

type kind uint8

const (
	kindPlug kind = iota
	kindTemp
	kindHum
)

// accessories lists every switch, light and sensor Home should show. A
// button and a virtual switch have no on/off, so they are left out. Each
// channel of a multi-gang plug is its own endpoint. A temperature probe
// and a humidity probe are their own tiles, named after the device.
func accessories(devices []ewelink.Device) []accessory {
	var out []accessory
	for _, d := range devices {
		if d.ID == "" || len(d.Commands()) == 0 {
			continue
		}
		n := d.Channels
		if n < 1 {
			n = 1
		}
		light := n == 1 && d.HasTrait("light")
		for i := 0; i < n; i++ {
			name := d.Name
			if n > 1 {
				if i < len(d.Names) && d.Names[i] != "" {
					name = d.Names[i]
				} else {
					name = d.Name + " " + itoa(i+1)
				}
			}
			on := i < len(d.Switches) && d.Switches[i] == "on"
			out = append(out, accessory{
				Key:    d.ID + "/" + itoa(i),
				Name:   clipName(name),
				Vendor: "Sonoff",
				Model:  clipName(modelOf(d, name)),
				Serial: clipName(serialOf(d, n, i)),
				Device: d,
				Outlet: i,
				On:     on,
				Light:  light,
				Kind:   kindPlug,
			})
		}
		if d.HasTrait("temperature") {
			out = append(out, sensorAccessory(d, "temperature", kindTemp, "/temp", "-t"))
		}
		if d.HasTrait("humidity") {
			out = append(out, sensorAccessory(d, "humidity", kindHum, "/hum", "-h"))
		}
	}
	return out
}

func sensorAccessory(d ewelink.Device, word string, k kind, keySuffix, serialSuffix string) accessory {
	return accessory{
		Key:    d.ID + keySuffix,
		Name:   clipName(d.Name + " " + word),
		Vendor: "Sonoff",
		Model:  clipName(modelOf(d, d.Name)),
		Serial: clipName(d.ID + serialSuffix),
		Device: d,
		Kind:   k,
	}
}

func modelOf(d ewelink.Device, name string) string {
	if d.Product != "" {
		return d.Product
	}
	if d.Model != "" {
		return d.Model
	}
	return name
}

func serialOf(d ewelink.Device, channels, outlet int) string {
	if channels <= 1 {
		return d.ID
	}
	return d.ID + "-" + itoa(outlet+1)
}

func clipName(s string) string {
	if s == "" {
		return "device"
	}
	if len(s) <= 32 {
		return s
	}
	b := []byte(s)[:32]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	if len(b) == 0 {
		return "device"
	}
	return string(b)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
