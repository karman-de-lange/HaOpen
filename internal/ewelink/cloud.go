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
	"strings"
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

func regionForCountry(country string) string {
	switch country {
	case "+86":
		return "cn"
	case "+1":
		return "us"
	default:
		return "eu"
	}
}

type apiError struct {
	Error  int             `json:"error"`
	Msg    string          `json:"msg"`
	Data   json.RawMessage `json:"data"`
	Region string          `json:"region"`
}

func (e apiError) regionFromData() string {
	if e.Region != "" {
		return e.Region
	}
	var box struct {
		Region string `json:"region"`
	}
	_ = json.Unmarshal(e.Data, &box)
	return box.Region
}

func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func Login(account, password, country, appID, appSecret string) (Store, error) {
	region := regionForCountry(country)
	body := map[string]string{
		"password":    password,
		"countryCode": country,
	}
	if strings.Contains(account, "@") {
		body["email"] = account
	} else {
		body["phoneNumber"] = account
	}
	// Struct-like order is not guaranteed for a map. Build the JSON by hand
	// so the signed bytes are the bytes that are sent.
	raw, err := orderedLoginJSON(body)
	if err != nil {
		return Store{}, err
	}

	var s Store
	s.AppID = appID
	s.AppSecret = appSecret
	for attempt := 0; attempt < 2; attempt++ {
		host, err := apiHost(region)
		if err != nil {
			return Store{}, err
		}
		req, err := http.NewRequest(http.MethodPost, host+"/v2/user/login", bytes.NewReader(raw))
		if err != nil {
			return Store{}, err
		}
		req.Header.Set("Authorization", "Sign "+signBody(appSecret, raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CK-Appid", appID)
		resp, err := doJSON(req)
		if err != nil {
			return Store{}, err
		}
		if resp.Error == 10004 {
			next := resp.regionFromData()
			if next == "" || next == region {
				return Store{}, fmt.Errorf("eWeLink login region mismatch")
			}
			region = next
			continue
		}
		if resp.Error != 0 {
			return Store{}, fmt.Errorf("eWeLink login: %s (%d)", resp.Msg, resp.Error)
		}
		var data struct {
			AT   string `json:"at"`
			User struct {
				APIKey string `json:"apikey"`
			} `json:"user"`
		}
		if err := json.Unmarshal(resp.Data, &data); err != nil {
			return Store{}, err
		}
		if data.AT == "" {
			return Store{}, fmt.Errorf("eWeLink login returned no token")
		}
		s.Region = region
		s.AT = data.AT
		s.APIKey = data.User.APIKey
		devices, err := fetchDevices(s)
		if err != nil {
			return Store{}, err
		}
		s.Devices = devices
		return s, nil
	}
	return Store{}, fmt.Errorf("eWeLink login failed")
}

func orderedLoginJSON(fields map[string]string) ([]byte, error) {
	// Country, then whichever account field, then password. The server signs
	// the raw body, so this only has to be valid JSON, not a particular order.
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	write := func(k, v string) {
		if !first {
			b.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(v)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	write("countryCode", fields["countryCode"])
	if v, ok := fields["email"]; ok {
		write("email", v)
	}
	if v, ok := fields["phoneNumber"]; ok {
		write("phoneNumber", v)
	}
	write("password", fields["password"])
	b.WriteByte('}')
	return b.Bytes(), nil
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
	host, err := apiHost(s.Region)
	if err != nil {
		return nil, err
	}
	var all []Device
	begin := 0
	for pages := 0; pages < 20; pages++ {
		url := fmt.Sprintf("%s/v2/device/thing?num=30&beginIndex=%d", host, begin)
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+s.AT)
		req.Header.Set("X-CK-Appid", s.AppID)
		resp, err := doJSON(req)
		if err != nil {
			return nil, err
		}
		if resp.Error != 0 {
			return nil, fmt.Errorf("eWeLink devices: %s (%d)", resp.Msg, resp.Error)
		}
		var data struct {
			ThingList []struct {
				ItemData struct {
					Name      string `json:"name"`
					DeviceID  string `json:"deviceid"`
					APIKey    string `json:"apikey"`
					DeviceKey string `json:"devicekey"`
					Extra     struct {
						Model string `json:"model"`
					} `json:"extra"`
					Params map[string]any `json:"params"`
				} `json:"itemData"`
			} `json:"thingList"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal(resp.Data, &data); err != nil {
			return nil, err
		}
		if len(data.ThingList) == 0 {
			break
		}
		for _, item := range data.ThingList {
			d := item.ItemData
			if d.DeviceID == "" {
				continue
			}
			kind := "switch"
			if _, ok := d.Params["switches"]; ok {
				kind = "switches"
			}
			all = append(all, Device{
				Name:   d.Name,
				ID:     d.DeviceID,
				Key:    d.DeviceKey,
				APIKey: d.APIKey,
				Kind:   kind,
				Model:  d.Extra.Model,
			})
		}
		begin += len(data.ThingList)
		if data.Total > 0 && begin >= data.Total {
			break
		}
		if len(data.ThingList) < 30 {
			break
		}
	}
	return all, nil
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
