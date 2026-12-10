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
			prev := out[id]
			if f.IP != "" {
				prev.IP = f.IP
			}
			if f.Port != 0 {
				prev.Port = f.Port
			}
			if f.Raw != "" {
				prev.Raw = f.Raw
				prev.IV = f.IV
			}
			out[id] = prev
		}
	}
}

func SwitchLAN(d Device, on bool, outlet int) (string, error) {
	command, data := controlPayload(d, on, outlet)
	if err := postLAN(d, command, data); err != nil {
		return "", err
	}
	return onOff(on), nil
}

// SetWhite turns a dual-white bulb on at a brightness and warmth.
// Brightness is 1 to 100. Warmth is 0 to 255, cool to warm.
func SetWhite(d Device, br, ct int) (string, error) {
	data, err := whitePayload(d, br, ct)
	if err != nil {
		return "", err
	}
	if err := postLAN(d, "switch", data); err != nil {
		return "", err
	}
	return fmt.Sprintf("white %d %d", br, ct), nil
}

func controlPayload(d Device, on bool, outlet int) (string, any) {
	command := d.Kind
	if command == "" {
		command = "switch"
	}
	if command == "switches" || outlet > 0 {
		return "switches", switchesBody{Switches: []outletState{{Switch: onOff(on), Outlet: outlet}}}
	}
	return "switch", switchBody{Switch: onOff(on)}
}

func whitePayload(d Device, br, ct int) (any, error) {
	if !d.HasTrait("light") {
		return nil, fmt.Errorf("%s has no brightness", d.Name)
	}
	if br < 1 || br > 100 {
		return nil, fmt.Errorf("brightness is 1 to 100")
	}
	if ct < 0 || ct > 255 {
		return nil, fmt.Errorf("warmth is 0 to 255")
	}
	return map[string]any{
		"switch": "on",
		"ltype":  "white",
		"white":  map[string]int{"br": br, "ct": ct},
	}, nil
}

func postLAN(d Device, command string, data any) error {
	if err := d.RefuseLAN(); err != nil {
		return err
	}
	if d.Key == "" {
		return fmt.Errorf("%s has no device key, run haopen login again", d.Name)
	}
	if d.IP == "" {
		if d.Link == "lan" && !d.Online {
			return fmt.Errorf("%s is offline", d.Name)
		}
		return fmt.Errorf("%s is not visible on the LAN", d.Name)
	}
	port := d.Port
	if port == 0 {
		port = 8081
	}
	enc, iv, err := encryptJSON(data, d.Key)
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
	url := fmt.Sprintf("http://%s:%d/zeroconf/%s", d.IP, port, command)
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

type switchBody struct {
	Switch string `json:"switch"`
}

type switchesBody struct {
	Switches []outletState `json:"switches"`
}

type outletState struct {
	Switch string `json:"switch"`
	Outlet int    `json:"outlet"`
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
