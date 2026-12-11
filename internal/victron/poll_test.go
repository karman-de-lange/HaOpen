package victron

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"keep/internal/reading"
)

func TestPollKeepsTheSessionWhenTheAlarmUnitExcepts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepts, systems atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			go serveExceptingAlarm(c, &systems)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan reading.Update, 64)
	go Poll(ctx, ln.Addr().String(), out)
	deadline := time.Now().Add(6 * time.Second)
	var solar, house, grid, bat int
	for time.Now().Before(deadline) && (solar < 3 || house < 3 || grid < 3 || bat < 3) {
		select {
		case u := <-out:
			if u.ID == reading.IDOverload {
				t.Fatal("overload update")
			}
			if u.Alarm != nil {
				t.Fatalf("overload known on exception: %d", *u.Alarm)
			}
			if u.Power == nil || u.Power.Watts == nil {
				t.Fatalf("nil watts %+v", u)
			}
			switch u.ID {
			case reading.IDSolar:
				if *u.Power.Watts != 1125 {
					t.Fatalf("solar %v", *u.Power.Watts)
				}
				solar++
			case reading.IDHouse:
				if *u.Power.Watts != 1144 {
					t.Fatalf("house %v", *u.Power.Watts)
				}
				house++
			case reading.IDGrid:
				if *u.Power.Watts != 0 {
					t.Fatalf("grid %v", *u.Power.Watts)
				}
				grid++
			case reading.IDBattery:
				if *u.Power.Watts != -509 {
					t.Fatalf("battery %v", *u.Power.Watts)
				}
				bat++
			default:
				t.Fatalf("id %s", u.ID)
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if solar < 3 || house < 3 || grid < 3 || bat < 3 {
		t.Fatalf("cycles solar %d house %d grid %d battery %d systems %d", solar, house, grid, bat, systems.Load())
	}
	if accepts.Load() != 1 {
		t.Fatalf("connections %d", accepts.Load())
	}
}

func serveExceptingAlarm(c net.Conn, systems *atomic.Int32) {
	defer c.Close()
	for {
		var req [12]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return
		}
		var resp []byte
		if req[6] == unitSystem {
			systems.Add(1)
			resp = modbusHolding(req[:], liveBlock())
		} else {
			resp = modbusException(req[:], 2)
		}
		if _, err := c.Write(resp); err != nil {
			return
		}
	}
}

func TestPollBlanksAfterThreeEmptyReads(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var systems atomic.Int32
	released := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(released) }) }
	defer release()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveEmptyThenLive(c, &systems, released)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan reading.Update, 16)
	go Poll(ctx, ln.Addr().String(), out)

	deadline := time.Now().Add(8 * time.Second)
	for systems.Load() < 3 && time.Now().Before(deadline) {
		select {
		case u := <-out:
			t.Fatalf("update before the third read: %+v", u)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if systems.Load() < 3 {
		t.Fatal("timed out before the third read")
	}
	select {
	case u := <-out:
		t.Fatalf("blank before the third read finished: %+v", u)
	case <-time.After(200 * time.Millisecond):
	}
	release()

	var blanks []reading.Update
	gotLive := false
	deadline = time.Now().Add(4 * time.Second)
	for !gotLive && time.Now().Before(deadline) {
		select {
		case u := <-out:
			if u.Power != nil && u.Power.Watts == nil {
				blanks = append(blanks, u)
				continue
			}
			if u.ID == reading.IDSolar && u.Power != nil && u.Power.Watts != nil && *u.Power.Watts == 1125 {
				gotLive = true
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if len(blanks) != 4 {
		t.Fatalf("blanks %d", len(blanks))
	}
	seen := map[string]bool{}
	for _, u := range blanks {
		if u.Alarm != nil || u.Battery != nil || u.Power == nil || u.Power.Watts != nil || u.ID == reading.IDOverload {
			t.Fatalf("blank %+v", u)
		}
		seen[u.ID] = true
	}
	for _, id := range []string{reading.IDSolar, reading.IDHouse, reading.IDBattery, reading.IDGrid} {
		if !seen[id] {
			t.Fatalf("missing %s", id)
		}
	}
	if !gotLive {
		t.Fatal("no watts after the blank")
	}
}

func TestPollWattsResetTheMissStreak(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var systems atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveDropsAroundWatts(c, &systems)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan reading.Update, 16)
	go Poll(ctx, ln.Addr().String(), out)

	deadline := time.Now().Add(10 * time.Second)
	var got []reading.Update
	for systems.Load() < 5 && time.Now().Before(deadline) {
		select {
		case u := <-out:
			got = append(got, u)
		case <-time.After(15 * time.Millisecond):
		}
	}
	cancel()
	if systems.Load() < 5 {
		t.Fatalf("system reads %d", systems.Load())
	}
	for {
		select {
		case u := <-out:
			got = append(got, u)
		default:
			goto drained
		}
	}
drained:
	saw := map[string]bool{}
	for _, u := range got {
		if u.Power != nil && u.Power.Watts == nil {
			t.Fatalf("blanked %+v", u)
		}
		if u.Power == nil || u.Power.Watts == nil {
			t.Fatalf("nil watts %+v", u)
		}
		saw[u.ID] = true
		switch u.ID {
		case reading.IDSolar:
			if *u.Power.Watts != 1125 {
				t.Fatalf("solar %v", *u.Power.Watts)
			}
		case reading.IDHouse:
			if *u.Power.Watts != 1144 {
				t.Fatalf("house %v", *u.Power.Watts)
			}
		case reading.IDGrid:
			if *u.Power.Watts != 0 {
				t.Fatalf("grid %v", *u.Power.Watts)
			}
		case reading.IDBattery:
			if *u.Power.Watts != -509 {
				t.Fatalf("battery %v", *u.Power.Watts)
			}
		default:
			t.Fatalf("id %s", u.ID)
		}
	}
	for _, id := range []string{reading.IDSolar, reading.IDHouse, reading.IDGrid, reading.IDBattery} {
		if !saw[id] {
			t.Fatalf("missing %s", id)
		}
	}
}

func TestPollDialFailureDoesNotCount(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := closed.Addr().String()
	closed.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	out := make(chan reading.Update, 8)
	done := make(chan struct{})
	go func() {
		Poll(ctx, addr, out)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		cancel()
		t.Fatal("poll did not return")
	}
	cancel()
	select {
	case u := <-out:
		t.Fatalf("dial failure emitted %+v", u)
	default:
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	peer := ln.Addr().String()
	var systems atomic.Int32
	var mu sync.Mutex
	var current net.Listener = ln
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			mu.Lock()
			l := current
			mu.Unlock()
			if l == nil {
				select {
				case <-stop:
					return
				case <-time.After(10 * time.Millisecond):
				}
				continue
			}
			c, err := l.Accept()
			if err != nil {
				continue
			}
			go serveOneEmpty(c, &systems)
		}
	}()
	defer func() {
		close(stop)
		mu.Lock()
		if current != nil {
			current.Close()
		}
		mu.Unlock()
	}()

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	out = make(chan reading.Update, 16)
	go Poll(ctx, peer, out)
	deadline := time.Now().Add(6 * time.Second)
	for systems.Load() < 2 && time.Now().Before(deadline) {
		select {
		case u := <-out:
			t.Fatalf("update before the refused dials: %+v", u)
		case <-time.After(15 * time.Millisecond):
		}
	}
	if systems.Load() < 2 {
		t.Fatal("two no-watt reads did not happen")
	}
	mu.Lock()
	current = nil
	mu.Unlock()
	ln.Close()
	refuse := time.Now().Add(4 * time.Second)
	for time.Now().Before(refuse) {
		select {
		case u := <-out:
			t.Fatalf("blank during refused dials: %+v", u)
		case <-time.After(20 * time.Millisecond):
		}
	}
	ln2, err := net.Listen("tcp", peer)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	current = ln2
	mu.Unlock()

	var blanks []reading.Update
	var atBlank int32 = -1
	deadline = time.Now().Add(4 * time.Second)
	for len(blanks) < 4 && time.Now().Before(deadline) {
		select {
		case u := <-out:
			blanks = append(blanks, u)
			if len(blanks) == 4 {
				atBlank = systems.Load()
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if len(blanks) != 4 {
		t.Fatalf("blanks %d after %d reads", len(blanks), systems.Load())
	}
	if atBlank != 3 {
		t.Fatalf("system reads %d when the blank arrived", atBlank)
	}
	seen := map[string]bool{}
	for _, u := range blanks {
		if u.Power == nil || u.Power.Watts != nil || u.Alarm != nil || u.Battery != nil {
			t.Fatalf("blank %+v", u)
		}
		seen[u.ID] = true
	}
	for _, id := range []string{reading.IDSolar, reading.IDHouse, reading.IDBattery, reading.IDGrid} {
		if !seen[id] {
			t.Fatalf("missing %s", id)
		}
	}
}

func TestPollExceptionResetsMisses(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var systems atomic.Int32
	hold := make(chan struct{})
	defer close(hold)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveEmptyAroundException(c, &systems, hold)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan reading.Update, 16)
	go Poll(ctx, ln.Addr().String(), out)

	deadline := time.Now().Add(8 * time.Second)
	saw := map[string]bool{}
	for systems.Load() < 5 && time.Now().Before(deadline) {
		select {
		case u := <-out:
			if u.Power != nil && u.Power.Watts == nil {
				t.Fatalf("blanked %+v", u)
			}
			if u.ID == reading.IDOverload || u.Alarm != nil {
				t.Fatalf("overload %+v", u)
			}
			if u.Power == nil || u.Power.Watts == nil {
				t.Fatalf("nil watts %+v", u)
			}
			switch u.ID {
			case reading.IDSolar:
				if *u.Power.Watts != 1125 {
					t.Fatalf("solar %v", *u.Power.Watts)
				}
			case reading.IDHouse:
				if *u.Power.Watts != 1144 {
					t.Fatalf("house %v", *u.Power.Watts)
				}
			case reading.IDGrid:
				if *u.Power.Watts != 0 {
					t.Fatalf("grid %v", *u.Power.Watts)
				}
			case reading.IDBattery:
				if *u.Power.Watts != -509 {
					t.Fatalf("battery %v", *u.Power.Watts)
				}
			}
			saw[u.ID] = true
		case <-time.After(20 * time.Millisecond):
		}
	}
	if systems.Load() < 5 {
		t.Fatalf("system reads %d", systems.Load())
	}
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case u := <-out:
			if u.Power != nil && u.Power.Watts == nil {
				t.Fatalf("blanked %+v", u)
			}
		case <-timer.C:
			goto checked
		}
	}
checked:
	for _, id := range []string{reading.IDSolar, reading.IDHouse, reading.IDGrid, reading.IDBattery} {
		if !saw[id] {
			t.Fatalf("missing %s", id)
		}
	}
}

func serveEmptyThenLive(c net.Conn, systems *atomic.Int32, released <-chan struct{}) {
	defer c.Close()
	for {
		var req [12]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return
		}
		if req[6] != unitSystem {
			if _, err := c.Write(modbusException(req[:], 2)); err != nil {
				return
			}
			continue
		}
		n := systems.Add(1)
		regs := emptySystem()
		switch {
		case n == 3:
			<-released
		case n > 3:
			regs = liveBlock()
		}
		if _, err := c.Write(modbusHolding(req[:], regs)); err != nil {
			return
		}
	}
}

func serveDropsAroundWatts(c net.Conn, systems *atomic.Int32) {
	defer c.Close()
	for {
		var req [12]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return
		}
		if req[6] != unitSystem {
			if _, err := c.Write(modbusException(req[:], 2)); err != nil {
				return
			}
			continue
		}
		n := systems.Add(1)
		if n == 3 {
			if _, err := c.Write(modbusHolding(req[:], liveBlock())); err != nil {
				return
			}
			continue
		}
		return
	}
}

func serveOneEmpty(c net.Conn, systems *atomic.Int32) {
	defer c.Close()
	var req [12]byte
	if _, err := io.ReadFull(c, req[:]); err != nil {
		return
	}
	if req[6] != unitSystem {
		return
	}
	systems.Add(1)
	_, _ = c.Write(modbusHolding(req[:], emptySystem()))
}

func serveEmptyAroundException(c net.Conn, systems *atomic.Int32, hold <-chan struct{}) {
	defer c.Close()
	for {
		var req [12]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return
		}
		if req[6] != unitSystem {
			if _, err := c.Write(modbusException(req[:], 2)); err != nil {
				return
			}
			continue
		}
		n := systems.Add(1)
		if n > 5 {
			<-hold
			return
		}
		regs := emptySystem()
		if n == 3 {
			regs = liveBlock()
		}
		if _, err := c.Write(modbusHolding(req[:], regs)); err != nil {
			return
		}
	}
}

func emptySystem() []uint16 {
	regs := make([]uint16, nSystem)
	for i := range regs {
		regs[i] = unavailable
	}
	return regs
}
