package victron

import "context"

// Unit ids on this GX. 100 is the system summary. 228 is the preferred
// id of the MultiPlus-II GX VE.Bus port, and it is the unit that answered
// the overload register here. Venus assigns ids dynamically, and the GX
// lists the live one under Settings → Integrations → Modbus TCP server →
// Available services.
const (
	unitSystem = 100
	unitVEBus  = 228
)

const (
	addrSystem = 808
	nSystem    = 44 // 808 through 851
	addrAlarms = 34
	nAlarms    = 21 // 34 through 54
)

// A register holding 0xFFFF is Victron's "not available". It is not a
// measurement, including for a signed register where those bits are -1.
const unavailable = 0xFFFF

// Snapshot is one read of the GX. Watts are whole watts. Battery watts
// are positive while the battery charges and negative while it supplies
// the house. Volts and amps are the battery. Soc is 0 to 100. A false
// OK field means that reading was not in the reply.
type Snapshot struct {
	SolarW    float64
	SolarOK   bool
	HouseW    float64
	HouseOK   bool
	GridW     float64
	GridOK    bool
	BatteryW  float64
	BatteryOK bool
	Volts     float64
	VoltsOK   bool
	Amps      float64
	AmpsOK    bool
	Soc       int
	SocOK     bool
	// State is the battery: 0 idle, 1 charging, 2 discharging.
	State   int
	StateOK bool
	// Overload is true only when the inverter says Alarm. A warning is
	// not an overload. OverloadOK is false when that register was missing.
	Overload   bool
	OverloadOK bool
}

// Read asks the GX for the system block and the inverter alarms.
// A missing inverter still returns the system readings. A broken
// connection returns whatever system block was already decoded, plus
// the error, so the caller can show the watts and then reconnect.
func Read(ctx context.Context, c *Client) (Snapshot, error) {
	regs, err := c.ReadHolding(ctx, unitSystem, addrSystem, nSystem)
	if err != nil {
		return Snapshot{}, err
	}
	snap := decodeSystem(regs)
	alarms, err := c.ReadHolding(ctx, unitVEBus, addrAlarms, nAlarms)
	if err != nil {
		return snap, err
	}
	snap.Overload, snap.OverloadOK = decodeOverload(alarms)
	return snap, nil
}

func decodeSystem(regs []uint16) Snapshot {
	var s Snapshot
	// DC chargers plus AC-coupled PV on the output, the input, and a genset.
	s.SolarW, s.SolarOK = sumUnsigned(regs, addrSystem, 808, 809, 810, 811, 812, 813, 814, 815, 816, 850)
	s.HouseW, s.HouseOK = sumUnsigned(regs, addrSystem, 817, 818, 819)
	s.GridW, s.GridOK = sumSigned(regs, addrSystem, 820, 821, 822)
	if v, ok := at(regs, addrSystem, 840); ok {
		s.Volts = float64(v) / 10
		s.VoltsOK = true
	}
	if v, ok := signedAt(regs, addrSystem, 841); ok {
		s.Amps = float64(v) / 10
		s.AmpsOK = true
	}
	if v, ok := signedAt(regs, addrSystem, 842); ok {
		s.BatteryW = float64(v)
		s.BatteryOK = true
	}
	if v, ok := at(regs, addrSystem, 843); ok && v <= 100 {
		s.Soc = int(v)
		s.SocOK = true
	}
	if v, ok := at(regs, addrSystem, 844); ok && v <= 2 {
		s.State = int(v)
		s.StateOK = true
	}
	return s
}

// decodeOverload reads the VE.Bus overload alarm and the three phase
// alarms. 0 is ok and 1 is a warning. Only 2, Alarm, counts.
func decodeOverload(regs []uint16) (alarm, ok bool) {
	for _, addr := range []uint16{36, 46, 50, 54} {
		v, present := at(regs, addrAlarms, addr)
		if !present {
			continue
		}
		ok = true
		if v == 2 {
			alarm = true
		}
	}
	return alarm, ok
}

func sumUnsigned(regs []uint16, base uint16, addrs ...uint16) (float64, bool) {
	var sum float64
	var any bool
	for _, addr := range addrs {
		v, ok := at(regs, base, addr)
		if !ok {
			continue
		}
		any = true
		sum += float64(v)
	}
	return sum, any
}

func sumSigned(regs []uint16, base uint16, addrs ...uint16) (float64, bool) {
	var sum float64
	var any bool
	for _, addr := range addrs {
		v, ok := signedAt(regs, base, addr)
		if !ok {
			continue
		}
		any = true
		sum += float64(v)
	}
	return sum, any
}

func at(regs []uint16, base, addr uint16) (uint16, bool) {
	i := int(addr) - int(base)
	if i < 0 || i >= len(regs) || regs[i] == unavailable {
		return 0, false
	}
	return regs[i], true
}

func signedAt(regs []uint16, base, addr uint16) (int, bool) {
	v, ok := at(regs, base, addr)
	if !ok {
		return 0, false
	}
	if v >= 0x8000 {
		return int(v) - 0x10000, true
	}
	return int(v), true
}
