package own

import "fmt"

// ErrUnsupportedVersion is a driver's refusal of a CLI version outside its tested range; the app prints Error() unchanged (R3.D).
type ErrUnsupportedVersion struct {
	Provider string // "Codex", "Claude", …
	Version  string
}

func (e ErrUnsupportedVersion) Error() string {
	return fmt.Sprintf("Can't start: %s %s isn't supported yet; run tec-h update.", e.Provider, e.Version)
}
