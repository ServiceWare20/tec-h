package accounts

import "fmt"

// Profile names (plan R3.5). Light is for local models: no skill index, no MCP servers, Guard on.
const (
	DefaultProfile = "default"
	Light          = "light"
)

// Profile is what a chat runs with.
type Profile struct {
	Name   string
	Skills bool // skill index loaded
	MCP    bool // the CLI's own MCP servers
	Guard  bool
}

// MCPServers is the MCP servers tec-h adds to a chat: none for light; default adds nothing new either (no change from today).
func (p Profile) MCPServers() []string {
	if p.MCP {
		return nil
	}
	return []string{}
}

// ResolveProfile returns the named profile.
func ResolveProfile(name string) (Profile, error) {
	switch name {
	case DefaultProfile:
		return Profile{Name: name, Skills: true, MCP: true, Guard: true}, nil
	case Light:
		return Profile{Name: name, Guard: true}, nil
	}
	return Profile{}, fmt.Errorf("unknown profile %q (default or light)", name)
}

// ActiveProfile reads profile.json in the config folder; a missing file is the default profile.
func ActiveProfile() (Profile, error) {
	v := profileFile{DefaultProfile}
	if err := load("profile.json", &v); err != nil {
		return Profile{}, err
	}
	return ResolveProfile(v.Profile)
}

// SaveProfile stores the active profile after checking its name.
func SaveProfile(name string) error {
	if _, err := ResolveProfile(name); err != nil {
		return err
	}
	return save("profile.json", profileFile{name})
}

type profileFile struct {
	Profile string `json:"profile"`
}
