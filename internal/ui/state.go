package ui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"unicode/utf8"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

const (
	defaultPct     = 40
	minPct         = 25
	maxPct         = 70
	pctStep        = 5
	stateLimit     = 4 << 10
	textLimit      = 200 // runes of a kept text filter
	defaultGuardGB = 16
	minGuardGB     = 1
	maxGuardGB     = 256
)

type guardState struct {
	MemGB int `json:"memGB,omitempty"`
}

// listOrd is one list's order and filter (plan OF.2); zero values are the defaults.
type listOrd struct {
	Order string `json:"order,omitempty"`
	Dir   int    `json:"dir,omitempty"`
	Show  string `json:"show,omitempty"`
	Text  string `json:"text,omitempty"`
}

// views are the toggled details of the owner UI rule: off until turned on, a missing or bad field is off.
// Motion is the exception (owner M1): on until the owner presses N, which sets MotionSet.
// A zero Tab is the Chats view and a zero DetailPct is 40 (git-stats 4.7).
type views struct {
	Live        bool   `json:"live"`
	Waiting     bool   `json:"waiting"`
	Motion      bool   `json:"motion"`
	MotionSet   bool   `json:"motionSet,omitempty"`
	Spinner     string `json:"spinner,omitempty"` // the loading-line set's name; "" is Line
	Tab         string `json:"tab,omitempty"`
	TabBar      bool   `json:"tabBar"`
	StatsRows   bool   `json:"statsRows"`
	StatsAgents bool   `json:"statsAgents"`
	Detail      bool   `json:"detail"`
	DetailPct   int    `json:"detailPct,omitempty"`
}

// gitOrd is the Git view's last sub-view; "" is the Graph.
type gitOrd struct {
	Sub string `json:"sub,omitempty"`
}

// statsOrd is the Stats order and scope; "" is Running first and This project.
type statsOrd struct {
	Sort  string `json:"sort,omitempty"`
	Scope string `json:"scope,omitempty"`
}

// viewOrd is what the views remember besides the views object.
type viewOrd struct {
	Git   gitOrd
	Stats statsOrd
}

// appState is state.json: the agent pane share, both lists' order and filter (OF.5), the views, guard.memGB, the Git sub-view and the Stats order.
type appState struct {
	Pct    int        `json:"agentPanePct"`
	Chats  listOrd    `json:"chats"`
	Agents listOrd    `json:"agents"`
	Views  views      `json:"views"`
	Guard  guardState `json:"guard,omitempty"`
	Git    gitOrd     `json:"git"`
	Stats  statsOrd   `json:"stats"`
}

func (s appState) guardLimitGB() int {
	if s.Guard.MemGB >= minGuardGB && s.Guard.MemGB <= maxGuardGB {
		return s.Guard.MemGB
	}
	return defaultGuardGB
}

var (
	chatOrders  = []string{"status", "recent", "title"}
	agentOrders = []string{"tree", "status", "started", "work", "title"}
	shows       = []string{"all", "running", "waiting", "not"}
	tabs        = []string{"chats", "git", "stats", "apps"}
	gitSubs     = []string{"graph", "branches", "prs"}
	statsSorts  = []string{"running", "tokens", "cost", "newest"}
	statsScopes = []string{"project", "all", "machines"}
)

// statePath is ~/.config/tec-h/state.json, or $XDG_CONFIG_HOME/tec-h/state.json; "" with no home.
func statePath() string {
	if d := paths.Config(); d != "" {
		return filepath.Join(d, "state.json")
	}
	return ""
}

// loadState reads state.json. A missing file is the defaults; a file over 4 KiB or not JSON is the defaults
// and ok false (the start notice); an unknown or out-of-range field falls back to its default alone.
func loadState(path string) (s appState, ok bool) {
	s.Pct = defaultPct
	s.Views.Motion = true
	fi, err := os.Stat(path)
	if err != nil {
		return s, os.IsNotExist(err)
	}
	if fi.Size() > stateLimit {
		return s, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return s, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return s, false
	}
	if n, err := strconv.Atoi(string(m["agentPanePct"])); err == nil && n >= minPct && n <= maxPct && n%pctStep == 0 {
		s.Pct = n
	}
	s.Chats = loadOrd(m["chats"], chatOrders)
	s.Agents = loadOrd(m["agents"], agentOrders)
	var v map[string]json.RawMessage
	if json.Unmarshal(m["views"], &v) == nil {
		on := func(k string) bool { return string(v[k]) == "true" }
		set := on("motionSet")
		s.Views = views{Live: on("live"), Waiting: on("waiting"), Motion: !set || on("motion"), MotionSet: set, Tab: oneOf(v["tab"], tabs), TabBar: on("tabBar"),
			StatsRows: on("statsRows"), StatsAgents: on("statsAgents"), Detail: on("detail")}
		if n, err := strconv.Atoi(string(v["detailPct"])); err == nil && n >= minPct && n <= maxPct && n%pctStep == 0 {
			s.Views.DetailPct = n
		}
		var name string
		if json.Unmarshal(v["spinner"], &name) == nil {
			for _, ns := range spinnerSets {
				if ns.Name == name {
					s.Views.Spinner = name
				}
			}
		}
	}
	var g map[string]json.RawMessage
	if json.Unmarshal(m["guard"], &g) == nil {
		if n, err := strconv.Atoi(string(g["memGB"])); err == nil && n >= minGuardGB && n <= maxGuardGB {
			s.Guard.MemGB = n
		}
	}
	var gt, st map[string]json.RawMessage
	if json.Unmarshal(m["git"], &gt) == nil {
		s.Git.Sub = oneOf(gt["sub"], gitSubs)
	}
	if json.Unmarshal(m["stats"], &st) == nil {
		s.Stats = statsOrd{Sort: oneOf(st["sort"], statsSorts), Scope: oneOf(st["scope"], statsScopes)}
	}
	return s, true
}

// oneOf is a JSON string from set, else "".
func oneOf(raw json.RawMessage, set []string) string {
	var str string
	if json.Unmarshal(raw, &str) == nil && in(str, set) {
		return str
	}
	return ""
}

func loadOrd(raw json.RawMessage, orders []string) listOrd {
	var m map[string]json.RawMessage
	var o listOrd
	if json.Unmarshal(raw, &m) != nil {
		return o
	}
	var str string
	if json.Unmarshal(m["order"], &str) == nil && in(str, orders) {
		o.Order = str
	}
	if json.Unmarshal(m["show"], &str) == nil && in(str, shows) {
		o.Show = str
	}
	if n, err := strconv.Atoi(string(m["dir"])); err == nil && (n == 0 || n == 1) {
		o.Dir = n
	}
	if json.Unmarshal(m["text"], &str) == nil && utf8.RuneCountInString(str) <= textLimit {
		o.Text = oneLine(str)
	}
	return o
}

func in(s string, set []string) bool {
	for _, x := range set {
		if x == s {
			return true
		}
	}
	return false
}

// saveState writes the whole file atomically (temp file in the same folder, then rename), folder 0700, file 0600,
// so saving one setting never drops another.
func saveState(path string, s appState) error {
	if path == "" {
		return errors.New("no home folder to keep settings in")
	}
	if s.Guard.MemGB == 0 {
		if prev, ok := loadState(path); ok && prev.Guard.MemGB > 0 {
			s.Guard = prev.Guard
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
