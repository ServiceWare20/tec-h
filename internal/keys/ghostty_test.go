package keys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeRun answers the three commands LoadGhostty runs; an empty answer with an error fails that command.
type fakeRun struct {
	list, show, layout string
	listErr, showErr   error
	layoutErr          error
	ran                []string
}

func (f *fakeRun) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	f.ran = append(f.ran, args[0])
	switch args[0] {
	case "+list-keybinds":
		return []byte(f.list), f.listErr
	case "+show-config":
		return []byte(f.show), f.showErr
	}
	return []byte(f.layout), f.layoutErr
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func inGhostty(t *testing.T) { t.Setenv("TERM_PROGRAM", "ghostty") }

func TestGhosttyMacDefaults(t *testing.T) {
	inGhostty(t)
	f := &fakeRun{list: fixture(t, "ghostty-list-keybinds.txt")}
	g := LoadGhostty(context.Background(), f.run, nil)
	if want := map[string]string{"alt+left": "alt+b", "alt+right": "alt+f"}; !reflect.DeepEqual(g.Rewritten, want) {
		t.Errorf("Rewritten %v", g.Rewritten)
	}
	if len(g.Swallowed) != 0 {
		t.Errorf("Swallowed %v", g.Swallowed)
	}
	for _, k := range []string{"esc", "shift+left", "shift+pgup", "shift+home"} {
		if g.Swallowed[k] != "" || g.Rewritten[k] != "" {
			t.Errorf("%s flagged", k)
		}
	}
}

func TestGhosttyUserPrefixes(t *testing.T) {
	inGhostty(t)
	list := "keybind = ctrl+g=new_tab\nkeybind = ctrl+o=toggle_quick_terminal\nkeybind = ctrl+y=new_split:right\n"
	g := LoadGhostty(context.Background(), (&fakeRun{list: list}).run, []string{filepath.Join("testdata", "ghostty-config-prefixes.txt")})
	if want := map[string]string{"ctrl+y": "new_split:right"}; !reflect.DeepEqual(g.Swallowed, want) {
		t.Errorf("prefixed config: Swallowed %v", g.Swallowed)
	}
	plain := filepath.Join(t.TempDir(), "config")
	putFile(t, plain, "keybind = ctrl+g=new_tab\n")
	g = LoadGhostty(context.Background(), (&fakeRun{list: "keybind = ctrl+g=new_tab\n"}).run, []string{plain})
	if g.Swallowed["ctrl+g"] != "new_tab" {
		t.Errorf("plain ctrl+g: Swallowed %v", g.Swallowed)
	}
}

func TestGhosttyConfigFiles(t *testing.T) {
	inGhostty(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "ghostty", "config")
	putFile(t, xdg, "keybind = unconsumed:ctrl+o=new_window\nconfig-file = ?nothing-here\nconfig-file = more/keys.conf\n")
	putFile(t, filepath.Join(dir, "ghostty", "more", "keys.conf"), "keybind = performable:ctrl+g=new_tab\nconfig-file = \"../config\"\n")
	list := "keybind = ctrl+g=new_tab\nkeybind = ctrl+o=new_window\n"
	g := LoadGhostty(context.Background(), (&fakeRun{list: list}).run, []string{filepath.Join(dir, "missing", "config.ghostty"), xdg})
	if len(g.Swallowed) != 0 {
		t.Errorf("prefixed lines from the XDG file and its include: Swallowed %v", g.Swallowed)
	}
}

func TestGhosttyNoBinary(t *testing.T) {
	inGhostty(t)
	e := errors.New("exec: not found")
	g := LoadGhostty(context.Background(), (&fakeRun{listErr: e, showErr: e, layoutErr: e}).run, nil)
	if len(g.Swallowed)+len(g.Rewritten) != 0 || g.Alt != AltUnknown {
		t.Errorf("got %+v", g)
	}
}

func TestGhosttyAlt(t *testing.T) {
	e := errors.New("exit 1")
	cases := []struct {
		name       string
		ghostty    bool
		f          fakeRun
		want       AltMode
		ranDefault bool
	}{
		{"unset, British (the Mac at plan r5)", true, fakeRun{show: "font-size = 13\n", layout: "com.apple.keylayout.British\n"}, AltNotSent, true},
		{"unset, US", true, fakeRun{layout: "com.apple.keylayout.US\n"}, AltSent, true},
		{"unset, US International", true, fakeRun{layout: "com.apple.keylayout.USInternational"}, AltSent, true},
		{"left wins over British", true, fakeRun{show: "macos-option-as-alt = left\n", layout: "com.apple.keylayout.British"}, AltSent, false},
		{"false wins over US", true, fakeRun{show: "macos-option-as-alt = false\n", layout: "com.apple.keylayout.US"}, AltNotSent, false},
		{"defaults fails", true, fakeRun{layoutErr: e}, AltUnknown, true},
		{"show-config fails", true, fakeRun{showErr: e, layout: "com.apple.keylayout.US"}, AltUnknown, false},
		{"not Ghostty", false, fakeRun{show: "macos-option-as-alt = true\n"}, AltUnknown, false},
		{"true with British", true, fakeRun{show: "macos-option-as-alt = true\n", layout: "com.apple.keylayout.British"}, AltSent, false},
		{"right", true, fakeRun{show: "macos-option-as-alt = right\n"}, AltSent, false},
		{"maybe", true, fakeRun{show: "macos-option-as-alt = maybe\n", layout: "com.apple.keylayout.US"}, AltUnknown, false},
		{"empty layout", true, fakeRun{layout: "\n"}, AltUnknown, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("TERM_PROGRAM", map[bool]string{true: "ghostty", false: "Apple_Terminal"}[c.ghostty])
			f := c.f
			if got := LoadGhostty(context.Background(), f.run, nil).Alt; got != c.want {
				t.Errorf("Alt %v want %v", got, c.want)
			}
			ran := strings.Join(f.ran, " ")
			if strings.Contains(ran, "read") != c.ranDefault {
				t.Errorf("ran %q", ran)
			}
			if !c.ghostty && len(f.ran) > 0 {
				t.Errorf("outside Ghostty ran %q", ran)
			}
		})
	}
}

func TestGhosttyDeadline(t *testing.T) {
	inGhostty(t)
	block := make(chan struct{})
	defer close(block)
	hang := func(ctx context.Context, name string, args ...string) ([]byte, error) { <-block; return nil, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	g := LoadGhostty(ctx, hang, nil)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("returned after %v", d)
	}
	if len(g.Swallowed)+len(g.Rewritten) != 0 || g.Alt != AltUnknown {
		t.Errorf("got %+v", g)
	}
}

func TestGhosttyAlsoSentBy(t *testing.T) {
	g := GhosttyKeys{Rewritten: map[string]string{"alt+left": "alt+b", "alt+right": "alt+f"}}
	for k, want := range map[string][]string{"alt+b": {"alt+left"}, "tab": {"ctrl+i"}, "enter": {"ctrl+m"}, "esc": {"ctrl+["}, "j": nil} {
		if got := AlsoSentBy(g, k); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v want %v", k, got, want)
		}
	}
}
