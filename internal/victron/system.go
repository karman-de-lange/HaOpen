package victron

import (
	"context"
	"errors"

	"keep/internal/reading"
)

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
	// Overload is the loudest watched alarm register: 0 ok, 1 warning,
	// 2 alarm. OverloadOK is false when none of those registers were present.
	Overload   int
	OverloadOK bool
}

// Read asks the GX for the system block and the inverter alarms.
// A connection error on the system block returns no snapshot.
// A connection error on the alarm read returns the system snapshot and
// the error, so watts still apply and the caller redials. Overload stays
// unknown. A Modbus exception from the alarm unit is that unit's answer,
// not a broken session: Venus moves the VE.Bus id, and 228 is only the
// preferred id of this MultiPlus. The snapshot is returned with a nil
// error and overload unknown, and the TCP session stays up.
func Read(ctx context.Context, c *Client) (Snapshot, error) {
	regs, err := c.ReadHolding(ctx, unitSystem, addrSystem, nSystem)
	if err != nil {
		return Snapshot{}, err
	}
	snap := decodeSystem(regs)
	alarms, err := c.ReadHolding(ctx, unitVEBus, addrAlarms, nAlarms)
	if err != nil {
		var ex ExceptionError
		if errors.As(err, &ex) {
			return snap, nil
		}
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
// alarms. 0 is ok, 1 is a warning, 2 is an alarm. The loudest present
// register wins. None present leaves the alarm unknown.
func decodeOverload(regs []uint16) (severity int, ok bool) {
	for _, addr := range []uint16{36, 46, 50, 54} {
		v, present := at(regs, addrAlarms, addr)
		if !present {
			continue
		}
		ok = true
		if int(v) > severity {
			severity = int(v)
		}
	}
	return severity, ok
}

// readingsOf is the GX snapshot as bus updates. Overload is omitted when
// it is unknown, so a missing alarm unit does not clear or raise.
func readingsOf(s Snapshot) []reading.Update {
	out := []reading.Update{
		{ID: reading.IDSolar, Power: wattsOnly(s.SolarW, s.SolarOK)},
		{ID: reading.IDHouse, Power: wattsOnly(s.HouseW, s.HouseOK)},
		{ID: reading.IDGrid, Power: wattsOnly(s.GridW, s.GridOK)},
		{ID: reading.IDBattery, Power: batteryPower(s), Battery: batteryOf(s)},
	}
	if s.OverloadOK {
		a := reading.Alarm(s.Overload)
		out = append(out, reading.Update{ID: reading.IDOverload, Alarm: &a})
	}
	return out
}

func wattsOnly(w float64, ok bool) *reading.Power {
	p := &reading.Power{}
	if ok {
		p.Watts = &w
	}
	return p
}

func batteryPower(s Snapshot) *reading.Power {
	p := wattsOnly(s.BatteryW, s.BatteryOK)
	if s.VoltsOK {
		v := s.Volts
		p.Volts = &v
	}
	if s.AmpsOK {
		a := s.Amps
		p.Amps = &a
	}
	return p
}

func batteryOf(s Snapshot) *reading.Battery {
	if !s.SocOK && !s.StateOK {
		return nil
	}
	b := &reading.Battery{}
	if s.SocOK {
		p := s.Soc
		b.Percent = &p
	}
	if s.StateOK {
		st := s.State
		b.State = &st
	}
	return b
}

// blankWatts clears the four watt tiles and leaves the overload tile alone.
func blankWatts() []reading.Update {
	ids := []string{reading.IDSolar, reading.IDHouse, reading.IDBattery, reading.IDGrid}
	out := make([]reading.Update, len(ids))
	for i, id := range ids {
		out[i] = reading.Update{ID: id, Power: &reading.Power{}}
	}
	return out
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
