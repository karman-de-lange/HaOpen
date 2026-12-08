package ewelink

import (
	"bytes"
	"testing"
)

func TestLANRoundTrip(t *testing.T) {
	plain := []byte(`{"switch":"on"}`)
	data, iv, err := encryptData(plain, "device-key-1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := decryptData(data, iv, "device-key-1")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("got %s", got)
	}
}

func TestLANKeyIsMD5(t *testing.T) {
	k := lanKey("abc")
	if len(k) != 16 {
		t.Fatalf("key length %d", len(k))
	}
	// md5("abc")
	want := []byte{0x90, 0x01, 0x50, 0x98, 0x3c, 0xd2, 0x4f, 0xb0, 0xd6, 0x96, 0x3f, 0x7d, 0x28, 0xe1, 0x7f, 0x72}
	if !bytes.Equal(k, want) {
		t.Fatalf("md5 key mismatch %x", k)
	}
}
