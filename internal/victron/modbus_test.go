package victron

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestReadHoldingRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	gotReq := make(chan [12]byte, 1)
	go func() {
		var req [12]byte
		if _, err := io.ReadFull(a, req[:]); err != nil {
			return
		}
		gotReq <- req
		// two registers: 1125 and 1144
		var resp [7 + 1 + 1 + 4]byte
		copy(resp[0:2], req[0:2])
		binary.BigEndian.PutUint16(resp[4:6], 7)
		resp[6] = req[6]
		resp[7] = 3
		resp[8] = 4
		binary.BigEndian.PutUint16(resp[9:11], 1125)
		binary.BigEndian.PutUint16(resp[11:13], 1144)
		_, _ = a.Write(resp[:])
	}()
	c := &Client{conn: b}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := c.ReadHolding(ctx, 100, 808, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != 1125 || got[1] != 1144 {
		t.Fatalf("%v", got)
	}
	req := <-gotReq
	if req[7] != 3 || binary.BigEndian.Uint16(req[8:10]) != 808 || binary.BigEndian.Uint16(req[10:12]) != 2 {
		t.Fatalf("request %x", req)
	}
}

func TestReadHoldingException(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		var req [12]byte
		if _, err := io.ReadFull(a, req[:]); err != nil {
			return
		}
		var resp [9]byte
		copy(resp[0:2], req[0:2])
		binary.BigEndian.PutUint16(resp[4:6], 3)
		resp[6] = req[6]
		resp[7] = 0x83
		resp[8] = 2
		_, _ = a.Write(resp[:])
	}()
	c := &Client{conn: b}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := c.ReadHolding(ctx, 228, 34, 1)
	var ex ExceptionError
	if !errors.As(err, &ex) || ex.Code != 2 || ex.Unit != 228 || ex.Address != 34 {
		t.Fatalf("%v", err)
	}
}
