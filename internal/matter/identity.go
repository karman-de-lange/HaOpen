package matter

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const identityPath = "data/matter.json"

// CSA test vendor and product. The library builds the test attestation
// for these, which Apple Home accepts. A stored identity keeps its own.
const (
	testVendorID  = 0xFFF1
	testProductID = 0x8000
)

// Identity is the pairing secret for this hub. It is generated once and kept
// under data/ so a rebuild does not make Apple Home ask for a new code.
type Identity struct {
	Passcode      uint32 `json:"passcode"`
	Discriminator uint16 `json:"discriminator"`
	VendorID      uint16 `json:"vendorId"`
	ProductID     uint16 `json:"productId"`
}

func LoadOrCreate() (Identity, error) {
	b, err := os.ReadFile(identityPath)
	if err == nil {
		var id Identity
		if err := json.Unmarshal(b, &id); err != nil {
			return Identity{}, err
		}
		if !validPasscode(id.Passcode) || id.Discriminator > 0xFFF {
			return Identity{}, fmt.Errorf("%s has a passcode or discriminator Matter will reject", identityPath)
		}
		if id.VendorID == 0 {
			id.VendorID = testVendorID
		}
		if id.ProductID == 0 {
			id.ProductID = testProductID
		}
		return id, nil
	}
	if !os.IsNotExist(err) {
		return Identity{}, err
	}
	id, err := newIdentity()
	if err != nil {
		return Identity{}, err
	}
	if err := saveIdentity(id); err != nil {
		return Identity{}, err
	}
	return id, nil
}

func newIdentity() (Identity, error) {
	pin, err := randomPasscode()
	if err != nil {
		return Identity{}, err
	}
	var buf [2]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return Identity{}, err
	}
	return Identity{
		Passcode:      pin,
		Discriminator: binary.BigEndian.Uint16(buf[:]) & 0xFFF,
		VendorID:      testVendorID,
		ProductID:     testProductID,
	}, nil
}

func validPasscode(pin uint32) bool {
	if pin < 1 || pin > 99999998 {
		return false
	}
	switch pin {
	case 11111111, 22222222, 33333333, 44444444, 55555555,
		66666666, 77777777, 88888888, 99999999, 12345678, 87654321:
		return false
	default:
		return true
	}
}

func randomPasscode() (uint32, error) {
	var buf [4]byte
	for {
		if _, err := rand.Read(buf[:]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint32(buf[:])%99999998 + 1
		if validPasscode(n) {
			return n, nil
		}
	}
}

func saveIdentity(id Identity) error {
	if err := os.MkdirAll(filepath.Dir(identityPath), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.CreateTemp(filepath.Dir(identityPath), ".matter-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, identityPath); err != nil {
		os.Remove(tmp)
		return err
	}
	done = true
	return nil
}
