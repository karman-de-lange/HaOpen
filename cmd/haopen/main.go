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
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	var err error
	switch args[0] {
	case "login":
		err = cmdLogin()
	case "list", "--list", "-l", "devices":
		err = cmdDevices()
	case "help", "--help", "-h":
		usage()
		return
	case "on", "off":
		err = fmt.Errorf("name the device first: haopen <device> %s", args[0])
	default:
		err = cmdDevice(args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `haopen switches stock eWeLink devices on the local network.

  haopen list
  haopen <device>
  haopen <device> on [channel]
  haopen <device> off [channel]
  haopen <device> white <brightness> <warmth>
  haopen login

Name a device to see the commands it accepts. Channel numbers start at 1.
Brightness is 1 to 100. Warmth is 0 (cool) to 255 (warm), on a white bulb.
The sign-in is once. Keys stay in %s.
`, ewelink.StorePath())
}

func cmdLogin() error {
	prev, _ := ewelink.LoadStore()
	in := bufio.NewReader(os.Stdin)
	appID := prev.AppID
	appSecret := prev.AppSecret
	var err error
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
	redirect := prev.RedirectURL
	if redirect == "" {
		redirect = ewelink.DefaultRedirect
	}
	if c, err := ask(in, "redirect URL ["+redirect+"]: "); err != nil {
		return err
	} else if c != "" {
		redirect = c
	}
	fmt.Fprintf(os.Stderr, "The eWeLink app Redirect URL must be exactly:\n  %s\nPress enter once that is saved.\n", redirect)
	if _, err := ask(in, ""); err != nil {
		return err
	}
	s, err := ewelink.Login(appID, appSecret, redirect)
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
		fmt.Printf("  %s\n", formatDevice(d, ""))
	}
	return nil
}

func cmdDevices() error {
	s, err := loadFresh()
	if err != nil {
		return err
	}
	if len(s.Devices) == 0 {
		fmt.Println("no devices on this account")
		return nil
	}
	for _, d := range s.Devices {
		fmt.Println(formatDevice(d, where(d, s.Devices)))
	}
	return nil
}

func cmdDevice(args []string) error {
	if len(args) == 1 {
		s, err := loadFresh()
		if err != nil {
			return err
		}
		d, err := findDevice(s.Devices, args[0])
		if err != nil {
			return err
		}
		fmt.Println(formatDevice(d, where(d, s.Devices)))
		printCommands(d)
		return nil
	}
	s, err := ewelink.LoadStore()
	if err != nil {
		return fmt.Errorf("not signed in, run: haopen login")
	}
	d, err := findDevice(s.Devices, args[0])
	if err != nil {
		return err
	}
	switch args[1] {
	case "on", "off":
		return runSwitch(s, d, args[1] == "on", args[2:])
	case "white":
		return runWhite(s, d, args[2:])
	default:
		fmt.Println(formatDevice(d, where(d, s.Devices)))
		printCommands(d)
		return fmt.Errorf("unknown command %q", args[1])
	}
}

func printCommands(d ewelink.Device) {
	cmds := d.Commands()
	if len(cmds) == 0 {
		if err := d.RefuseLAN(); err != nil {
			fmt.Println(err)
		}
		return
	}
	for _, c := range cmds {
		fmt.Println("  " + c)
	}
	if len(d.Names) == d.Channels && d.Channels > 1 {
		for i, name := range d.Names {
			fmt.Printf("    %d  %s\n", i+1, name)
		}
	}
}

func loadFresh() (ewelink.Store, error) {
	s, err := ewelink.LoadStore()
	if err != nil {
		return ewelink.Store{}, fmt.Errorf("not signed in, run: haopen login")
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
		return ewelink.Store{}, err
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
		ewelink.ApplyAdvertised(&s.Devices[i], ewelink.DecryptTXT(f, s.Devices[i].Key))
	}
	if err := ewelink.SaveStore(s); err != nil {
		return ewelink.Store{}, err
	}
	return s, nil
}

func formatDevice(d ewelink.Device, where string) string {
	line := d.Name
	if d.Home != "" {
		line += "  " + d.Home
	}
	line += "  " + d.About()
	if where != "" {
		line += "  " + where
	}
	if state := d.State(); state != "" {
		line += "  " + state
	}
	if d.Link == "lan" && d.Key == "" {
		line += "  no lan key"
	}
	return line
}

func where(d ewelink.Device, all []ewelink.Device) string {
	switch d.Link {
	case "cloud":
		return "cloud"
	case "remote":
		for _, p := range all {
			if p.ID == d.Parent {
				return "on " + p.Name
			}
		}
		return "scene button"
	}
	if d.IP != "" {
		port := d.Port
		if port == 0 {
			port = 8081
		}
		return fmt.Sprintf("%s:%d", d.IP, port)
	}
	if d.ViaCloud(all) {
		if !d.Online {
			return "offline"
		}
		return "cloud"
	}
	if !d.Online {
		return "offline"
	}
	return "not on lan"
}

func runSwitch(s ewelink.Store, d ewelink.Device, on bool, args []string) error {
	outlet, ip, err := parseTail(args, d)
	if err != nil {
		return err
	}
	if err := reach(&d, ip); err != nil {
		return err
	}
	var state string
	if d.IP == "" && d.ViaCloud(s.Devices) {
		state, err = ewelink.CloudSwitch(s, d, on, outlet)
	} else {
		state, err = ewelink.SwitchLAN(d, on, outlet)
	}
	if err != nil {
		return err
	}
	return remember(s, d, state)
}

func runWhite(s ewelink.Store, d ewelink.Device, args []string) error {
	br, ct, ip, err := parseWhite(args)
	if err != nil {
		return err
	}
	if err := reach(&d, ip); err != nil {
		return err
	}
	var state string
	if d.IP == "" && d.ViaCloud(s.Devices) {
		state, err = ewelink.CloudWhite(s, d, br, ct)
	} else {
		state, err = ewelink.SetWhite(d, br, ct)
	}
	if err != nil {
		return err
	}
	return remember(s, d, state)
}

func reach(d *ewelink.Device, ip string) error {
	if err := d.RefuseLAN(); err != nil {
		return err
	}
	if ip != "" {
		d.IP = ip
		if d.Port == 0 {
			d.Port = 8081
		}
	}
	if d.IP != "" {
		return nil
	}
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
	return nil
}

func remember(s ewelink.Store, d ewelink.Device, state string) error {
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

func parseTail(args []string, d ewelink.Device) (outlet int, ip string, err error) {
	pos, ip, err := splitIP(args)
	if err != nil {
		return 0, "", err
	}
	if len(pos) > 1 {
		return 0, "", fmt.Errorf("usage: haopen %s on [channel]", d.Name)
	}
	if d.Channels > 1 && len(pos) == 0 {
		return 0, "", fmt.Errorf("usage: haopen %s on <1-%d>", d.Name, d.Channels)
	}
	if len(pos) == 1 {
		n, nerr := strconv.Atoi(pos[0])
		if nerr != nil || n < 1 {
			return 0, "", fmt.Errorf("channel starts at 1")
		}
		if d.Channels > 0 && n > d.Channels {
			return 0, "", fmt.Errorf("%s has %d channels", d.Name, d.Channels)
		}
		outlet = n - 1
	}
	return outlet, ip, nil
}

func parseWhite(args []string) (br, ct int, ip string, err error) {
	pos, ip, err := splitIP(args)
	if err != nil {
		return 0, 0, "", err
	}
	if len(pos) != 2 {
		return 0, 0, "", fmt.Errorf("usage: haopen <device> white <brightness 1-100> <warmth 0-255>")
	}
	br, err = strconv.Atoi(pos[0])
	if err != nil {
		return 0, 0, "", fmt.Errorf("brightness is 1 to 100")
	}
	ct, err = strconv.Atoi(pos[1])
	if err != nil {
		return 0, 0, "", fmt.Errorf("warmth is 0 to 255")
	}
	return br, ct, ip, nil
}

func splitIP(args []string) (pos []string, ip string, err error) {
	for i := 0; i < len(args); i++ {
		if args[i] == "--ip" {
			if i+1 >= len(args) {
				return nil, "", fmt.Errorf("missing address after --ip")
			}
			i++
			ip = args[i]
			continue
		}
		pos = append(pos, args[i])
	}
	return pos, ip, nil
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
	return ewelink.Device{}, fmt.Errorf("no device %q, run: haopen list", name)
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
