package keys

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// AltMode says whether Ghostty sends Option+<printable> as alt (rule A1).
type AltMode int

const (
	AltUnknown AltMode = iota // not in Ghostty, a command failed, or a value tec-h does not know: treated like not sent
	AltSent
	AltNotSent
)

// GhosttyKeys are the facts about keys Ghostty takes before tec-h sees them.
type GhosttyKeys struct {
	Swallowed map[string]string // key -> Ghostty action, for keys that never reach tec-h
	Rewritten map[string]string // key -> the key tec-h receives instead (alt+left -> alt+b)
	Alt       AltMode
}

const ghosttyApp = "/Applications/Ghostty.app/Contents/MacOS/ghostty"

// LoadGhostty reads Ghostty's effective keybinds and the Option-as-alt fact (plan 1.2.d, 1.2.d2), only inside Ghostty.
// configPaths are the config files Ghostty loads by default; their includes are followed for performable: and
// unconsumed: triggers, which +list-keybinds does not print. It returns by ctx's deadline even when run ignores ctx;
// what is not read by then stays empty / AltUnknown.
func LoadGhostty(ctx context.Context, run func(ctx context.Context, name string, args ...string) ([]byte, error), configPaths []string) GhosttyKeys {
	g := GhosttyKeys{Swallowed: map[string]string{}, Rewritten: map[string]string{}}
	if os.Getenv("TERM_PROGRAM") != "ghostty" {
		return g
	}
	bin := ghosttyApp
	if p, err := exec.LookPath("ghostty"); err == nil {
		bin = p
	}
	call := func(name string, args ...string) (string, bool) {
		if ctx.Err() != nil {
			return "", false
		}
		type res struct {
			b   []byte
			err error
		}
		ch := make(chan res, 1)
		go func() {
			b, err := run(ctx, name, args...)
			ch <- res{b, err}
		}()
		select {
		case r := <-ch:
			return string(r.b), r.err == nil
		case <-ctx.Done():
			return "", false
		}
	}
	if out, ok := call(bin, "+list-keybinds"); ok {
		cond := conditionalTriggers(configPaths)
		for _, l := range strings.Split(out, "\n") {
			trig, action, ok := keybind(l)
			if !ok {
				continue
			}
			k := ghosttyKey(trig)
			switch {
			case k == "" || cond[k] || conditionalAction(action):
			case strings.HasPrefix(action, "esc:") && len([]rune(action)) == 5:
				g.Rewritten[k] = "alt+" + action[4:]
			default: // text: and csi: count too: tec-h cannot tell what arrives
				g.Swallowed[k] = action
			}
		}
	}
	g.Alt = altMode(call, bin)
	return g
}

// altMode applies rule A1: a set macos-option-as-alt wins, else Ghostty's default for the macOS layout.
func altMode(call func(string, ...string) (string, bool), bin string) AltMode {
	out, ok := call(bin, "+show-config")
	if !ok {
		return AltUnknown
	}
	for _, l := range strings.Split(out, "\n") {
		if k, v, found := strings.Cut(l, "="); found && strings.TrimSpace(k) == "macos-option-as-alt" {
			switch strings.TrimSpace(v) {
			case "true", "left", "right":
				return AltSent
			case "false":
				return AltNotSent
			}
			return AltUnknown
		}
	}
	id, ok := call("defaults", "read", "com.apple.HIToolbox", "AppleCurrentKeyboardLayoutInputSourceID")
	switch id = strings.TrimSpace(id); {
	case !ok || id == "":
		return AltUnknown
	case id == "com.apple.keylayout.US" || id == "com.apple.keylayout.USInternational":
		return AltSent
	}
	return AltNotSent
}

// conditionalAction acts only while Ghostty has a selection or a search, and otherwise lets the key through.
func conditionalAction(a string) bool {
	return strings.HasPrefix(a, "adjust_selection:") || a == "end_search" ||
		strings.HasPrefix(a, "copy_to_clipboard") || strings.HasPrefix(a, "paste_from_clipboard")
}

// keybind splits "keybind = <trigger>=<action>". A trigger may end in the key "=" ("super+==…").
func keybind(line string) (trig, action string, ok bool) {
	name, v, found := strings.Cut(line, "=")
	if !found || strings.TrimSpace(name) != "keybind" {
		return "", "", false
	}
	v = strings.TrimSpace(v)
	i := strings.Index(v, "=")
	if i < 0 {
		return "", "", false
	}
	if i+1 < len(v) && v[i+1] == '=' && (i == 0 || v[i-1] == '+') {
		i++
	}
	return v[:i], v[i+1:], true
}

// triggerPrefixes are the flags a config trigger may carry; the bool marks those that let the key through.
var triggerPrefixes = map[string]bool{"performable:": true, "unconsumed:": true, "global:": false, "all:": false}

func stripPrefixes(trig string) (string, bool) {
	through := false
	for again := true; again; {
		again = false
		for p, t := range triggerPrefixes {
			if rest, ok := strings.CutPrefix(trig, p); ok {
				trig, through, again = rest, through || t, true
			}
		}
	}
	return trig, through
}

var ghosttyNames = map[string]string{"arrow_left": "left", "arrow_right": "right", "arrow_up": "up", "arrow_down": "down",
	"page_up": "pgup", "page_down": "pgdown", "escape": "esc", "home": "home", "end": "end", "tab": "tab", "enter": "enter",
	"backspace": "backspace", "delete": "delete", "insert": "insert", "space": " "}

// ghosttyKey names a Ghostty trigger the way Bubble Tea does, or "" when tec-h can never receive it under that name
// (super+, sequences, physical-key forms, combinations Bubble Tea cannot name).
func ghosttyKey(trig string) string {
	trig, _ = stripPrefixes(trig)
	if strings.Contains(trig, ">") {
		return ""
	}
	key, mods := trig, ""
	switch {
	case strings.HasSuffix(trig, "++") || trig == "+":
		key, mods = "+", strings.TrimSuffix(strings.TrimSuffix(trig, "+"), "+")
	case strings.Contains(trig, "+"):
		i := strings.LastIndex(trig, "+")
		key, mods = trig[i+1:], trig[:i]
	}
	var alt, ctrl, shift bool
	if mods != "" {
		for _, m := range strings.Split(mods, "+") {
			switch m {
			case "alt", "opt", "option":
				alt = true
			case "ctrl", "control":
				ctrl = true
			case "shift":
				shift = true
			default: // super, cmd, or something tec-h never sees
				return ""
			}
		}
	}
	if n, ok := ghosttyNames[key]; ok {
		key = n
	} else if len([]rune(key)) != 1 && !keyNames[key] {
		return ""
	}
	if shift && len([]rune(key)) == 1 {
		r := []rune(key)[0]
		if !unicode.IsLower(r) {
			return "" // shift+1 types whatever the layout puts there
		}
		key, shift = string(unicode.ToUpper(r)), false
	}
	name := key
	if shift {
		name = "shift+" + name
	}
	if ctrl {
		name = "ctrl+" + name
	}
	if alt {
		name = "alt+" + name
	}
	if !ValidKey(name) {
		return ""
	}
	return name
}

// conditionalTriggers reads the keybind lines marked performable: or unconsumed: in the given config files
// and every config-file they include (relative to the file naming it, "?" optional, depth 10, cycles skipped).
func conditionalTriggers(paths []string) map[string]bool {
	out := map[string]bool{}
	seen := map[string]bool{}
	var read func(p string, depth int)
	read = func(p string, depth int) {
		p = filepath.Clean(p)
		if depth > 10 || seen[p] {
			return
		}
		seen[p] = true
		b, err := os.ReadFile(p)
		if err != nil {
			return // a missing file, optional or not, adds nothing
		}
		for _, l := range strings.Split(string(b), "\n") {
			name, v, ok := strings.Cut(l, "=")
			if !ok {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), `"`)
			switch strings.TrimSpace(name) {
			case "keybind":
				trig, _, _ := keybind("keybind = " + v)
				if _, through := stripPrefixes(trig); through {
					if k := ghosttyKey(trig); k != "" {
						out[k] = true
					}
				}
			case "config-file":
				inc := strings.Trim(strings.TrimPrefix(v, "?"), `"`)
				if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(inc, "~/") {
					inc = filepath.Join(home, inc[2:])
				}
				if inc != "" && !filepath.IsAbs(inc) {
					inc = filepath.Join(filepath.Dir(p), inc)
				}
				if inc != "" {
					read(inc, depth+1)
				}
			}
		}
	}
	for _, p := range paths {
		read(p, 0)
	}
	return out
}

// AlsoSentBy lists the physical keys that also arrive as k: Ghostty's rewrites, and the terminal's own (ctrl+i is tab).
func AlsoSentBy(g GhosttyKeys, k string) []string {
	var out []string
	for from, to := range g.Rewritten {
		if to == k {
			out = append(out, from)
		}
	}
	for from, to := range arrivesAs {
		if to == k {
			out = append(out, from)
		}
	}
	sort.Strings(out)
	return out
}
