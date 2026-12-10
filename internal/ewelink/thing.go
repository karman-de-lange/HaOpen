package ewelink

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// deviceFromItem reads one thing record. Link comes from the record itself:
// a firmware version means the device speaks eWeLink LAN, a parent with no
// firmware is a button paired to another device, and neither is a virtual
// device that exists only in the cloud.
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
		d.Link = "remote"
	case !hasFW:
		d.Link = "cloud"
	default:
		d.Link = "lan"
	}
	if rawSw, ok := item.Params["switches"]; ok {
		var list []struct {
			Switch string `json:"switch"`
			Outlet int    `json:"outlet"`
		}
		if json.Unmarshal(rawSw, &list) == nil && len(list) > 0 {
			d.Kind = "switches"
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
		d.Kind = "switch"
		d.Channels = 1
		d.Switches = []string{sw}
	}
	if d.Link == "remote" {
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
	if d.Link == "remote" {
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

// ViaCloud is the path for a device whose home has nothing on this subnet.
// A home that already answered discovery stays on the LAN, including when one
// of its devices was missed.
func (d Device) ViaCloud(all []Device) bool {
	if d.Link == "remote" || d.IP != "" {
		return false
	}
	local := map[string]bool{}
	for _, o := range all {
		if o.IP != "" {
			local[o.Home] = true
		}
	}
	if len(local) == 0 {
		return d.Online
	}
	return !local[d.Home]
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

// Commands are the lines a person can run for this device.
func (d Device) Commands() []string {
	if d.Link == "cloud" || d.Link == "remote" {
		return nil
	}
	q := d.Name
	if strings.ContainsAny(q, " \t\"()") {
		q = strconv.Quote(q)
	}
	var cmds []string
	if d.Channels > 1 {
		cmds = append(cmds,
			fmt.Sprintf("haopen %s on <1-%d>", q, d.Channels),
			fmt.Sprintf("haopen %s off <1-%d>", q, d.Channels),
		)
	} else {
		cmds = append(cmds,
			fmt.Sprintf("haopen %s on", q),
			fmt.Sprintf("haopen %s off", q),
		)
	}
	if d.HasTrait("light") {
		cmds = append(cmds, fmt.Sprintf("haopen %s white <brightness 1-100> <warmth 0-255>", q))
	}
	return cmds
}

// RefuseLAN reports why this thing cannot take a local on/off command.
func (d Device) RefuseLAN() error {
	switch d.Link {
	case "cloud":
		return fmt.Errorf("%s is a virtual switch in the eWeLink app", d.Name)
	case "remote":
		return fmt.Errorf("%s is a scene button and has no LAN switch", d.Name)
	default:
		return nil
	}
}

// About is the short capability line, taken from the thing record.
func (d Device) About() string {
	switch d.Link {
	case "cloud":
		return "virtual switch"
	case "remote":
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
