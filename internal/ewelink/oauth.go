package ewelink

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"time"
)

// DefaultRedirect is the local address login listens on. The eWeLink app's
// Redirect URL must be this exact string.
const DefaultRedirect = "http://127.0.0.1:18765/callback"

// Login opens the eWeLink OAuth page. A Standard Role app cannot call
// /v2/user/login, so the browser sign-in returns a code and that code is
// exchanged at /v2/user/oauth/token.
func Login(appID, appSecret, redirectURL string) (Store, error) {
	state := randomString(16)
	seq := fmt.Sprintf("%d", time.Now().UnixMilli())
	q := url.Values{}
	q.Set("clientId", appID)
	q.Set("seq", seq)
	q.Set("authorization", signBody(appSecret, []byte(appID+"_"+seq)))
	q.Set("redirectUrl", redirectURL)
	q.Set("grantType", "authorization_code")
	q.Set("state", state)
	q.Set("nonce", randomString(8))
	q.Set("showQRCode", "false")
	page := "https://c2ccdn.coolkit.cc/oauth/index.html?" + q.Encode()

	code, region, err := waitCode(redirectURL, state, page)
	if err != nil {
		return Store{}, err
	}
	s := Store{
		Region:      region,
		AppID:       appID,
		AppSecret:   appSecret,
		RedirectURL: redirectURL,
	}
	if err := exchangeCode(&s, code); err != nil {
		return Store{}, err
	}
	devices, err := fetchDevices(s)
	if err != nil {
		return Store{}, err
	}
	s.Devices = devices
	return s, nil
}

func exchangeCode(s *Store, code string) error {
	host, err := apiHost(s.Region)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		Code        string `json:"code"`
		RedirectURL string `json:"redirectUrl"`
		GrantType   string `json:"grantType"`
	}{code, s.RedirectURL, "authorization_code"})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, host+"/v2/user/oauth/token", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Sign "+signBody(s.AppSecret, raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CK-Appid", s.AppID)
	resp, err := doJSON(req)
	if err != nil {
		return err
	}
	if resp.Error != 0 {
		return fmt.Errorf("eWeLink token: %s (%d)", resp.Msg, resp.Error)
	}
	var data struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return err
	}
	if data.AccessToken == "" {
		return fmt.Errorf("eWeLink token response had no access token")
	}
	s.AT = data.AccessToken
	s.RT = data.RefreshToken
	return nil
}

func waitCode(redirectURL, state, page string) (code, region string, err error) {
	u, err := url.Parse(redirectURL)
	if err != nil {
		return "", "", err
	}
	if u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return "", "", fmt.Errorf("redirect URL must be http://127.0.0.1:<port>/...")
	}
	addr := u.Host
	if u.Port() == "" {
		addr += ":80"
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", "", fmt.Errorf("listen on %s: %w", addr, err)
	}

	type result struct {
		code   string
		region string
	}
	got := make(chan result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != state {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		code := r.URL.Query().Get("code")
		region := r.URL.Query().Get("region")
		if code == "" || region == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, "Signed in. You can close this tab.")
		select {
		case got <- result{code, region}:
		default:
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	fmt.Fprintln(os.Stderr, page)
	_ = exec.Command("open", page).Start()
	select {
	case r := <-got:
		return r.code, r.region, nil
	case <-time.After(3 * time.Minute):
		return "", "", fmt.Errorf("timed out waiting for the eWeLink redirect")
	}
}

func randomString(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
