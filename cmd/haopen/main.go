package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"haopen/internal/ewelink"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "login":
		err = cmdLogin()
	case "devices":
		err = cmdDevices()
	case "on", "off":
		err = cmdSwitch(os.Args[1] == "on", os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `haopen switches stock eWeLink devices on the local network.

  haopen login
  haopen devices
  haopen on  <name>
  haopen off <name>
  haopen on  <name> <channel>

Channel numbers start at 1. The sign-in is once. Keys stay in %s.
`, ewelink.StorePath())
}

func cmdLogin() error {
	prev, _ := ewelink.LoadStore()
	in := bufio.NewReader(os.Stdin)
	account, err := ask(in, "eWeLink email or phone: ")
	if err != nil {
		return err
	}
	password, err := askSecret("password: ")
	if err != nil {
		return err
	}
	country := "+27"
	if c, err := ask(in, "country code [+27]: "); err != nil {
		return err
	} else if c != "" {
		country = c
	}
	if !strings.HasPrefix(country, "+") {
		country = "+" + country
	}
	appID := prev.AppID
	appSecret := prev.AppSecret
	if appID == "" {
		appID, err = ask(in, "eWeLink app id: ")
		if err != nil {
			return err
		}
	}
	if appSecret == "" {
		appSecret, err = askSecret("eWeLink app secret: ")
		if err != nil {
			return err
		}
	}
	s, err := ewelink.Login(account, password, country, appID, appSecret)
	if err != nil {
		return err
	}
	// Keep addresses already learned on this network.
	old := map[string]ewelink.Device{}
	for _, d := range prev.Devices {
		old[d.ID] = d
	}
	for i := range s.Devices {
		if p, ok := old[s.Devices[i].ID]; ok {
			s.Devices[i].IP = p.IP
			s.Devices[i].Port = p.Port
		}
	}
	if err := ewelink.SaveStore(s); err != nil {
		return err
	}
	fmt.Printf("signed in, %d devices\n", len(s.Devices))
	for _, d := range s.Devices {
		key := "key ok"
		if d.Key == "" {
			key = "no lan key"
		}
		fmt.Printf("  %s  %s  %s\n", d.Name, d.ID, key)
	}
	return nil
}

func cmdDevices() error {
	s, err := ewelink.LoadStore()
	if err != nil {
		return fmt.Errorf("not signed in, run: haopen login")
	}
	if s.AT != "" {
		if next, err := ewelink.RefreshDevices(s); err != nil {
			fmt.Fprintf(os.Stderr, "cloud list skipped: %v\n", err)
		} else {
			s = next
		}
	}
	found, err := ewelink.ScanLAN(3 * time.Second)
	if err != nil {
		return err
	}
	for i := range s.Devices {
		f, ok := found[s.Devices[i].ID]
		if !ok {
			continue
		}
		if f.IP != "" {
			s.Devices[i].IP = f.IP
		}
		if f.Port != 0 {
			s.Devices[i].Port = f.Port
		}
	}
	if err := ewelink.SaveStore(s); err != nil {
		return err
	}
	if len(s.Devices) == 0 {
		fmt.Println("no devices on this account")
		return nil
	}
	for _, d := range s.Devices {
		where := "not on lan"
		if d.IP != "" {
			port := d.Port
			if port == 0 {
				port = 8081
			}
			where = fmt.Sprintf("%s:%d", d.IP, port)
		}
		extra := ""
		if f, ok := found[d.ID]; ok {
			if state := ewelink.DecryptTXT(f, d.Key); state != "" {
				extra = "  " + state
			}
		}
		fmt.Printf("%s  %s  %s%s\n", d.Name, d.ID, where, extra)
	}
	return nil
}

func cmdSwitch(on bool, args []string) error {
	name, outlet, ip, err := parseSwitchArgs(args)
	if err != nil {
		return err
	}
	s, err := ewelink.LoadStore()
	if err != nil {
		return fmt.Errorf("not signed in, run: haopen login")
	}
	d, err := findDevice(s.Devices, name)
	if err != nil {
		return err
	}
	if ip != "" {
		d.IP = ip
		if d.Port == 0 {
			d.Port = 8081
		}
	}
	if d.IP == "" {
		found, err := ewelink.ScanLAN(3 * time.Second)
		if err != nil {
			return err
		}
		if f, ok := found[d.ID]; ok && f.IP != "" {
			d.IP = f.IP
			if f.Port != 0 {
				d.Port = f.Port
			}
		}
	}
	state, err := ewelink.SwitchLAN(d, on, outlet)
	if err != nil {
		return err
	}
	for i := range s.Devices {
		if s.Devices[i].ID == d.ID {
			s.Devices[i].IP = d.IP
			s.Devices[i].Port = d.Port
		}
	}
	if err := ewelink.SaveStore(s); err != nil {
		return err
	}
	fmt.Printf("%s %s\n", d.Name, state)
	return nil
}

func parseSwitchArgs(args []string) (name string, outlet int, ip string, err error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--ip" {
			if i+1 >= len(args) {
				return "", 0, "", fmt.Errorf("missing address after --ip")
			}
			i++
			ip = args[i]
			continue
		}
		pos = append(pos, args[i])
	}
	if len(pos) == 0 || len(pos) > 2 {
		return "", 0, "", fmt.Errorf("usage: haopen on <name> [channel]")
	}
	name = pos[0]
	if len(pos) == 2 {
		n, nerr := strconv.Atoi(pos[1])
		if nerr != nil || n < 1 {
			return "", 0, "", fmt.Errorf("channel starts at 1")
		}
		outlet = n - 1
	}
	return name, outlet, ip, nil
}

func findDevice(devices []ewelink.Device, name string) (ewelink.Device, error) {
	var exact, partial []ewelink.Device
	low := strings.ToLower(name)
	for _, d := range devices {
		if strings.EqualFold(d.ID, name) || strings.EqualFold(d.Name, name) {
			exact = append(exact, d)
			continue
		}
		if strings.Contains(strings.ToLower(d.Name), low) {
			partial = append(partial, d)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return ewelink.Device{}, fmt.Errorf("%q matches more than one device", name)
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	if len(partial) > 1 {
		return ewelink.Device{}, fmt.Errorf("%q matches more than one device", name)
	}
	return ewelink.Device{}, fmt.Errorf("no device %q, run: haopen devices", name)
}

func ask(in *bufio.Reader, prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	s, err := in.ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

func askSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	restore, err := echoOff()
	if err == nil {
		defer restore()
	}
	in := bufio.NewReader(os.Stdin)
	s, err := in.ReadString('\n')
	fmt.Fprintln(os.Stderr)
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

func echoOff() (func(), error) {
	off := exec.Command("stty", "-echo")
	off.Stdin = os.Stdin
	if err := off.Run(); err != nil {
		return nil, err
	}
	return func() {
		on := exec.Command("stty", "echo")
		on.Stdin = os.Stdin
		_ = on.Run()
	}, nil
}
