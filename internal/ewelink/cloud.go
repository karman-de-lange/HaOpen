package ewelink

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

func apiHost(region string) (string, error) {
	switch region {
	case "cn":
		return "https://cn-apia.coolkit.cn", nil
	case "as":
		return "https://as-apia.coolkit.cc", nil
	case "us":
		return "https://us-apia.coolkit.cc", nil
	case "eu":
		return "https://eu-apia.coolkit.cc", nil
	default:
		return "", fmt.Errorf("unknown eWeLink region %q", region)
	}
}

type apiError struct {
	Error int             `json:"error"`
	Msg   string          `json:"msg"`
	Data  json.RawMessage `json:"data"`
}

func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func RefreshDevices(s Store) (Store, error) {
	next, err := fetchDevices(s)
	if err != nil {
		return s, err
	}
	old := map[string]Device{}
	for _, d := range s.Devices {
		old[d.ID] = d
	}
	for i := range next {
		if prev, ok := old[next[i].ID]; ok {
			next[i].IP = prev.IP
			next[i].Port = prev.Port
		}
	}
	s.Devices = next
	return s, nil
}

func fetchDevices(s Store) ([]Device, error) {
	homes, err := fetchHomes(s)
	if err != nil {
		return nil, err
	}
	var all []Device
	seen := map[string]bool{}
	for _, home := range homes {
		list, err := fetchHomeThings(s, home.id)
		if err != nil {
			return nil, err
		}
		for _, d := range list {
			if seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			d.Home = home.name
			all = append(all, d)
		}
	}
	return all, nil
}

type home struct {
	id   string
	name string
}

func fetchHomes(s Store) ([]home, error) {
	resp, err := getAPI(s, "/v2/family")
	if err != nil {
		return nil, err
	}
	var data struct {
		FamilyList []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"familyList"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, err
	}
	if len(data.FamilyList) == 0 {
		return []home{{name: ""}}, nil
	}
	homes := make([]home, 0, len(data.FamilyList))
	for _, f := range data.FamilyList {
		homes = append(homes, home{id: f.ID, name: f.Name})
	}
	return homes, nil
}

func fetchHomeThings(s Store, familyID string) ([]Device, error) {
	q := url.Values{}
	q.Set("num", "0")
	if familyID != "" {
		q.Set("familyid", familyID)
	}
	resp, err := getAPI(s, "/v2/device/thing?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var data struct {
		ThingList []struct {
			ItemType int             `json:"itemType"`
			ItemData json.RawMessage `json:"itemData"`
		} `json:"thingList"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, err
	}
	// num=0 is the whole list. A beginIndex of 0 skips things whose index is
	// below 1, and this account has those.
	if data.Total > len(data.ThingList) {
		return nil, fmt.Errorf("eWeLink returned %d of %d things", len(data.ThingList), data.Total)
	}
	var all []Device
	for _, item := range data.ThingList {
		if item.ItemType != 1 && item.ItemType != 2 {
			continue
		}
		d, ok := deviceFromItem(item.ItemData)
		if !ok {
			continue
		}
		all = append(all, d)
	}
	return all, nil
}

// CloudSwitch sets a device through the eWeLink cloud. Used when the device's
// home is on another IP range and did not answer local discovery.
func CloudSwitch(s Store, d Device, on bool, outlet int) (string, error) {
	if !d.Online {
		return "", fmt.Errorf("%s is offline", d.Name)
	}
	_, data := controlPayload(d, on, outlet)
	if err := postStatus(s, d, data); err != nil {
		return "", err
	}
	return onOff(on), nil
}

// CloudWhite sets brightness and warmth through the cloud.
func CloudWhite(s Store, d Device, br, ct int) (string, error) {
	if !d.Online {
		return "", fmt.Errorf("%s is offline", d.Name)
	}
	data, err := whitePayload(d, br, ct)
	if err != nil {
		return "", err
	}
	if err := postStatus(s, d, data); err != nil {
		return "", err
	}
	return fmt.Sprintf("white %d %d", br, ct), nil
}

func postStatus(s Store, d Device, params any) error {
	host, err := apiHost(s.Region)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{
		"type":   1,
		"id":     d.ID,
		"params": params,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, host+"/v2/device/thing/status", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.AT)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CK-Appid", s.AppID)
	resp, err := doJSON(req)
	if err != nil {
		return err
	}
	if resp.Error != 0 {
		return fmt.Errorf("%s: %s (%d)", d.Name, resp.Msg, resp.Error)
	}
	return nil
}

func getAPI(s Store, path string) (apiError, error) {
	host, err := apiHost(s.Region)
	if err != nil {
		return apiError{}, err
	}
	req, err := http.NewRequest(http.MethodGet, host+path, nil)
	if err != nil {
		return apiError{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.AT)
	req.Header.Set("X-CK-Appid", s.AppID)
	resp, err := doJSON(req)
	if err != nil {
		return apiError{}, err
	}
	if resp.Error != 0 {
		return apiError{}, fmt.Errorf("eWeLink %s: %s (%d)", path, resp.Msg, resp.Error)
	}
	return resp, nil
}

func doJSON(req *http.Request) (apiError, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return apiError{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return apiError{}, err
	}
	if res.StatusCode == http.StatusUnauthorized {
		return apiError{}, fmt.Errorf("eWeLink token expired, run: haopen login")
	}
	var out apiError
	if err := json.Unmarshal(b, &out); err != nil {
		return apiError{}, fmt.Errorf("eWeLink %s: %s", res.Status, bytes.TrimSpace(b))
	}
	return out, nil
}
