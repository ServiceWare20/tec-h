package own

import "testing"

func TestErrUnsupportedVersionText(t *testing.T) {
	got := ErrUnsupportedVersion{Provider: "Codex", Version: "0.180.0"}.Error()
	if want := "Can't start: Codex 0.180.0 isn't supported yet; run tec-h update."; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
