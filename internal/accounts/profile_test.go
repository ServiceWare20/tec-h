package accounts

import "testing"

func TestLightProfile(t *testing.T) {
	p, err := ResolveProfile(Light)
	if err != nil {
		t.Fatal(err)
	}
	if p.Skills || p.MCP || !p.Guard {
		t.Fatalf("light = %+v, want skills off, MCP off, Guard on", p)
	}
	if s := p.MCPServers(); s == nil || len(s) != 0 {
		t.Fatalf("light MCPServers() = %#v, want an empty, non-nil list", s)
	}
}

func TestDefaultProfileKeepsCLIOwnMCP(t *testing.T) {
	p, err := ResolveProfile(DefaultProfile)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Skills || !p.MCP || !p.Guard || p.MCPServers() != nil {
		t.Fatalf("default = %+v, MCPServers %#v", p, p.MCPServers())
	}
}

func TestResolveProfileUnknown(t *testing.T) {
	if _, err := ResolveProfile("heavy"); err == nil {
		t.Fatal("unknown profile accepted")
	}
}

func TestActiveProfileStored(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := ActiveProfile()
	if err != nil || p.Name != DefaultProfile {
		t.Fatalf("no file: %+v, %v; want default", p, err)
	}
	if err := SaveProfile("heavy"); err == nil {
		t.Fatal("SaveProfile accepted an unknown profile")
	}
	if err := SaveProfile(Light); err != nil {
		t.Fatal(err)
	}
	if p, err = ActiveProfile(); err != nil || p.Name != Light || p.MCP {
		t.Fatalf("after save: %+v, %v; want light", p, err)
	}
}
