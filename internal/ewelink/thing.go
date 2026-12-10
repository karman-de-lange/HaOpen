package ewelink

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// deviceFromItem reads one thing record. A parent with no firmware is a
// scene button. No firmware and no parent is a virtual switch. Anything
// with firmware gets its route later, from the scan: the record cannot
// tell a LAN home from a house on another subnet.
func deviceFromItem(raw json.RawMessage) (Device, bool) {
	var item struct {
		Name         string `json:"name"`
		DeviceID     string `json:"deviceid"`
		APIKey       string `json:"apikey"`
		DeviceKey    string `json:"devicekey"`
		ProductModel string `json:"productModel"`
		Online       bool   `json:"online"`
		Extra        struct {
			Model string `json:"model"`
			UIID  int    `json:"uiid"`
		} `json:"extra"`
		Params map[string]json.RawMessage `json:"params"`
		Tags   map[string]json.RawMessage `json:"tags"`
	}
	if err := json.Unmarshal(raw, &item); err != nil || item.DeviceID == "" {
		return Device{}, false
	}
	d := Device{
		Name:    strings.TrimSpace(item.Name),
		ID:      item.DeviceID,
		Key:     item.DeviceKey,
		APIKey:  item.APIKey,
		Model:   item.Extra.Model,
		Product: item.ProductModel,
		UIID:    item.Extra.UIID,
		Online:  item.Online,
	}
	_, hasFW := item.Params["fwVersion"]
	if parent, ok := jsonString(item.Params["parentid"]); ok {
		d.Parent = parent
	}
	switch {
	case d.Parent != "" && !hasFW:
		d.Route = RouteButton
	case !hasFW:
		d.Route = RouteVirtual
	}
	if rawSw, ok := item.Params["switches"]; ok {
		var list []struct {
			Switch string `json:"switch"`
			Outlet int    `json:"outlet"`
		}
		if json.Unmarshal(rawSw, &list) == nil && len(list) > 0 {
			n := len(list)
			for _, sw := range list {
				if sw.Outlet+1 > n {
					n = sw.Outlet + 1
				}
			}
			d.Channels = n
			d.Switches = make([]string, n)
			for _, sw := range list {
				if sw.Outlet >= 0 && sw.Outlet < n {
					d.Switches[sw.Outlet] = sw.Switch
				}
			}
		}
	} else if sw, ok := jsonString(item.Params["switch"]); ok {
		d.Channels = 1
		d.Switches = []string{sw}
	}
	if d.Route == RouteButton {
		var buttons []struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(item.Tags["channelName"], &buttons) == nil && len(buttons) > d.Channels {
			d.Channels = len(buttons)
		}
	}
	if n := channelNames(item.Tags["ck_channel_name"], d.Channels); n != nil {
		d.Names = n
	}
	if _, ok := item.Params["switch"]; ok {
		d.Traits = append(d.Traits, "switch")
	} else if _, ok := item.Params["switches"]; ok {
		d.Traits = append(d.Traits, "switch")
	}
	if _, ok := item.Params["ltype"]; ok {
		d.Traits = append(d.Traits, "light")
	}
	if hasPower(item.Params) {
		d.Traits = append(d.Traits, "power")
	}
	if _, ok := item.Params["currentTemperature"]; ok {
		d.Traits = append(d.Traits, "temperature")
	} else if _, ok := item.Params["currentHumidity"]; ok {
		d.Traits = append(d.Traits, "temperature")
	}
	if d.Route == RouteButton {
		d.Traits = append(d.Traits, "button")
	}
	unit := "C"
	if s, ok := jsonString(item.Params["tempUnit"]); ok && s == "1" {
		unit = "F"
	}
	d.Temp = measure(item.Params["currentTemperature"], unit)
	d.Hum = measure(item.Params["currentHumidity"], "%")
	return d, true
}

func channelNames(raw json.RawMessage, n int) []string {
	if n == 0 || len(raw) == 0 {
		return nil
	}
	var m map[string]string
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	names := make([]string, n)
	for i := range names {
		names[i] = m[strconv.Itoa(i)]
		if names[i] == "" {
			return nil
		}
	}
	return names
}

func hasPower(p map[string]json.RawMessage) bool {
	for k := range p {
		switch k {
		case "power", "current", "voltage":
			return true
		}
		if strings.HasPrefix(k, "current_") || strings.HasPrefix(k, "voltage_") || strings.HasPrefix(k, "actPow_") {
			return true
		}
	}
	return false
}

func measure(raw json.RawMessage, unit string) string {
	s, ok := jsonString(raw)
	if !ok || s == "" || s == "unavailable" {
		return ""
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return ""
	}
	if unit == "" {
		return s
	}
	return s + unit
}

func jsonString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		return n.String(), true
	}
	return "", false
}

// HasTrait reports a capability taken from the thing record.
func (d Device) HasTrait(name string) bool {
	for _, t := range d.Traits {
		if t == name {
			return true
		}
	}
	return false
}

// Command is one action this device accepts. Channel is true when the
// caller must pass a channel number. The binary name is not part of this.
type Command struct {
	Name    string
	Channel bool
}

// Commands are the actions a person can run. A button and a virtual switch
// have none. Formatting the haopen line belongs in the command.
func (d Device) Commands() []Command {
	switch d.Route {
	case RouteButton, RouteVirtual:
		return nil
	}
	ch := d.Channels > 1
	cmds := []Command{{Name: "on", Channel: ch}, {Name: "off", Channel: ch}}
	if d.HasTrait("light") {
		cmds = append(cmds, Command{Name: "white"})
	}
	return cmds
}

// Unavailable is why this thing has no on/off. Nil for a device that has one.
func (d Device) Unavailable() error {
	switch d.Route {
	case RouteVirtual:
		return fmt.Errorf("%s is a virtual switch in the eWeLink app", d.Name)
	case RouteButton:
		return fmt.Errorf("%s is a scene button and has no on/off", d.Name)
	default:
		return nil
	}
}

// About is the short capability line, taken from the thing record.
func (d Device) About() string {
	switch d.Route {
	case RouteVirtual:
		return "virtual switch"
	case RouteButton:
		if d.Channels > 1 {
			return fmt.Sprintf("%d buttons", d.Channels)
		}
		return "scene button"
	}
	parts := []string{}
	if d.Product != "" {
		parts = append(parts, d.Product)
	}
	if d.Channels > 1 {
		parts = append(parts, fmt.Sprintf("%dch", d.Channels))
	}
	for _, tr := range d.Traits {
		if tr == "switch" {
			continue
		}
		parts = append(parts, tr)
	}
	if len(parts) == 0 {
		return "lan"
	}
	return strings.Join(parts, " ")
}

// State is the latest on/off and sensor reading we have for this thing.
func (d Device) State() string {
	var parts []string
	if len(d.Names) == len(d.Switches) && len(d.Switches) > 0 {
		for i, name := range d.Names {
			parts = append(parts, name+" "+d.Switches[i])
		}
	} else if len(d.Switches) == 1 {
		parts = append(parts, d.Switches[0])
	} else if len(d.Switches) > 1 {
		parts = append(parts, strings.Join(d.Switches, " "))
	}
	if d.Temp != "" {
		parts = append(parts, d.Temp)
	}
	if d.Hum != "" {
		parts = append(parts, d.Hum)
	}
	return strings.Join(parts, ", ")
}

// ApplyAdvertised folds a decrypted LAN advertisement into the switch state.
func ApplyAdvertised(d *Device, plain string) {
	if d == nil || plain == "" {
		return
	}
	var body struct {
		Switch   string `json:"switch"`
		Switches []struct {
			Switch string `json:"switch"`
			Outlet int    `json:"outlet"`
		} `json:"switches"`
	}
	if json.Unmarshal([]byte(plain), &body) != nil {
		return
	}
	if body.Switch != "" && len(body.Switches) == 0 {
		d.Switches = []string{body.Switch}
		if d.Channels == 0 {
			d.Channels = 1
		}
		return
	}
	n := len(d.Switches)
	for _, sw := range body.Switches {
		if sw.Outlet+1 > n {
			n = sw.Outlet + 1
		}
	}
	if n == 0 {
		return
	}
	next := make([]string, n)
	copy(next, d.Switches)
	for _, sw := range body.Switches {
		if sw.Outlet >= 0 && sw.Outlet < len(next) {
			next[sw.Outlet] = sw.Switch
		}
	}
	d.Switches = next
}
