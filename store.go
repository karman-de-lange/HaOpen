package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// dataDir holds the eWeLink token and device keys. Recompiling the binary
// must not delete it, or the plugs have to be signed in again.
const dataDir = "data"

type store struct {
	Region    string   `json:"region"`
	AppID     string   `json:"appId"`
	AppSecret string   `json:"appSecret"`
	AT        string   `json:"at"`
	APIKey    string   `json:"apiKey"`
	Devices   []device `json:"devices"`
}

type device struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Key    string `json:"key"`
	APIKey string `json:"apiKey"`
	Kind   string `json:"kind"` // "switch" or "switches"
	Model  string `json:"model,omitempty"`
	IP     string `json:"ip,omitempty"`
	Port   int    `json:"port,omitempty"`
}

func storePath() string {
	return filepath.Join(dataDir, "auth.json")
}

func loadStore() (store, error) {
	b, err := os.ReadFile(storePath())
	if err != nil {
		return store{}, err
	}
	var s store
	if err := json.Unmarshal(b, &s); err != nil {
		return store{}, err
	}
	return s, nil
}

func saveStore(s store) error {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(storePath(), b, 0600)
}
