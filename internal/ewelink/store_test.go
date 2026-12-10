package ewelink

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergeAddresses(t *testing.T) {
	next := []Device{
		{ID: "a", Name: "Bedroom"},
		{ID: "b", Name: "EnableIrregation", Route: RouteVirtual},
		{ID: "c", Name: "Kitchen", IP: "10.3.1.8", Port: 8081, Route: RouteLAN},
		{ID: "d", Name: "Tin"},
		{ID: "e", Name: "Hall"},
	}
	prev := []Device{
		{ID: "a", IP: "10.3.1.10", Port: 8081, Route: RouteLAN},
		{ID: "b", IP: "10.9.9.9", Port: 8081, Route: RouteLAN},
		{ID: "c"},
		{ID: "d", IP: "192.168.1.9", Port: 8081, Route: RouteCloud},
		{ID: "e", Route: RouteOffline},
	}
	MergeAddresses(next, prev)
	if next[0].IP != "10.3.1.10" || next[0].Port != 8081 || next[0].Route != RouteLAN {
		t.Fatalf("refresh wiped a lan address: %+v", next[0])
	}
	if next[1].Route != RouteVirtual || next[1].IP != "" {
		t.Fatalf("virtual took a lan route: %+v", next[1])
	}
	if next[2].IP != "10.3.1.8" || next[2].Port != 8081 || next[2].Route != RouteLAN {
		t.Fatalf("empty address wiped a known one: %+v", next[2])
	}
	if next[3].Route != RouteCloud || next[3].IP != "192.168.1.9" || next[3].Port != 8081 {
		t.Fatalf("cloud route dropped: %+v", next[3])
	}
	if next[4].Route != RouteOffline {
		t.Fatalf("offline route dropped: %+v", next[4])
	}
}

func TestMigrateOldLinkWords(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("data", 0700); err != nil {
		t.Fatal(err)
	}
	old := []byte(`{"region":"eu","devices":[
		{"name":"EnableIrregation","id":"a","link":"cloud","kind":"switches"},
		{"name":"R5 Bedroom","id":"b","link":"remote"},
		{"name":"Bedroom","id":"c","link":"lan","ip":"10.3.1.10"}
	]}
`)
	if err := os.WriteFile(StorePath(), old, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != storeVersion {
		t.Fatal(s.Version)
	}
	if s.Devices[0].Route != RouteVirtual {
		t.Fatalf("old cloud was a virtual switch, got %s", s.Devices[0].Route)
	}
	if s.Devices[1].Route != RouteButton {
		t.Fatal(s.Devices[1].Route)
	}
	if s.Devices[2].Route != RouteLAN || s.Devices[2].IP != "10.3.1.10" {
		t.Fatalf("%+v", s.Devices[2])
	}
	stamped := []byte(`{"v":2,"region":"eu","devices":[
		{"name":"Tin","id":"d","link":"cloud","ip":"192.168.1.9"}
	]}
`)
	if err := os.WriteFile(StorePath(), stamped, 0600); err != nil {
		t.Fatal(err)
	}
	s, err = LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if s.Devices[0].Route != RouteCloud || s.Devices[0].IP != "192.168.1.9" {
		t.Fatalf("v2 cloud route was rewritten: %+v", s.Devices[0])
	}
}

func TestSaveStoreAtomic(t *testing.T) {
	t.Chdir(t.TempDir())
	s := Store{
		Region: "eu",
		Devices: []Device{{
			Name: "Bedroom", ID: "abc", Route: RouteCloud, IP: "10.0.0.5", Port: 8081,
		}},
	}
	if err := SaveStore(s); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(StorePath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("mode %o", st.Mode().Perm())
	}
	entries, err := os.ReadDir("data")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "auth.json" {
		t.Fatalf("temp file left behind: %v", names(entries))
	}
	got, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != storeVersion || got.Devices[0].Route != RouteCloud || got.Devices[0].IP != "10.0.0.5" {
		t.Fatalf("%+v", got)
	}
}

func TestWriteAtomicRenameFailure(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth.json")
	original := []byte("{\"keep\":true}\n")
	if err := os.WriteFile(auth, original, 0600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "not-a-file")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := []byte("sentinel")
	if err := os.WriteFile(filepath.Join(sub, "keep"), sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(sub, []byte("new"), 0600); err == nil {
		t.Fatal("expected rename onto a directory to fail")
	}
	got, err := os.ReadFile(auth)
	if err != nil || string(got) != string(original) {
		t.Fatalf("auth.json changed: %q %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(sub, "keep"))
	if err != nil || string(got) != string(sentinel) {
		t.Fatalf("sentinel changed: %q %v", got, err)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".auth-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temp file left behind: %v", matches)
	}
}

func names(entries []os.DirEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}
