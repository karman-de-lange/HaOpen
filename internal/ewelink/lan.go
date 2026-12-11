package ewelink

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type Found struct {
	IP   string
	Port int
	Raw  string
	IV   string
	// Seq is the device's own counter from the advertisement. A lower
	// value is an older status, even when the packet arrives later.
	Seq int64
}

// Sighting is one device inside one mDNS packet. The listener and the
// query both send these, and neither closes the channel.
type Sighting struct {
	ID    string
	Found Found
}

// scanLAN asks the local network for stock eWeLink devices. They answer
// mDNS as _ewelink._tcp. The query sets the unicast-response bit so the
// reply comes back to this socket instead of requiring port 5353.
func ScanLAN(timeout time.Duration) (map[string]Found, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(1 << 16)

	q := mdnsQuery("_ewelink._tcp.local")
	dst := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
	if _, err := conn.WriteToUDP(q, dst); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	out := map[string]Found{}
	buf := make([]byte, 9000)
	for {
		_ = conn.SetReadDeadline(deadline)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return out, nil
			}
			return out, err
		}
		for id, f := range parseMDNS(buf[:n]) {
			out[id] = mergeFound(out[id], f)
		}
	}
}

// mergeFound keeps one device's newest advertisement. Address fields fill
// in as packets arrive. The encrypted body stays with the higher sequence,
// so a late copy of an older status does not replace the one after it.
func mergeFound(prev, f Found) Found {
	if f.IP != "" {
		prev.IP = f.IP
	}
	if f.Port != 0 {
		prev.Port = f.Port
	}
	if f.Raw == "" {
		return prev
	}
	if prev.Raw != "" && prev.Seq != 0 && f.Seq != 0 && f.Seq < prev.Seq {
		return prev
	}
	prev.Raw = f.Raw
	prev.IV = f.IV
	if f.Seq != 0 {
		prev.Seq = f.Seq
	}
	return prev
}

// defaultLANPort is what a stock plug listens on when discovery omits one.
const defaultLANPort = 8081

// ListenPort is the TCP port for a LAN send. Discovery, where, and send
// all treat 0 as the stock default.
func ListenPort(port int) int {
	if port == 0 {
		return defaultLANPort
	}
	return port
}

type Payload struct {
	Switch   string   `json:"switch,omitempty"`
	Switches []Outlet `json:"switches,omitempty"`
	// OperSide is required by a POWR3. The same switches list without it
	// is refused with error 400.
	OperSide int    `json:"operSide,omitempty"`
	LType    string `json:"ltype,omitempty"`
	White    *White `json:"white,omitempty"`
}

type Outlet struct {
	Switch string `json:"switch"`
	Outlet int    `json:"outlet"`
}

type White struct {
	Br int `json:"br"`
	Ct int `json:"ct"`
}

// SwitchPayload builds an on/off body. outlet is 0-based. The LAN path
// comes from the channel count, not from this body.
func (d Device) SwitchPayload(on bool, outlet int) Payload {
	state := onOff(on)
	if d.usesSwitchList() {
		if d.Channels <= 1 {
			outlet = 0
		}
		p := Payload{Switches: []Outlet{{Switch: state, Outlet: outlet}}}
		if d.UIID == 190 {
			p.OperSide = 1
		}
		return p
	}
	return Payload{Switch: state}
}

// WhitePayload builds the dual-white body. These bulbs have no hue.
// Brightness is 1 to 100. Warmth is 0 warm to 100 cool. The bulb
// takes this on /zeroconf/dimmable, and refuses a warmth above 100.
func (d Device) WhitePayload(br, ct int) (Payload, error) {
	if !d.HasTrait("light") {
		return Payload{}, fmt.Errorf("%s has no brightness", d.Name)
	}
	if br < 1 || br > 100 {
		return Payload{}, fmt.Errorf("brightness is 1 to 100")
	}
	if ct < 0 || ct > 100 {
		return Payload{}, fmt.Errorf("warmth is 0 to 100")
	}
	return Payload{
		LType: "white",
		White: &White{Br: br, Ct: ct},
	}, nil
}

func (d Device) lanPath(p Payload) string {
	if p.LType != "" {
		return "dimmable"
	}
	if d.usesSwitchList() {
		return "switches"
	}
	return "switch"
}

// usesSwitchList is the multi-outlet LAN command. A UIID 138 relay is one
// channel, and it still only answers this command, on outlet 0.
// A POWR3 (UIID 190) reports one outlet and still refuses /zeroconf/switch.
func (d Device) usesSwitchList() bool {
	return d.Channels > 1 || d.UIID == 138 || d.UIID == 190
}

// WithIP sets the address for a LAN send. It does not make a button or a
// virtual switch a target, and it does not move a cloud home onto the LAN.
// A missing address is not itself a route; the stamp already chose one.
func (d Device) WithIP(ip string) Device {
	if ip == "" || (d.Route != RouteLAN && d.Route != RouteOffline) {
		return d
	}
	d.IP = ip
	d.Port = ListenPort(d.Port)
	d.Route = RouteLAN
	return d
}

// Send posts params on the stamped route. Anything that is not lan or cloud
// returns an error and does not touch the network. A LAN failure is not
// retried through the cloud.
func (d Device) Send(s Store, p Payload) error {
	if err := d.Unavailable(); err != nil {
		return err
	}
	switch d.Route {
	case RouteLAN:
		return postLAN(d, p)
	case RouteCloud:
		if !d.Online {
			return fmt.Errorf("%s is offline", d.Name)
		}
		return postStatus(s, d, p)
	case RouteOffline:
		return fmt.Errorf("%s is offline", d.Name)
	default:
		return fmt.Errorf("%s has no route, run: haopen list", d.Name)
	}
}

func postLAN(d Device, p Payload) error {
	if d.Key == "" {
		return fmt.Errorf("%s has no device key, run haopen login again", d.Name)
	}
	if d.IP == "" {
		return fmt.Errorf("%s is not visible on the LAN", d.Name)
	}
	port := ListenPort(d.Port)
	enc, iv, err := encryptJSON(p, d.Key)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"sequence":   fmt.Sprintf("%d", time.Now().UnixMilli()),
		"deviceid":   d.ID,
		"selfApikey": "123",
		"encrypt":    true,
		"data":       enc,
		"iv":         iv,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s:%d/zeroconf/%s", d.IP, port, d.lanPath(p))
	var last error
	for try := 0; try < 4; try++ {
		if try > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connection", "close")
		client := &http.Client{Timeout: 5 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			last = err
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
		var resp struct {
			Error int    `json:"error"`
			Data  string `json:"data"`
			IV    string `json:"iv"`
		}
		if err := json.Unmarshal(b, &resp); err != nil {
			return fmt.Errorf("%s: %s", d.Name, bytes.TrimSpace(b))
		}
		if resp.Error != 0 {
			return fmt.Errorf("%s refused the command (%d)", d.Name, resp.Error)
		}
		return nil
	}
	return fmt.Errorf("%s: %w", d.Name, last)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func DecryptTXT(f Found, deviceKey string) string {
	if f.Raw == "" || f.IV == "" || deviceKey == "" {
		return ""
	}
	b, err := decryptData(f.Raw, f.IV, deviceKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// AbsorbScan records one mDNS pass and stamps each route.
// A home that answered stays on the LAN, including a device this pass missed.
// Another firmware home becomes cloud only when some home did answer.
// A pass that heard nobody is not evidence the house left the subnet.
// An IP, a port, or a TXT reply counts as an answer. Button and virtual
// stamps are left as the thing record set them.
func AbsorbScan(devices []Device, found map[string]Found) {
	seen := make([]Device, 0, len(found))
	answered := map[string]bool{}
	for i := range devices {
		f, ok := found[devices[i].ID]
		if !ok {
			continue
		}
		ApplyAdvertised(&devices[i], DecryptTXT(f, devices[i].Key))
		if f.IP != "" || f.Port != 0 || f.Raw != "" {
			answered[devices[i].Home] = true
		}
		if f.IP == "" && f.Port == 0 {
			continue
		}
		d := Device{ID: devices[i].ID, IP: f.IP, Port: f.Port}
		if f.IP != "" {
			d.Port = ListenPort(f.Port)
		}
		seen = append(seen, d)
	}
	MergeAddresses(devices, seen)
	if len(answered) == 0 {
		for i := range devices {
			if devices[i].Route == "" && devices[i].IP != "" {
				devices[i].Route = RouteLAN
			}
		}
		return
	}
	for i := range devices {
		switch devices[i].Route {
		case RouteButton, RouteVirtual:
			continue
		}
		if !answered[devices[i].Home] {
			devices[i].Route = RouteCloud
			continue
		}
		if devices[i].IP == "" {
			devices[i].Route = RouteOffline
			continue
		}
		devices[i].Route = RouteLAN
	}
}
