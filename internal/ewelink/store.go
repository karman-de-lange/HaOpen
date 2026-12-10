package ewelink

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// dataDir holds the eWeLink token and device keys. Recompiling the binary
// must not delete it, or the plugs have to be signed in again.
const dataDir = "data"

type Store struct {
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
	Name     string   `json:"name"`
	Home     string   `json:"home,omitempty"`
	ID       string   `json:"id"`
	Key      string   `json:"key"`
	APIKey   string   `json:"apiKey"`
	Kind     string   `json:"kind"` // "switch" or "switches"
	Model    string   `json:"model,omitempty"`
	Product  string   `json:"product,omitempty"`
	UIID     int      `json:"uiid,omitempty"`
	Link     string   `json:"link,omitempty"` // lan, cloud, remote
	Online   bool     `json:"online"`
	Parent   string   `json:"parent,omitempty"`
	Channels int      `json:"channels,omitempty"`
	Names    []string `json:"channelNames,omitempty"`
	Traits   []string `json:"traits,omitempty"`
	Switches []string `json:"switches,omitempty"`
	Temp     string   `json:"temp,omitempty"`
	Hum      string   `json:"hum,omitempty"`
	IP       string   `json:"ip,omitempty"`
	Port     int      `json:"port,omitempty"`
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
	return s, nil
}

func SaveStore(s Store) error {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(StorePath(), b, 0600)
}
