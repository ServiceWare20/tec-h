package data

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

const maxJSON = 1 << 20

// readLimited reads a file of at most 1 MiB.
func readLimited(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxJSON+1))
	if err == nil && len(b) > maxJSON {
		err = fmt.Errorf("%s is over 1 MiB", filepath.Base(p))
	}
	return b, err
}

type rawSettings struct {
	Favorites              []ModelChoice
	FallbackModelSelection struct{ InstanceID, Model string } `json:"fallbackModelSelection"`
	ProviderInstances      map[string]struct {
		Enabled *bool
		Driver  string
	} `json:"providerInstances"`
}

func (l *local) settings() (rawSettings, error) {
	var s rawSettings
	b, err := readLimited(filepath.Join(l.dir, "settings.json"))
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		return s, errors.New("settings.json: " + err.Error())
	}
	return s, nil
}

type rawOption struct {
	ID, Label string
	IsDefault bool
}

type rawDescriptor struct {
	ID, Type, Role       string
	CurrentValue         any
	Options              []rawOption
	PromptInjectedValues []string
}

type rawCache struct {
	DisplayName, Driver, Status string
	Enabled                     *bool
	Models                      []struct {
		Slug, Name   string
		IsDefault    bool
		Capabilities struct{ OptionDescriptors []rawDescriptor }
	}
}

var (
	reasoningIDs = []string{"effort", "reasoningEffort", "reasoning_effort", "thinking_level"}
	driverOrder  = []string{"codex", "claudeAgent", "antigravity", "acpRegistry"}
	versionRe    = regexp.MustCompile(`^t3 (v[0-9]+\.[0-9]+\.[0-9]+)$`)
)

// providers lists what T3 lists: the built-in codex and claudeAgent plus settings' providerInstances,
// minus any disabled in settings or in its cache, and any whose cache is missing, unreadable or has no model.
func (l *local) providers(s rawSettings) []Provider {
	listed := map[string]bool{"codex": true, "claudeAgent": true}
	for id, p := range s.ProviderInstances {
		listed[id] = p.Enabled == nil || *p.Enabled
	}
	var ps []Provider
	for id, on := range listed {
		if !on {
			continue
		}
		b, err := readLimited(filepath.Join(filepath.Dir(l.dir), "caches", id+".json"))
		var c rawCache
		if err != nil || json.Unmarshal(b, &c) != nil || (c.Enabled != nil && !*c.Enabled) || len(c.Models) == 0 {
			continue
		}
		p := Provider{ID: id, Name: c.DisplayName, Driver: c.Driver, Status: c.Status}
		for _, m := range c.Models {
			cm := CatModel{Slug: m.Slug, Name: m.Name, Default: m.IsDefault}
			for _, d := range m.Capabilities.OptionDescriptors {
				switch {
				case d.Type == "boolean" && d.ID == "fastMode":
					cm.Fast = &ModelOption{"fastMode", "true"}
				case d.Type == "boolean" && d.ID == "ultracode":
					cm.Ultra = true
				case d.Type == "select" && d.ID == "serviceTier":
					if i := slices.IndexFunc(d.Options, func(o rawOption) bool { return o.ID == "fast" || o.Label == "Fast" }); i >= 0 {
						cm.Fast = &ModelOption{"serviceTier", d.Options[i].ID}
					}
				case d.Type == "select" && cm.ReasoningID == "" && (d.Role == "reasoning" || slices.Contains(reasoningIDs, d.ID)):
					cm.ReasoningID, cm.Levels = d.ID, levels(d)
				}
			}
			p.Models = append(p.Models, cm)
		}
		ps = append(ps, p)
	}
	rank := func(p Provider) int {
		if i := slices.Index(driverOrder, p.Driver); i >= 0 {
			return i
		}
		return len(driverOrder)
	}
	notBuiltIn := func(p Provider) int {
		if p.ID == p.Driver {
			return 0
		}
		return 1
	}
	slices.SortFunc(ps, func(a, b Provider) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Driver, b.Driver), cmp.Compare(notBuiltIn(a), notBuiltIn(b)),
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return ps
}

// levels drops prompt-injected values and marks T3's default: currentValue when it is a remaining option, else isDefault.
func levels(d rawDescriptor) []Level {
	cur, _ := d.CurrentValue.(string)
	var ls []Level
	def, isDef := -1, -1
	for _, o := range d.Options {
		if slices.Contains(d.PromptInjectedValues, o.ID) {
			continue
		}
		if o.ID == cur {
			def = len(ls)
		}
		if o.IsDefault && isDef < 0 {
			isDef = len(ls)
		}
		ls = append(ls, Level{ID: o.ID, Label: o.Label})
	}
	if def < 0 {
		def = isDef
	}
	if def >= 0 {
		ls[def].Default = true
	}
	return ls
}

func (l *local) Catalog(ctx context.Context) (Catalog, error) {
	s, err := l.settings()
	if err != nil {
		return Catalog{}, err
	}
	c := Catalog{Providers: l.providers(s), Default: ModelChoice{s.FallbackModelSelection.InstanceID, s.FallbackModelSelection.Model}}
	for _, f := range s.Favorites {
		if slices.ContainsFunc(c.Providers, func(p Provider) bool { return p.ID == f.Provider }) {
			c.Favorites = append(c.Favorites, f)
		}
	}
	c.Options = l.hasOptions(ctx)
	if b, err := l.run(ctx, "", "--version"); err == nil {
		if m := versionRe.FindStringSubmatch(string(bytes.TrimSuffix(b, []byte("\n")))); m != nil {
			c.T3Version = m[1]
		}
	}
	return c, nil
}

// hasOptions reports whether this machine's t3 takes `thread start --option` (v0.1.9 does not).
func (l *local) hasOptions(ctx context.Context) bool {
	b, err := l.run(ctx, "", "thread", "start", "--help")
	return err == nil && bytes.Contains(b, []byte("--option"))
}

// beforeRename is a test seam: it runs after the temp file is written, before the re-check and rename.
var beforeRename func()

type favorite struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// StarModel adds (on) or removes (off) a favorite in T3's settings.json, keeping every other key's bytes.
// The T3 app re-reads the file before each of its own writes, so a write that lands between two reads is retried, not lost.
func (l *local) StarModel(ctx context.Context, c ModelChoice, on bool) error {
	path, err := filepath.EvalSymlinks(filepath.Join(l.dir, "settings.json"))
	if err != nil {
		return err
	}
	if on {
		s, err := l.settings()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(l.providers(s), func(p Provider) bool {
			return p.ID == c.Provider && slices.ContainsFunc(p.Models, func(m CatModel) bool { return m.Slug == c.Model })
		}) {
			return fmt.Errorf("no model %s on provider %s", trim(c.Model), trim(c.Provider))
		}
	}
	for range 3 {
		if done, err := starOnce(path, favorite(c), on); done || err != nil {
			return err
		}
	}
	return errors.New("settings.json kept changing; try again")
}

// starOnce does one read-change-write; done is false when the file changed under it and nothing was written.
func starOnce(path string, f favorite, on bool) (done bool, err error) {
	orig, err := readLimited(path)
	if err != nil {
		return false, err
	}
	var top map[string]json.RawMessage
	var favs []favorite
	if err := json.Unmarshal(orig, &top); err != nil {
		return false, errors.New("settings.json: " + err.Error())
	}
	if top == nil { // `null` parses into a nil map
		return false, errors.New("settings.json: not an object")
	}
	if raw, ok := top["favorites"]; ok {
		if err := json.Unmarshal(raw, &favs); err != nil {
			return false, errors.New("settings.json favorites: " + err.Error())
		}
	}
	want := slices.DeleteFunc(slices.Clone(favs), func(x favorite) bool { return x == f })
	if on {
		if len(want) < len(favs) {
			return true, nil
		}
		want = append(want, f)
	} else if len(want) == len(favs) {
		return true, nil
	}
	if want == nil {
		want = []favorite{}
	}
	top["favorites"], _ = json.Marshal(want)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ") // T3's own layout (JSON.stringify(v, null, 2)), so untouched keys keep their bytes
	if err := enc.Encode(top); err != nil {
		return false, err
	}

	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "settings-*.tmp")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(buf.Bytes())
	if err == nil {
		err = tmp.Chmod(fi.Mode().Perm())
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if beforeRename != nil {
		beforeRename()
	}
	if now, err := readLimited(path); err != nil || !bytes.Equal(now, orig) {
		return false, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, err
	}
	var check struct{ Favorites []favorite }
	if b, err := readLimited(path); err != nil || json.Unmarshal(b, &check) != nil || !slices.Equal(check.Favorites, want) {
		return false, errors.New("settings.json changed while saving the favorite; try again")
	}
	return true, nil
}
