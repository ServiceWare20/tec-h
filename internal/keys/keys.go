// Package keys parses the tec-h keys file (plan 4.3). It imports nothing from ui:
// the UI passes its actions and the component keys it reserves.
package keys

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

type Mode string  // "browse" | "typing" | "overlay" | "any"
type Panel string // "machine" | "projects" | "chats" | "transcript" | "agents" | "git" | "stats" | "apps" | "box" | "filter" | "palette" | "picker" | "help" | "any"

type Scope struct {
	Mode  Mode
	Panel Panel
}

func (s Scope) String() string { return string(s.Mode) + "/" + string(s.Panel) }

// Overlaps reports whether one key press can reach both scopes.
func Overlaps(a, b Scope) bool {
	return (a.Mode == b.Mode || a.Mode == "any" || b.Mode == "any") &&
		(a.Panel == b.Panel || a.Panel == "any" || b.Panel == "any")
}

// viewPanels are the views (7.14): an action scoped to one of them in browse mode shadows browse/any.
var viewPanels = map[Panel]bool{"git": true, "stats": true, "apps": true, "kit": true}

// Shadows reports whether a, a view scope (browse/<view>), takes a key that b (browse/any) also has: in that view
// a's action runs and b's does not, so the two are not a clash (DECISION manager → R2.U Q2: Kit keeps m and a).
func Shadows(a, b Scope) bool {
	return a.Mode == "browse" && b.Mode == "browse" && b.Panel == "any" && viewPanels[a.Panel]
}

// meet is Overlaps less shadowing: where two bindings of one key would both run.
func meet(a, b Scope) bool { return Overlaps(a, b) && !Shadows(a, b) && !Shadows(b, a) }

// Spec is one rebindable tec-h action, built by ui.Specs.
type Spec struct {
	ID      string
	Scopes  []Scope
	Default []string
	Fixed   bool
}

// Reserved is one built-in component binding, built by ui.Reserved. It cannot be rebound.
type Reserved struct {
	Name   string
	Scopes []Scope
	Keys   []string
}

// Problem is one thing wrong with the keys file. Line 0 is not from a file line.
type Problem struct {
	Line int
	Text string
}

// Bindings maps an action ID to the keys in effect. An unbound action stays in the map with no keys.
type Bindings map[string][]string

// The reasons KeyRefused gives.
var (
	ErrKeyNotStorable = errors.New("the keys file cannot hold # or ,") // Parse cuts at # and splits on ,
	ErrTypedText      = errors.New("typed text where the action also works while typing")
	ErrNotKeyName     = errors.New("not a key name")
)

const maxFile = 64 * 1024

// keyNames is the value set of Bubble Tea v1.3.11's keyNames table (key.go), without "runes" and " ".
// TestValidKeyMatchesBubbleTea keeps it equal to what KeyMsg.String() can return.
var keyNames = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`ctrl+@ ctrl+a ctrl+b ctrl+c ctrl+d ctrl+e ctrl+f ctrl+g ctrl+h tab ctrl+j ctrl+k ctrl+l
		enter ctrl+n ctrl+o ctrl+p ctrl+q ctrl+r ctrl+s ctrl+t ctrl+u ctrl+v ctrl+w ctrl+x ctrl+y ctrl+z esc
		ctrl+\ ctrl+] ctrl+^ ctrl+_ backspace up down right left shift+tab home end ctrl+home ctrl+end
		shift+home shift+end ctrl+shift+home ctrl+shift+end pgup pgdown ctrl+pgup ctrl+pgdown delete insert
		ctrl+up ctrl+down ctrl+right ctrl+left shift+up shift+down shift+right shift+left
		ctrl+shift+up ctrl+shift+down ctrl+shift+left ctrl+shift+right
		f1 f2 f3 f4 f5 f6 f7 f8 f9 f10 f11 f12 f13 f14 f15 f16 f17 f18 f19 f20`) {
		keyNames[n] = true
	}
}

// arrivesAs names the key a terminal delivers instead.
var arrivesAs = map[string]string{"ctrl+i": "tab", "ctrl+m": "enter", "ctrl+[": "esc"}

// ValidKey reports whether k is a name Bubble Tea's KeyMsg.String() can return,
// after at most one leading "alt+". The file word "space" is not a key name here.
func ValidKey(k string) bool {
	k = strings.TrimPrefix(k, "alt+")
	if k == " " || keyNames[k] {
		return true
	}
	return printable(k)
}

// printable is one non-space printable character.
func printable(k string) bool {
	r, n := utf8.DecodeRuneInString(k)
	return n == len(k) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r)
}

// typedText is a key a text box would receive as typing.
func typedText(k string) bool { return k == " " || printable(k) }

// Path is the keys file: $XDG_CONFIG_HOME/tec-h/keys, else ~/.config/tec-h/keys ("" when there is no home).
func Path() string {
	if dir := paths.Config(); dir != "" {
		return filepath.Join(dir, "keys")
	}
	return ""
}

// Load reads the file at Path. A missing file means the defaults.
func Load(specs []Spec, reserved []Reserved) (Bindings, []Problem) {
	path := Path()
	if path == "" {
		return Parse(strings.NewReader(""), specs, reserved)
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return Parse(strings.NewReader(""), specs, reserved)
	}
	if err == nil {
		defer f.Close()
		return Parse(f, specs, reserved)
	}
	b, _ := Parse(strings.NewReader(""), specs, reserved)
	return b, []Problem{{0, fmt.Sprintf("%s: %v", path, err)}}
}

// Parse applies a keys file over the defaults. Bad lines are listed and ignored.
func Parse(r io.Reader, specs []Spec, reserved []Reserved) (Bindings, []Problem) {
	b := Bindings{}
	byID := map[string]Spec{}
	for _, s := range specs {
		b[s.ID] = append([]string(nil), s.Default...)
		byID[s.ID] = s
	}
	data, err := io.ReadAll(io.LimitReader(r, maxFile+1))
	if err != nil {
		return reset(b, specs), []Problem{{0, "keys file: " + err.Error()}}
	}
	if len(data) > maxFile {
		return reset(b, specs), []Problem{{0, "keys file is over 64 KB, ignored"}}
	}

	var ps []Problem
	fileLine := map[string]int{} // action ID -> line that set it
	for i, raw := range strings.Split(string(data), "\n") {
		n := i + 1
		line, _, _ := strings.Cut(raw, "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, rhs, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok {
			ps = append(ps, Problem{n, "line needs: action = key, key"})
			continue
		}
		var ks []string
		if rhs = strings.TrimSpace(rhs); rhs != "" {
			for _, k := range strings.Split(rhs, ",") {
				if k = strings.TrimSpace(k); k == "space" {
					k = " "
				}
				ks = append(ks, k)
			}
		}
		if msg := checkLine(name, ks, byID, reserved); msg != "" {
			ps = append(ps, Problem{n, msg})
			continue
		}
		b[name] = dedupe(ks)
		fileLine[name] = n
	}
	ps = append(ps, conflicts(b, specs, reserved, fileLine)...)
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Line < ps[j].Line })
	return b, ps
}

func reset(b Bindings, specs []Spec) Bindings {
	for _, s := range specs {
		b[s.ID] = append([]string(nil), s.Default...)
	}
	return b
}

func dedupe(ks []string) []string {
	out := []string{}
	for _, k := range ks {
		if !contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func contains(ks []string, k string) bool {
	for _, x := range ks {
		if x == k {
			return true
		}
	}
	return false
}

// checkLine returns the problem with one rule, or "" when it applies.
func checkLine(name string, ks []string, byID map[string]Spec, reserved []Reserved) string {
	spec, ok := byID[name]
	if !ok {
		for _, r := range reserved {
			if r.Name == name {
				return name + ": built-in key, cannot be rebound"
			}
		}
		return name + ": unknown action"
	}
	if spec.Fixed {
		return name + ": fixed action, cannot be rebound"
	}
	for _, k := range ks {
		switch err := KeyRefused(spec, k); {
		case err == nil:
		case arrivesAs[k] != "":
			return fmt.Sprintf("%s is not a key name: a terminal sends it as %s", k, arrivesAs[k])
		case err == ErrTypedText:
			return fmt.Sprintf("%s: %s is typed text, cannot be bound where you type", name, show(k))
		default: // # and , never reach here: Parse cut and split on them
			return fmt.Sprintf("%q is not a key name", k)
		}
	}
	return ""
}

// KeyRefused says why spec's action cannot store key k, or nil. Rule K1: a printable key (one rune or space)
// is refused for an action with a typing or any scope, as the reader would drop that line.
func KeyRefused(spec Spec, k string) error {
	if k == "#" || k == "," {
		return ErrKeyNotStorable
	}
	if arrivesAs[k] != "" || !ValidKey(k) {
		return ErrNotKeyName
	}
	if typedText(k) {
		for _, s := range spec.Scopes {
			if s.Mode == "typing" || s.Mode == "any" {
				return ErrTypedText
			}
		}
	}
	return nil
}

func show(k string) string {
	if k == " " {
		return "space"
	}
	return k
}

// conflicts removes duplicate keys between actions and reports both kinds (plan 4.3).
func conflicts(b Bindings, specs []Spec, reserved []Reserved, fileLine map[string]int) []Problem {
	var ps []Problem
	for i, s1 := range specs {
		for _, s2 := range specs[i+1:] {
			for _, k := range append([]string(nil), b[s1.ID]...) {
				if !contains(b[s2.ID], k) || !anyOverlap(s1.Scopes, s2.Scopes) {
					continue
				}
				win, lose := laterWins(s1, s2, fileLine)
				if fileLine[win.ID] == 0 && fileLine[lose.ID] == 0 {
					continue // two defaults: the S3 check guarantees none
				}
				b[lose.ID] = Remove(b[lose.ID], k)
				text := fmt.Sprintf("%s moved from %s to %s", show(k), lose.ID, win.ID)
				if win.Fixed {
					text = fmt.Sprintf("%s is fixed to %s", show(k), win.ID)
				}
				line := fileLine[lose.ID]
				if line == 0 {
					line = fileLine[win.ID]
				}
				ps = append(ps, Problem{line, text})
			}
		}
	}
	for _, s := range specs {
		for _, k := range b[s.ID] {
			for _, r := range reserved {
				if !contains(r.Keys, k) {
					continue
				}
				if sc, ok := firstOverlap(s.Scopes, r.Scopes); ok {
					ps = append(ps, Problem{fileLine[s.ID], fmt.Sprintf("%s in %s now runs %s; %s no longer gets it", show(k), sc, s.ID, r.Name)})
				}
			}
		}
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Line < ps[j].Line })
	return ps
}

// laterWins picks who keeps a shared key: a Fixed action, else the file line (the later one), else neither is a default.
func laterWins(a, b Spec, fileLine map[string]int) (win, lose Spec) {
	if a.Fixed || (!b.Fixed && fileLine[a.ID] > fileLine[b.ID]) {
		return a, b
	}
	return b, a
}

// Remove returns a copy of ks without k.
func Remove(ks []string, k string) []string {
	out := []string{}
	for _, x := range ks {
		if x != k {
			out = append(out, x)
		}
	}
	return out
}

func anyOverlap(a, b []Scope) bool { _, ok := firstOverlap(a, b); return ok }

func specOf(specs []Spec, id string) Spec {
	for _, s := range specs {
		if s.ID == id {
			return s
		}
	}
	return Spec{}
}

// Clash names who already uses key where action id works: a built-in (reserved) binding first, since none can be taken,
// then another action. scope is where the two meet.
func Clash(b Bindings, specs []Spec, reserved []Reserved, id, key string) (who string, scope Scope, reservedRow bool, ok bool) {
	mine := specOf(specs, id).Scopes
	for _, r := range reserved {
		if contains(r.Keys, key) {
			if s, hit := firstOverlap(mine, r.Scopes); hit {
				return r.Name, s, true, true
			}
		}
	}
	for _, s := range specs {
		if s.ID != id && contains(b[s.ID], key) {
			if sc, hit := firstOverlap(mine, s.Scopes); hit {
				return s.ID, sc, false, true
			}
		}
	}
	return "", Scope{}, false, false
}

// taken: an action (id's own included) or a built-in binding holds k somewhere scopes reach.
func taken(b Bindings, specs []Spec, reserved []Reserved, scopes []Scope, k string) bool {
	for _, s := range specs {
		if contains(b[s.ID], k) && anyOverlap(scopes, s.Scopes) {
			return true
		}
	}
	for _, r := range reserved {
		if contains(r.Keys, k) && anyOverlap(scopes, r.Scopes) {
			return true
		}
	}
	return false
}

var qwerty = []string{"1234567890-=", "qwertyuiop[]\\", "asdfghjkl;'", "zxcvbnm,./"}

// candidates are the keys Suggest tries for pressed, in order: the other case, alt+, ctrl+, then the QWERTY
// neighbours left and right, then the keys above and below.
func candidates(pressed string) []string {
	core, hasAlt := strings.CutPrefix(pressed, "alt+")
	var out []string
	r := []rune(core)
	one := len(r) == 1
	if one && unicode.IsLetter(r[0]) {
		if unicode.IsUpper(r[0]) {
			out = append(out, string(unicode.ToLower(r[0])))
		} else {
			out = append(out, string(unicode.ToUpper(r[0])))
		}
	}
	if !hasAlt {
		out = append(out, "alt+"+core)
	}
	out = append(out, "ctrl+"+strings.ToLower(core))
	if !one || hasAlt {
		return out
	}
	upper := unicode.IsUpper(r[0])
	low := unicode.ToLower(r[0])
	for y, row := range qwerty {
		x := strings.IndexRune(row, low)
		if x < 0 {
			continue
		}
		at := func(y, x int) {
			if y >= 0 && y < len(qwerty) && x >= 0 && x < len(qwerty[y]) {
				n := rune(qwerty[y][x])
				if upper {
					n = unicode.ToUpper(n)
				}
				out = append(out, string(n))
			}
		}
		at(y, x-1)
		at(y, x+1)
		at(y-1, x)
		at(y+1, x)
		break
	}
	return out
}

// Suggest offers up to 3 free keys near pressed for action id: none taken where id works, none Ghostty swallows
// or rewrites (or rewrites into), none KeyRefused for id, and no alt+<printable or space> unless Ghostty sends
// Option as alt (rule A1). droppedAlt says rule A1 removed one.
func Suggest(b Bindings, specs []Spec, reserved []Reserved, id, pressed string, g GhosttyKeys) (keys []string, droppedAlt bool) {
	spec := specOf(specs, id)
	target := map[string]bool{}
	for _, to := range g.Rewritten {
		target[to] = true
	}
	for _, k := range candidates(pressed) {
		if len(keys) == 3 {
			break
		}
		if k == pressed || contains(keys, k) || KeyRefused(spec, k) != nil || taken(b, specs, reserved, spec.Scopes, k) ||
			g.Swallowed[k] != "" || g.Rewritten[k] != "" || target[k] {
			continue
		}
		if rest, ok := strings.CutPrefix(k, "alt+"); ok && typedText(rest) && g.Alt != AltSent {
			droppedAlt = true
			continue
		}
		keys = append(keys, k)
	}
	return keys, droppedAlt
}

// firstOverlap returns the (mode, panel) where two scope sets meet, with "any" resolved to the other side.
func firstOverlap(a, b []Scope) (Scope, bool) {
	for _, x := range a {
		for _, y := range b {
			if meet(x, y) {
				s := x
				if s.Mode == "any" {
					s.Mode = y.Mode
				}
				if s.Panel == "any" {
					s.Panel = y.Panel
				}
				return s, true
			}
		}
	}
	return Scope{}, false
}
