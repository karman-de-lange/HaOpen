package victron

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"keep/internal/reading"
)

func TestReadAlarmException(t *testing.T) {
	c := scriptModbus(t, func(req []byte) []byte {
		if req[6] == unitSystem {
			return modbusHolding(req, liveBlock())
		}
		return modbusException(req, 2)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	snap, err := Read(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.SolarOK || snap.SolarW != 1125 || snap.HouseW != 1144 || snap.OverloadOK {
		t.Fatalf("%+v", snap)
	}
}

func TestReadAlarmDisconnect(t *testing.T) {
	c := scriptModbus(t, func(req []byte) []byte {
		if req[6] == unitSystem {
			return modbusHolding(req, liveBlock())
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	snap, err := Read(ctx, c)
	if err == nil || !snap.SolarOK || snap.SolarW != 1125 || snap.OverloadOK {
		t.Fatalf("err %v snap %+v", err, snap)
	}
}

func TestReadSystemDisconnect(t *testing.T) {
	c := scriptModbus(t, func(req []byte) []byte { return nil })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	snap, err := Read(ctx, c)
	if err == nil || snap.SolarOK || snap.HouseOK || snap.BatteryOK || snap.GridOK || snap.OverloadOK {
		t.Fatalf("err %v snap %+v", err, snap)
	}
}

func TestReadingsKeepWarning(t *testing.T) {
	s := decodeSystem(liveBlock())
	got := map[string]reading.Update{}
	for _, u := range readingsOf(s) {
		got[u.ID] = u
	}
	wantW := map[string]float64{
		reading.IDSolar:   1125,
		reading.IDHouse:   1144,
		reading.IDGrid:    0,
		reading.IDBattery: -509,
	}
	for id, w := range wantW {
		u := got[id]
		if u.Power == nil || u.Power.Watts == nil || *u.Power.Watts != w {
			t.Fatalf("%s %+v", id, u.Power)
		}
	}
	bat := got[reading.IDBattery]
	if bat.Power.Amps == nil || *bat.Power.Amps != -9.3 || bat.Battery == nil || bat.Battery.Percent == nil || *bat.Battery.Percent != 100 || bat.Battery.State == nil || *bat.Battery.State != 2 {
		t.Fatalf("battery %+v", bat)
	}
	s.Overload, s.OverloadOK = 1, true
	var alarm *reading.Alarm
	for _, u := range readingsOf(s) {
		if u.ID == reading.IDOverload {
			alarm = u.Alarm
		}
	}
	if alarm == nil || *alarm != reading.AlarmWarning {
		t.Fatalf("warning %v", alarm)
	}
	s.Overload, s.OverloadOK = 2, true
	alarm = nil
	for _, u := range readingsOf(s) {
		if u.ID == reading.IDOverload {
			alarm = u.Alarm
		}
	}
	if alarm == nil || *alarm != reading.AlarmCritical {
		t.Fatalf("alarm %v", alarm)
	}
	s.Overload, s.OverloadOK = 0, true
	alarm = nil
	for _, u := range readingsOf(s) {
		if u.ID == reading.IDOverload {
			alarm = u.Alarm
		}
	}
	if alarm == nil || *alarm != reading.AlarmOK {
		t.Fatalf("ok %v", alarm)
	}
	s.OverloadOK = false
	for _, u := range readingsOf(s) {
		if u.Alarm != nil {
			t.Fatalf("unknown overload was sent: %v", *u.Alarm)
		}
	}
	s.SolarOK = false
	var solar reading.Update
	house := false
	for _, u := range readingsOf(s) {
		if u.ID == reading.IDSolar {
			solar = u
		}
		if u.ID == reading.IDHouse && u.Power != nil && u.Power.Watts != nil && *u.Power.Watts == 1144 {
			house = true
		}
	}
	if solar.Power == nil || solar.Power.Watts != nil {
		t.Fatalf("missing solar %+v", solar.Power)
	}
	if !house {
		t.Fatal("house missing")
	}
}

func scriptModbus(t *testing.T, respond func(req []byte) []byte) *Client {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() {
		a.Close()
		b.Close()
	})
	go func() {
		for {
			var req [12]byte
			if _, err := io.ReadFull(a, req[:]); err != nil {
				return
			}
			resp := respond(req[:])
			if resp == nil {
				a.Close()
				return
			}
			if _, err := a.Write(resp); err != nil {
				return
			}
		}
	}()
	return &Client{conn: b}
}

func modbusHolding(req []byte, regs []uint16) []byte {
	n := len(regs) * 2
	resp := make([]byte, 9+n)
	copy(resp[0:2], req[0:2])
	binary.BigEndian.PutUint16(resp[4:6], uint16(3+n))
	resp[6] = req[6]
	resp[7] = 3
	resp[8] = byte(n)
	for i, v := range regs {
		binary.BigEndian.PutUint16(resp[9+2*i:], v)
	}
	return resp
}

func modbusException(req []byte, code byte) []byte {
	resp := []byte{0, 0, 0, 0, 0, 3, 0, 0x83, code}
	copy(resp[0:2], req[0:2])
	resp[6] = req[6]
	return resp
}
