package ewelink

import (
	"encoding/binary"
	"os"
	"testing"
	"time"
)

func sampleAdvertisement() []byte {
	// A synthetic response: PTR eWeLink_1000abcdef, SRV port 8081, A 192.168.1.9, TXT iv/data1.
	var msg []byte
	msg = append(msg, 0, 0, 0x84, 0)
	msg = binary.BigEndian.AppendUint16(msg, 0)
	msg = binary.BigEndian.AppendUint16(msg, 1) // answer PTR
	msg = binary.BigEndian.AppendUint16(msg, 0)
	msg = binary.BigEndian.AppendUint16(msg, 3) // SRV, TXT, A
	msg = append(msg, encodeDNSName("eWeLink_1000abcdef._ewelink._tcp.local")...)
	msg = binary.BigEndian.AppendUint16(msg, 12)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint32(msg, 120)
	ptrData := encodeDNSName("eWeLink_1000abcdef.local")
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(ptrData)))
	msg = append(msg, ptrData...)

	msg = append(msg, encodeDNSName("eWeLink_1000abcdef._ewelink._tcp.local")...)
	msg = binary.BigEndian.AppendUint16(msg, 33)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint32(msg, 120)
	target := encodeDNSName("eWeLink_1000abcdef.local")
	srv := []byte{0, 0, 0, 0, 0x1f, 0x91}
	srv = append(srv, target...)
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(srv)))
	msg = append(msg, srv...)

	txtBody := []byte{}
	for _, s := range []string{"id=1000abcdef", "iv=aabb", "seq=190", "data1=Y2lwaGVy"} {
		txtBody = append(txtBody, byte(len(s)))
		txtBody = append(txtBody, s...)
	}
	msg = append(msg, encodeDNSName("eWeLink_1000abcdef._ewelink._tcp.local")...)
	msg = binary.BigEndian.AppendUint16(msg, 16)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint32(msg, 120)
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(txtBody)))
	msg = append(msg, txtBody...)

	msg = append(msg, encodeDNSName("eWeLink_1000abcdef.local")...)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint32(msg, 120)
	msg = binary.BigEndian.AppendUint16(msg, 4)
	msg = append(msg, 192, 168, 1, 9)
	return msg
}

func TestParseMDNS(t *testing.T) {
	got := parseMDNS(sampleAdvertisement())
	f, ok := got["1000abcdef"]
	if !ok {
		t.Fatalf("missing device: %#v", got)
	}
	if f.IP != "192.168.1.9" || f.Port != 8081 {
		t.Fatalf("addr %s:%d", f.IP, f.Port)
	}
	if f.IV != "aabb" || f.Raw != "Y2lwaGVy" || f.Seq != 190 {
		t.Fatalf("txt raw=%s iv=%s seq=%d", f.Raw, f.IV, f.Seq)
	}
}

func TestMergeFoundKeepsTheNewerSequence(t *testing.T) {
	first := Found{IP: "10.3.1.100", Port: 8081, Raw: "new", IV: "a", Seq: 191}
	got := mergeFound(first, Found{Raw: "old", IV: "b", Seq: 190})
	if got.Raw != "new" || got.Seq != 191 || got.IP != "10.3.1.100" {
		t.Fatalf("older packet won: %+v", got)
	}
	got = mergeFound(got, Found{Raw: "newer", IV: "c", Seq: 192})
	if got.Raw != "newer" || got.Seq != 192 {
		t.Fatalf("newer packet lost: %+v", got)
	}
}

func TestLiveScan(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip()
	}
	found, err := ScanLAN(4 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d devices", len(found))
	for id, f := range found {
		t.Logf("%s %s:%d", id, f.IP, f.Port)
	}
	if len(found) == 0 {
		t.Fatal("no ewelink devices answered")
	}
}
