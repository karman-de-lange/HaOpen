package matter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIdentitySurvivesReload(t *testing.T) {
	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) })

	id, err := LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, identityPath))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	again, err := LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	if again.Passcode != id.Passcode || again.Discriminator != id.Discriminator {
		t.Fatalf("reload changed the pairing secret")
	}
}
