package accounts

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMachinesRoundTrip(t *testing.T) {
	dir := cfg(t)
	if got, err := LoadMachines(); err != nil || got != nil {
		t.Fatalf("LoadMachines() = %v, %v; want nil, nil", got, err)
	}
	want := []string{"remote1", "mini.local"}
	if err := SaveMachines(want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMachines()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadMachines() = %v, %v; want %v", got, err, want)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "machines.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("machines.json mode = %v; want 0600", fi.Mode().Perm())
	}
}

func TestSaveMachinesRefuses(t *testing.T) {
	cfg(t)
	for _, m := range [][]string{{"-oProxyCommand=x"}, {"a b"}, {""}, {"local"}, {"a", "a"}} {
		if err := SaveMachines(m); err == nil {
			t.Errorf("SaveMachines(%q) = nil; want an error", m)
		}
	}
}

func TestLoadMachinesRefusesBadLabel(t *testing.T) {
	dir := cfg(t)
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "machines.json"), []byte(`["-oProxyCommand=sh"]`), 0o600)
	if _, err := LoadMachines(); err == nil {
		t.Fatal("LoadMachines accepted a label ssh would read as an option")
	}
}
