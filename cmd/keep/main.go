package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"keep/internal/ewelink"
	"keep/internal/matter"
	"keep/internal/reading"
	"keep/internal/victron"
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
	case "serve":
		err = cmdServe()
	case "list", "--list", "-l", "devices":
		err = cmdDevices()
	case "help", "--help", "-h":
		usage()
		return
	case "on", "off":
		err = fmt.Errorf("name the device first: keep <device> %s", args[0])
	default:
		err = cmdDevice(args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `keep switches stock eWeLink devices on the local network.

  keep list
  keep <device>
  keep <device> on [channel]
  keep <device> off [channel]
  keep <device> white <brightness> <warmth>
  keep login
  keep serve

Name a device to see the commands it accepts. Channel numbers start at 1.
Brightness is 1 to 100. Warmth is 0 (warm) to 100 (cool), on a white bulb.
The sign-in is once. Keys stay in %s.
serve prints the Matter setup code and stays running so Apple Home can add the hub.
`, ewelink.StorePath())
}

func cmdServe() error {
	s, err := ewelink.LoadStore()
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		s = ewelink.Store{}
	} else if s.AT != "" {
		if next, err := ewelink.RefreshDevices(s); err != nil {
			fmt.Fprintf(os.Stderr, "cloud list skipped: %v\n", err)
		} else {
			s = next
		}
		found, scanErr := ewelink.ScanLAN(3 * time.Second)
		if scanErr != nil {
			fmt.Fprintf(os.Stderr, "lan scan skipped: %v\n", scanErr)
		} else {
			ewelink.AbsorbScan(s.Devices, found)
			if err := ewelink.SaveStore(s); err != nil {
				return err
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	updates := make(chan reading.Update, 64)
	go victron.Poll(ctx, victron.Addr, updates)
	return matter.Serve(ctx, s, updates)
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
	// A cloud refresh has no LAN address. Keep the one a scan already found.
	ewelink.MergeAddresses(s.Devices, prev.Devices)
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
		fmt.Println(formatDevice(d, where(d)))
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
		fmt.Println(formatDevice(d, where(d)))
		printCommands(d)
		return nil
	}
	s, err := ewelink.LoadStore()
	if err != nil {
		return fmt.Errorf("not signed in, run: keep login")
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
		fmt.Println(formatDevice(d, where(d)))
		printCommands(d)
		return fmt.Errorf("unknown command %q", args[1])
	}
}

func printCommands(d ewelink.Device) {
	for _, line := range commandLines(d) {
		fmt.Println(line)
	}
}

func commandLines(d ewelink.Device) []string {
	cmds := d.Commands()
	if len(cmds) == 0 {
		if err := d.Unavailable(); err != nil {
			return []string{err.Error()}
		}
		return nil
	}
	name := quoteArg(d.Name)
	var lines []string
	for _, c := range cmds {
		switch c.Name {
		case "white":
			lines = append(lines, fmt.Sprintf("  keep %s white <brightness 1-100> <warmth 0-100>", name))
		default:
			if c.Channel {
				lines = append(lines, fmt.Sprintf("  keep %s %s <1-%d>", name, c.Name, d.Channels))
			} else {
				lines = append(lines, fmt.Sprintf("  keep %s %s", name, c.Name))
			}
		}
	}
	if len(d.Names) == d.Channels && d.Channels > 1 {
		for i, n := range d.Names {
			lines = append(lines, fmt.Sprintf("    %d  %s", i+1, n))
		}
	}
	return lines
}

func quoteArg(name string) string {
	if strings.ContainsAny(name, " \t\"()") {
		return strconv.Quote(name)
	}
	return name
}

func loadFresh() (ewelink.Store, error) {
	s, err := ewelink.LoadStore()
	if err != nil {
		return ewelink.Store{}, fmt.Errorf("not signed in, run: keep login")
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
	ewelink.AbsorbScan(s.Devices, found)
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
	if d.Route == ewelink.RouteLAN && d.Key == "" {
		line += "  no lan key"
	}
	return line
}

func where(d ewelink.Device) string {
	if d.Route == ewelink.RouteLAN && d.IP != "" {
		return fmt.Sprintf("%s %s:%d", d.Route, d.IP, ewelink.ListenPort(d.Port))
	}
	return d.Route
}

func runSwitch(s ewelink.Store, d ewelink.Device, on bool, args []string) error {
	if err := d.Unavailable(); err != nil {
		return err
	}
	outlet, ip, err := parseTail(args, d)
	if err != nil {
		return err
	}
	p := d.SwitchPayload(on, outlet)
	d = d.WithIP(ip)
	if err := d.Send(s, p); err != nil {
		return err
	}
	state := "off"
	if on {
		state = "on"
	}
	return remember(s, d, state)
}

func runWhite(s ewelink.Store, d ewelink.Device, args []string) error {
	if err := d.Unavailable(); err != nil {
		return err
	}
	br, ct, ip, err := parseWhite(args)
	if err != nil {
		return err
	}
	p, err := d.WhitePayload(br, ct)
	if err != nil {
		return err
	}
	d = d.WithIP(ip)
	if err := d.Send(s, p); err != nil {
		return err
	}
	return remember(s, d, fmt.Sprintf("white %d %d", br, ct))
}

func remember(s ewelink.Store, d ewelink.Device, state string) error {
	ewelink.MergeAddresses(s.Devices, []ewelink.Device{d})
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
		return 0, "", fmt.Errorf("usage: keep %s on [channel]", d.Name)
	}
	if d.Channels > 1 && len(pos) == 0 {
		return 0, "", fmt.Errorf("usage: keep %s on <1-%d>", d.Name, d.Channels)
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
		return 0, 0, "", fmt.Errorf("usage: keep <device> white <brightness 1-100> <warmth 0-100>")
	}
	br, err = strconv.Atoi(pos[0])
	if err != nil {
		return 0, 0, "", fmt.Errorf("brightness is 1 to 100")
	}
	ct, err = strconv.Atoi(pos[1])
	if err != nil {
		return 0, 0, "", fmt.Errorf("warmth is 0 to 100")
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
	return ewelink.Device{}, fmt.Errorf("no device %q, run: keep list", name)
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
