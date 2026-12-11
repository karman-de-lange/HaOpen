// Package victron reads a Victron GX over Modbus TCP.
//
// The GX is asked with function 3 (read holding registers) only. Setting
// writes are a later step, and this package has no write function, so a
// poll cannot change the inverter.
package victron

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Addr is the GX Modbus TCP server. venus.local is the name the GX
// advertises on the LAN, so the hub keeps working when the address changes.
const Addr = "venus.local:502"

// ExceptionError is a Modbus exception response. Code 2 is an illegal
// address. Code 10 or 11 means that unit id is not on the GX.
type ExceptionError struct {
	Unit    uint8
	Address uint16
	Code    byte
}

func (e ExceptionError) Error() string {
	return fmt.Sprintf("modbus unit %d address %d: exception %d", e.Unit, e.Address, e.Code)
}

// Client is one TCP session to a GX. Reads are one at a time.
type Client struct {
	mu   sync.Mutex
	conn net.Conn
	tid  uint16
}

// Dial opens a Modbus TCP session. The context bounds the connect.
func Dial(ctx context.Context, addr string) (*Client, error) {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn}, nil
}

// Close ends the session.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// ReadHolding reads quantity holding registers starting at addr.
// Quantity is at most 125, which is the Modbus limit for this function.
func (c *Client) ReadHolding(ctx context.Context, unit uint8, addr, quantity uint16) ([]uint16, error) {
	if c == nil || c.conn == nil {
		return nil, fmt.Errorf("modbus: not connected")
	}
	if quantity == 0 || quantity > 125 {
		return nil, fmt.Errorf("modbus: count %d", quantity)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tid++
	tid := c.tid

	deadline := time.Now().Add(2 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return nil, err
	}

	var req [12]byte
	binary.BigEndian.PutUint16(req[0:2], tid)
	// protocol id stays 0
	binary.BigEndian.PutUint16(req[4:6], 6) // unit + function + address + quantity
	req[6] = unit
	req[7] = 3
	binary.BigEndian.PutUint16(req[8:10], addr)
	binary.BigEndian.PutUint16(req[10:12], quantity)
	if _, err := c.conn.Write(req[:]); err != nil {
		return nil, err
	}

	var hdr [7]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return nil, err
	}
	if got := binary.BigEndian.Uint16(hdr[0:2]); got != tid {
		return nil, fmt.Errorf("modbus: response id %d, want %d", got, tid)
	}
	n := int(binary.BigEndian.Uint16(hdr[4:6])) - 1 // length counts the unit byte
	if n < 2 || n > 256 {
		return nil, fmt.Errorf("modbus: response length %d", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.conn, body); err != nil {
		return nil, err
	}
	if body[0]&0x80 != 0 {
		code := byte(0)
		if len(body) > 1 {
			code = body[1]
		}
		return nil, ExceptionError{Unit: unit, Address: addr, Code: code}
	}
	if body[0] != 3 {
		return nil, fmt.Errorf("modbus: function %d", body[0])
	}
	if int(body[1]) != len(body)-2 || int(body[1]) != int(quantity)*2 {
		return nil, fmt.Errorf("modbus: byte count %d", body[1])
	}
	out := make([]uint16, quantity)
	for i := range out {
		out[i] = binary.BigEndian.Uint16(body[2+i*2:])
	}
	return out, nil
}
