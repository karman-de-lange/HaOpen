package ewelink

import (
	"encoding/binary"
	"strconv"
	"strings"
)

func mdnsQuery(name string) []byte {
	var b []byte
	b = binary.BigEndian.AppendUint16(b, 0)
	b = binary.BigEndian.AppendUint16(b, 0) // standard query
	b = binary.BigEndian.AppendUint16(b, 1) // one question
	b = append(b, 0, 0, 0, 0, 0, 0)
	b = append(b, encodeDNSName(name)...)
	b = binary.BigEndian.AppendUint16(b, 12)     // PTR
	b = binary.BigEndian.AppendUint16(b, 0x8001) // IN, unicast response
	return b
}

func encodeDNSName(name string) []byte {
	var b []byte
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			continue
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	return append(b, 0)
}

func parseMDNS(msg []byte) map[string]Found {
	if len(msg) < 12 {
		return nil
	}
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	ns := int(binary.BigEndian.Uint16(msg[8:10]))
	ar := int(binary.BigEndian.Uint16(msg[10:12]))
	off := 12
	var err error
	for i := 0; i < qd; i++ {
		_, off, err = readDNSName(msg, off)
		if err != nil || off+4 > len(msg) {
			return nil
		}
		off += 4
	}
	out := map[string]Found{}
	targets := map[string]string{} // srv target label -> device id
	var pending []struct {
		name string
		ip   string
	}
	for i := 0; i < an+ns+ar; i++ {
		var name string
		name, off, err = readDNSName(msg, off)
		if err != nil || off+10 > len(msg) {
			break
		}
		typ := binary.BigEndian.Uint16(msg[off : off+2])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8 : off+10]))
		off += 10
		if off+rdlen > len(msg) {
			break
		}
		rdata := msg[off : off+rdlen]
		off += rdlen
		id := ewelinkID(name)
		switch typ {
		case 12: // PTR
			target, _, nerr := readDNSName(msg, off-rdlen)
			if nerr != nil {
				continue
			}
			if id == "" {
				id = ewelinkID(target)
			}
			if id != "" {
				out[id] = out[id]
			}
		case 33: // SRV
			if len(rdata) < 6 || id == "" {
				continue
			}
			port := int(binary.BigEndian.Uint16(rdata[4:6]))
			target, _, nerr := readDNSName(msg, off-rdlen+6)
			f := out[id]
			f.Port = port
			out[id] = f
			if nerr == nil && target != "" {
				targets[strings.ToLower(target)] = id
			}
		case 16: // TXT
			if id == "" {
				continue
			}
			txt := parseTXT(rdata)
			raw := txt["data1"] + txt["data2"] + txt["data3"] + txt["data4"]
			f := out[id]
			if txt["id"] != "" {
				id = txt["id"]
				f = out[id]
			}
			f.Raw = raw
			f.IV = txt["iv"]
			if n, err := strconv.ParseInt(txt["seq"], 10, 64); err == nil {
				f.Seq = n
			}
			out[id] = f
		case 1: // A
			if len(rdata) != 4 {
				continue
			}
			ip := netIP4(rdata)
			if id != "" {
				f := out[id]
				f.IP = ip
				out[id] = f
				continue
			}
			pending = append(pending, struct {
				name string
				ip   string
			}{strings.ToLower(name), ip})
		}
	}
	for _, p := range pending {
		if id, ok := targets[p.name]; ok {
			f := out[id]
			f.IP = p.ip
			out[id] = f
		}
	}
	return out
}

func netIP4(b []byte) string {
	return strings.Join([]string{
		itoa(int(b[0])), itoa(int(b[1])), itoa(int(b[2])), itoa(int(b[3])),
	}, ".")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d [3]byte
	i := len(d)
	for n > 0 {
		i--
		d[i] = byte('0' + n%10)
		n /= 10
	}
	return string(d[i:])
}

func ewelinkID(name string) string {
	label := name
	if i := strings.IndexByte(label, '.'); i >= 0 {
		label = label[:i]
	}
	low := strings.ToLower(label)
	if !strings.HasPrefix(low, "ewelink_") {
		return ""
	}
	return label[len("ewelink_"):]
}

func parseTXT(rdata []byte) map[string]string {
	out := map[string]string{}
	for len(rdata) > 0 {
		n := int(rdata[0])
		rdata = rdata[1:]
		if n > len(rdata) {
			break
		}
		s := string(rdata[:n])
		rdata = rdata[n:]
		k, v, ok := strings.Cut(s, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func readDNSName(msg []byte, off int) (string, int, error) {
	if off < 0 || off >= len(msg) {
		return "", off, errDNS
	}
	var labels []string
	next := off
	jumped := false
	seen := 0
	for {
		if next >= len(msg) {
			return "", off, errDNS
		}
		l := int(msg[next])
		if l == 0 {
			if !jumped {
				next++
			}
			break
		}
		if l&0xC0 == 0xC0 {
			if next+1 >= len(msg) {
				return "", off, errDNS
			}
			ptr := int(binary.BigEndian.Uint16(msg[next:next+2]) & 0x3FFF)
			if !jumped {
				next += 2
				off = next
				jumped = true
			}
			next = ptr
			seen++
			if seen > 16 {
				return "", off, errDNS
			}
			continue
		}
		next++
		if l > len(msg)-next {
			return "", off, errDNS
		}
		labels = append(labels, string(msg[next:next+l]))
		next += l
		if !jumped {
			off = next
		}
		seen++
		if seen > 16 {
			return "", off, errDNS
		}
	}
	if !jumped {
		off = next
	}
	return strings.Join(labels, "."), off, nil
}

var errDNS = dnsError{}

type dnsError struct{}

func (dnsError) Error() string { return "bad dns name" }
