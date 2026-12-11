package ewelink

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// dataDir holds the eWeLink token and device keys. Recompiling the binary
// must not delete it, or the plugs have to be signed in again.
const dataDir = "data"

// storeVersion 2 is the route stamp. Older files used link "cloud" for a
// virtual switch and "remote" for a scene button.
const storeVersion = 2

const (
	RouteLAN     = "lan"
	RouteCloud   = "cloud"
	RouteOffline = "offline"
	RouteButton  = "button"
	RouteVirtual = "virtual"
)

type Store struct {
	Version     int      `json:"v,omitempty"`
	Region      string   `json:"region"`
	AppID       string   `json:"appId"`
	AppSecret   string   `json:"appSecret"`
	RedirectURL string   `json:"redirectUrl,omitempty"`
	AT          string   `json:"at"`
	RT          string   `json:"rt,omitempty"`
	APIKey      string   `json:"apiKey"`
	Devices     []Device `json:"devices"`
}

type Device struct {
	Name    string `json:"name"`
	Home    string `json:"home,omitempty"`
	ID      string `json:"id"`
	Key     string `json:"key"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model,omitempty"`
	Product string `json:"product,omitempty"`
	UIID    int    `json:"uiid,omitempty"`
	// Route is stamped after discovery: lan, cloud, offline, button, virtual.
	// The JSON name stays "link" so an older auth file still loads.
	Route      string   `json:"link,omitempty"`
	Online     bool     `json:"online"`
	Parent     string   `json:"parent,omitempty"`
	Channels   int      `json:"channels,omitempty"`
	Names      []string `json:"channelNames,omitempty"`
	Traits     []string `json:"traits,omitempty"`
	Switches   []string `json:"switches,omitempty"`
	Temp       string   `json:"temp,omitempty"`
	Hum        string   `json:"hum,omitempty"`
	Brightness *int     `json:"brightness,omitempty"`
	Warmth     *int     `json:"warmth,omitempty"`
	Celsius    *float64 `json:"celsius,omitempty"`
	Humidity   *float64 `json:"humidity,omitempty"`
	Meters     []Meter  `json:"meters,omitempty"`
	IP         string   `json:"ip,omitempty"`
	Port       int      `json:"port,omitempty"`
}

// Meter is one channel's electrical reading. A nil field was not reported.
// Watts, volts and amps are the ordinary units. Wh is watt-hours.
type Meter struct {
	Watts *float64 `json:"w,omitempty"`
	Volts *float64 `json:"v,omitempty"`
	Amps  *float64 `json:"a,omitempty"`
	Wh    *float64 `json:"wh,omitempty"`
}

func StorePath() string {
	return filepath.Join(dataDir, "auth.json")
}

func LoadStore() (Store, error) {
	b, err := os.ReadFile(StorePath())
	if err != nil {
		return Store{}, err
	}
	var s Store
	if err := json.Unmarshal(b, &s); err != nil {
		return Store{}, err
	}
	migrateStore(&s)
	normalizeDevices(&s)
	return s, nil
}

func migrateStore(s *Store) {
	if s.Version >= storeVersion {
		return
	}
	for i := range s.Devices {
		switch s.Devices[i].Route {
		case "remote":
			s.Devices[i].Route = RouteButton
		case "cloud":
			s.Devices[i].Route = RouteVirtual
		}
	}
	s.Version = storeVersion
}

func normalizeDevices(s *Store) {
	for i := range s.Devices {
		if s.Devices[i].UIID != 138 {
			continue
		}
		s.Devices[i].Channels = 1
		if len(s.Devices[i].Switches) > 1 {
			s.Devices[i].Switches = s.Devices[i].Switches[:1]
		}
	}
}

// CopyReadings copies temperature, humidity and power from a fresh cloud
// list onto the devices Home is already bridging. Switches and routes stay.
func CopyReadings(dst, src []Device) {
	byID := make(map[string]Device, len(src))
	for _, d := range src {
		byID[d.ID] = d
	}
	for i := range dst {
		n, ok := byID[dst[i].ID]
		if !ok {
			continue
		}
		dst[i].Temp = n.Temp
		dst[i].Hum = n.Hum
		dst[i].Celsius = n.Celsius
		dst[i].Humidity = n.Humidity
		dst[i].Brightness = n.Brightness
		dst[i].Warmth = n.Warmth
		dst[i].Meters = n.Meters
	}
}

// Meter is the reading for one channel. An unknown channel is empty.
func (d Device) Meter(outlet int) Meter {
	if outlet < 0 || outlet >= len(d.Meters) {
		return Meter{}
	}
	return d.Meters[outlet]
}

// MergeAddresses copies a LAN address onto a refreshed record.
// An empty address does not wipe one a scan already found.
// A cloud refresh has no address of its own. Button and virtual routes
// stay what the thing record said they are.
func MergeAddresses(dst, src []Device) {
	old := make(map[string]Device, len(src))
	for _, d := range src {
		old[d.ID] = d
	}
	for i := range dst {
		prev, ok := old[dst[i].ID]
		if !ok {
			continue
		}
		switch dst[i].Route {
		case RouteButton, RouteVirtual:
			continue
		}
		if prev.IP != "" {
			dst[i].IP = prev.IP
		}
		if prev.Port != 0 {
			dst[i].Port = prev.Port
		}
		switch prev.Route {
		case RouteLAN, RouteCloud, RouteOffline:
			dst[i].Route = prev.Route
		}
	}
}

func SaveStore(s Store) error {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	if s.Version < storeVersion {
		s.Version = storeVersion
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeAtomic(StorePath(), b, 0600)
}

// writeAtomic replaces path by renaming a temp file in the same directory.
// A crash mid-write must not leave a truncated auth file as the real one.
func writeAtomic(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".auth-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	done = true
	return nil
}
