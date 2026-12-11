package ewelink

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestListenLANDelivers(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	out := make(chan Sighting, 4)
	ready := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		errc <- ListenLAN(ctx, out, ready)
	}()
	select {
	case <-ready:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("listen did not open")
	}

	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write(sampleAdvertisement()); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case s := <-out:
			if s.ID != "1000abcdef" {
				continue
			}
			if s.Found.IP != "192.168.1.9" || s.Found.Port != 8081 || s.Found.IV != "aabb" || s.Found.Raw != "Y2lwaGVy" {
				t.Fatalf("sighting %+v", s.Found)
			}
			stop()
			return
		case err := <-errc:
			t.Fatal(err)
		case <-deadline:
			t.Fatal("announcement was not delivered")
		}
	}
}
