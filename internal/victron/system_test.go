package victron

import "testing"

// liveBlock is the system block read from this GX: 1125 W of DC solar,
// 1144 W on the house phase, grid idle, battery 54.7 V discharging at
// 9.3 A and 509 W, 100% full.
func liveBlock() []uint16 {
	regs := make([]uint16, nSystem)
	for i := range regs {
		regs[i] = unavailable
	}
	regs[817-addrSystem] = 1144
	regs[818-addrSystem] = 0
	regs[819-addrSystem] = 0
	regs[820-addrSystem] = 0
	regs[821-addrSystem] = 0
	regs[822-addrSystem] = 0
	regs[840-addrSystem] = 547
	regs[841-addrSystem] = 65443 // -9.3 A
	regs[842-addrSystem] = 65027 // -509 W
	regs[843-addrSystem] = 100
	regs[844-addrSystem] = 2
	regs[850-addrSystem] = 1125
	regs[851-addrSystem] = 206
	// AC-coupled PV registers left at 0xFFFF: this GX has no AC PV.
	return regs
}

func TestLiveSystemBlock(t *testing.T) {
	s := decodeSystem(liveBlock())
	if !s.SolarOK || s.SolarW != 1125 {
		t.Fatalf("solar %v %v", s.SolarW, s.SolarOK)
	}
	if !s.HouseOK || s.HouseW != 1144 {
		t.Fatalf("house %v %v", s.HouseW, s.HouseOK)
	}
	if !s.GridOK || s.GridW != 0 {
		t.Fatalf("grid %v %v", s.GridW, s.GridOK)
	}
	if !s.VoltsOK || s.Volts != 54.7 {
		t.Fatalf("volts %v %v", s.Volts, s.VoltsOK)
	}
	if !s.AmpsOK || s.Amps != -9.3 {
		t.Fatalf("amps %v %v", s.Amps, s.AmpsOK)
	}
	if !s.BatteryOK || s.BatteryW != -509 {
		t.Fatalf("battery %v %v", s.BatteryW, s.BatteryOK)
	}
	if !s.SocOK || s.Soc != 100 {
		t.Fatalf("soc %v %v", s.Soc, s.SocOK)
	}
	if !s.StateOK || s.State != 2 {
		t.Fatalf("state %v %v", s.State, s.StateOK)
	}
}

func TestMissingPhaseIsLeftOut(t *testing.T) {
	regs := make([]uint16, nSystem)
	for i := range regs {
		regs[i] = unavailable
	}
	regs[808-addrSystem] = 0
	regs[850-addrSystem] = 10
	regs[817-addrSystem] = 100
	regs[820-addrSystem] = 0xFF9C // -100 W, export
	s := decodeSystem(regs)
	if s.SolarW != 10 || s.HouseW != 100 || s.GridW != -100 {
		t.Fatalf("solar %v house %v grid %v", s.SolarW, s.HouseW, s.GridW)
	}
	if s.BatteryOK || s.SocOK {
		t.Fatal("absent battery looked present")
	}
}

func TestUnavailablePowerIsNotMinusOne(t *testing.T) {
	regs := make([]uint16, nSystem)
	for i := range regs {
		regs[i] = unavailable
	}
	s := decodeSystem(regs)
	if s.BatteryOK || s.BatteryW != 0 || s.AmpsOK {
		t.Fatalf("battery %v ok %v amps %v", s.BatteryW, s.BatteryOK, s.AmpsOK)
	}
	if s.SolarOK || s.HouseOK || s.GridOK {
		t.Fatal("empty block looked measured")
	}
}

func TestOverloadOnlyOnAlarm(t *testing.T) {
	regs := make([]uint16, nAlarms)
	for i := range regs {
		regs[i] = unavailable
	}
	alarm, ok := decodeOverload(regs)
	if alarm || ok {
		t.Fatalf("missing %v %v", alarm, ok)
	}
	regs[36-addrAlarms] = 0
	alarm, ok = decodeOverload(regs)
	if alarm || !ok {
		t.Fatalf("ok %v %v", alarm, ok)
	}
	regs[36-addrAlarms] = 1
	alarm, ok = decodeOverload(regs)
	if alarm || !ok {
		t.Fatalf("warning %v %v", alarm, ok)
	}
	regs[46-addrAlarms] = 2
	alarm, ok = decodeOverload(regs)
	if !alarm || !ok {
		t.Fatalf("phase alarm %v %v", alarm, ok)
	}
}
