package data

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// useCatalog copies testdata/catalog/<name> into the test HOME: settings.json and ~/.t3/caches.
func useCatalog(t *testing.T, e env, name string) {
	t.Helper()
	src, _ := filepath.Abs(filepath.Join("../../testdata/catalog", name))
	t3 := filepath.Join(e.home, ".t3")
	must(t, os.WriteFile(filepath.Join(t3, "userdata", "settings.json"), []byte(readFile(t, filepath.Join(src, "settings.json"))), 0o644))
	must(t, os.MkdirAll(filepath.Join(t3, "caches"), 0o755))
	fs, err := os.ReadDir(filepath.Join(src, "caches"))
	must(t, err)
	for _, f := range fs {
		must(t, os.WriteFile(filepath.Join(t3, "caches", f.Name()), []byte(readFile(t, filepath.Join(src, "caches", f.Name()))), 0o644))
	}
}

func writeT3(t *testing.T, e env, rel, body string) {
	t.Helper()
	p := filepath.Join(e.home, ".t3", rel)
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, []byte(body), 0o644))
}

func catalog(t *testing.T) Catalog {
	t.Helper()
	c, err := machine(t, LocalLabel).Catalog(context.Background())
	must(t, err)
	return c
}

func railIDs(c Catalog) (ids, names []string) {
	for _, p := range c.Providers {
		ids, names = append(ids, p.ID), append(names, p.Name)
	}
	return
}

func model(t *testing.T, c Catalog, prov, slug string) CatModel {
	t.Helper()
	for _, p := range c.Providers {
		for _, m := range p.Models {
			if p.ID == prov && m.Slug == slug {
				return m
			}
		}
	}
	t.Fatalf("no %s/%s", prov, slug)
	return CatModel{}
}

func defaultLevel(m CatModel) string {
	d := ""
	for _, l := range m.Levels {
		if l.Default {
			d += l.ID + ";"
		}
	}
	return strings.TrimSuffix(d, ";")
}

func levelIDs(m CatModel) (ids []string) {
	for _, l := range m.Levels {
		ids = append(ids, l.ID)
	}
	return
}

const oneModel = `[{"slug":"m","name":"M","capabilities":{"optionDescriptors":[]}}]`

func TestCatalogProvidersAndOrder(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	c := catalog(t)
	ids, names := railIDs(c)
	if !reflect.DeepEqual(ids, []string{"codex", "claudeAgent", "claudeMax", "antigravity", "hermes"}) ||
		!reflect.DeepEqual(names, []string{"Codex", "Claude", "Claude (Max)", "Antigravity", "Hermes"}) {
		t.Fatalf("rail %v %v", ids, names)
	}
	if c.Providers[3].Status != "error" || c.Providers[3].Driver != "antigravity" || c.Providers[0].Status != "ready" {
		t.Fatalf("status/driver: %+v", c.Providers[3])
	}
	if c.Default != (ModelChoice{"claudeAgent", "claude-opus-5-5"}) {
		t.Fatalf("default %+v", c.Default)
	}
	if len(c.Favorites) != 11 || c.Favorites[0] != (ModelChoice{"claudeAgent", "claude-opus-5-5"}) || c.Favorites[1].Provider != "hermes" {
		t.Fatalf("favorites in file order: %+v", c.Favorites)
	}

	t.Run("disabled, broken and oversized providers are absent, and so are their favorites", func(t *testing.T) {
		writeT3(t, e, "userdata/settings.json", `{"favorites":[{"provider":"claudeAgent","model":"claude-opus-5-5"},{"provider":"off","model":"m"},{"provider":"cfgoff","model":"m"},{"provider":"broken","model":"m"}],
"fallbackModelSelection":{"instanceId":"claudeAgent","model":"claude-opus-5-5"},
"providerInstances":{"off":{"driver":"x","enabled":false},"cfgoff":{"driver":"x","enabled":true,"config":{"enabled":false}},
"broken":{"driver":"x","enabled":true},"huge":{"driver":"x","enabled":true},"nocache":{"driver":"x","enabled":true}}}`)
		writeT3(t, e, "caches/off.json", `{"driver":"x","displayName":"Off","enabled":true,"status":"ready","models":`+oneModel+`}`)
		writeT3(t, e, "caches/cfgoff.json", `{"driver":"x","displayName":"CfgOff","enabled":false,"status":"disabled","models":`+oneModel+`}`)
		writeT3(t, e, "caches/broken.json", `{"driver":"x",`)
		writeT3(t, e, "caches/huge.json", `{"driver":"x","displayName":"Huge","enabled":true,"models":`+oneModel+`}`+strings.Repeat(" ", 1<<20))
		c := catalog(t)
		if ids, _ := railIDs(c); !reflect.DeepEqual(ids, []string{"codex", "claudeAgent"}) { // the built-ins; these settings name no others that qualify
			t.Fatalf("rail %v", ids)
		}
		if !reflect.DeepEqual(c.Favorites, []ModelChoice{{"claudeAgent", "claude-opus-5-5"}}) {
			t.Fatalf("favorites %+v", c.Favorites)
		}
	})
}

func TestCatalogDevboxShape(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "devbox")
	c := catalog(t)
	if ids, _ := railIDs(c); !reflect.DeepEqual(ids, []string{"codex", "claudeAgent", "claudeTeam", "hermes"}) {
		t.Fatalf("rail %v", ids)
	}
	for _, f := range c.Favorites {
		if f.Provider == "claudeAgent_2" {
			t.Fatalf("stale cache's favorite listed: %+v", c.Favorites)
		}
	}
	if m := model(t, c, "hermes", "anthropic:claude-opus-5-5"); m.ReasoningID != "" || len(m.Levels) != 0 {
		t.Fatalf("session-mode is no reasoning column: %+v", m)
	}

	p := filepath.Join(e.home, ".t3", "userdata", "settings.json")
	s := strings.Replace(readFile(t, p), `"providerInstances": {`, `"providerInstances": {"claudeAgent_2": {"driver": "claudeAgent", "enabled": true},`, 1)
	must(t, os.WriteFile(p, []byte(s), 0o644))
	c = catalog(t)
	ids, names := railIDs(c)
	if !reflect.DeepEqual(ids, []string{"codex", "claudeAgent", "claudeAgent_2", "claudeTeam", "hermes"}) || names[1] != "Claude" || names[2] != "Claude" {
		t.Fatalf("rail %v %v", ids, names)
	}
	if len(c.Favorites) != 5 {
		t.Fatalf("favorites %+v", c.Favorites)
	}
}

func TestCatalogLevels(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	c := catalog(t)

	opus := model(t, c, "claudeAgent", "claude-opus-5-5")
	if !opus.Default || opus.Name != "Claude Opus 5.5" || opus.ReasoningID != "effort" ||
		!reflect.DeepEqual(levelIDs(opus), []string{"low", "medium", "high", "xhigh", "max"}) || opus.Levels[3].Label != "Extra High" ||
		defaultLevel(opus) != "medium" || opus.Fast == nil || *opus.Fast != (ModelOption{"fastMode", "true"}) || !opus.Ultra {
		t.Fatalf("opus %+v", opus)
	}
	if s := model(t, c, "claudeAgent", "claude-sonnet-5-5"); s.Default || s.Fast != nil || !s.Ultra || defaultLevel(s) != "high" {
		t.Fatalf("sonnet %+v", s)
	}
	if g := model(t, c, "codex", "gpt-6.2-sol"); g.ReasoningID != "reasoningEffort" || defaultLevel(g) != "low" ||
		g.Fast == nil || *g.Fast != (ModelOption{"serviceTier", "priority"}) || g.Ultra {
		t.Fatalf("codex %+v", g)
	}
	if h := model(t, c, "hermes", "openrouter:deepseek/deepseek-v4.1-flash-1017"); h.ReasoningID != "reasoning_effort" || defaultLevel(h) != "medium" || len(h.Levels) != 8 {
		t.Fatalf("hermes: from currentValue, edit policy not taken: %+v", h)
	}
	if a := model(t, c, "antigravity", "gemini-3.8-flash"); a.ReasoningID != "thinking_level" || defaultLevel(a) != "high" {
		t.Fatalf("antigravity flash %+v", a)
	}
	if a := model(t, c, "antigravity", "claude-sonnet-4-6"); !reflect.DeepEqual(levelIDs(a), []string{"low", "medium", "high"}) || defaultLevel(a) != "" {
		t.Fatalf("antigravity sonnet: no default %+v", a)
	}
	if h := model(t, c, "claudeAgent", "claude-haiku-4-5"); h.ReasoningID != "" || h.Levels != nil || h.Fast != nil || h.Ultra {
		t.Fatalf("haiku: no reasoning select %+v", h)
	}

	t.Run("currentValue outside the options falls back to isDefault; role marks the column", func(t *testing.T) {
		writeT3(t, e, "userdata/settings.json", `{"providerInstances":{"x":{"driver":"x","enabled":true}}}`)
		sel := func(id, extra, cur string) string {
			return `{"id":"` + id + `","type":"select"` + extra + `,"currentValue":` + cur + `,"options":[{"id":"low"},{"id":"high","isDefault":true},{"id":"ultrathink"}],"promptInjectedValues":["ultrathink"]}`
		}
		m := func(slug, d string) string {
			return `{"slug":"` + slug + `","name":"` + slug + `","capabilities":{"optionDescriptors":[` + d + `]}}`
		}
		writeT3(t, e, "caches/x.json", `{"driver":"x","displayName":"X","enabled":true,"status":"ready","models":[`+
			m("bogus", sel("effort", "", `"bogus"`))+","+m("injected", sel("effort", "", `"ultrathink"`))+","+
			m("role", sel("depth", `,"role":"reasoning"`, `"low"`))+","+
			m("fasttier", `{"id":"serviceTier","type":"select","options":[{"id":"default","label":"Standard"},{"id":"fast","label":"Quick"}]}`)+"]}")
		c := catalog(t)
		if d := defaultLevel(model(t, c, "x", "bogus")); d != "high" {
			t.Fatalf("bogus currentValue: %q", d)
		}
		if i := model(t, c, "x", "injected"); defaultLevel(i) != "high" || len(i.Levels) != 2 {
			t.Fatalf("injected currentValue: %+v", i)
		}
		if r := model(t, c, "x", "role"); r.ReasoningID != "depth" || defaultLevel(r) != "low" {
			t.Fatalf("role: %+v", r)
		}
		if f := model(t, c, "x", "fasttier").Fast; f == nil || *f != (ModelOption{"serviceTier", "fast"}) {
			t.Fatalf("serviceTier with id fast: %+v", f)
		}
	})
}

func TestCatalogOptionsFromHelp(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	if c := catalog(t); !c.Options || c.T3Version != "v0.1.11" {
		t.Fatalf("%v %q", c.Options, c.T3Version)
	}
	t.Setenv("FAKE_T3_NO_OPTION", "1")
	t.Setenv("FAKE_T3_VERSION", "t3 v0.1.9")
	if c := catalog(t); c.Options || c.T3Version != "v0.1.9" {
		t.Fatalf("%v %q", c.Options, c.T3Version)
	}
	for _, v := range []string{"t3 v0.1.10-beta", "t3 v0.1.9\nextra", "v0.1.9; rm -rf ~", ""} {
		t.Setenv("FAKE_T3_VERSION", v)
		if c := catalog(t); c.T3Version != "" {
			t.Fatalf("%q -> %q", v, c.T3Version)
		}
	}
}

func TestStartOptionsArgv(t *testing.T) {
	e := setup(t)
	b, ctx := machine(t, LocalLabel), context.Background()
	_, err := b.Start(ctx, "/work/a", "go", ModelChoice{"claudeAgent", "claude-opus-5-5"}, []ModelOption{{"effort", "high"}, {"fastMode", "true"}})
	must(t, err)
	_, err = b.Start(ctx, "/work/a", "go", ModelChoice{"codex", "gpt-6.2-sol"}, []ModelOption{{"reasoningEffort", "max"}, {"serviceTier", "priority"}})
	must(t, err)
	got := readFile(t, e.log)
	for _, want := range []string{
		"thread\nstart\n/work/a\n-\n--provider\nclaudeAgent\n--model\nclaude-opus-5-5\n--option\neffort=high\n--option\nfastMode=true\n--json\n--\n",
		"thread\nstart\n/work/a\n-\n--provider\ncodex\n--model\ngpt-6.2-sol\n--option\nreasoningEffort=max\n--option\nserviceTier=priority\n--json\n--\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("argv: %q", got)
		}
	}
}

func TestStartOptionsRefused(t *testing.T) {
	e := setup(t)
	b, ctx := machine(t, LocalLabel), context.Background()
	t.Setenv("FAKE_T3_NO_OPTION", "1")
	if _, err := b.Start(ctx, "/work/a", "go", ModelChoice{"claudeAgent", "m"}, []ModelOption{{"effort", "high"}}); err == nil ||
		!strings.Contains(err.Error(), "this machine's t3 cannot set model options") {
		t.Fatalf("no --option: %v", err)
	}
	if strings.Contains(readFile(t, e.log), "start\n/work/a") {
		t.Fatal("thread start ran without --option support")
	}
	t.Setenv("FAKE_T3_NO_OPTION", "")
	must(t, os.Remove(e.log))
	for _, o := range []ModelOption{{"-x", "1"}, {"a=b", "1"}, {"", "1"}, {"a b", "1"}, {"effort", ""}, {"effort", "-1"}, {"effort", "a=b"}, {"effort", "a\tb"}, {"effort", "a\nb"}} {
		if _, err := b.Start(ctx, "/work/a", "go", ModelChoice{"claudeAgent", "m"}, []ModelOption{o}); err == nil {
			t.Fatalf("%q accepted", o)
		}
	}
	if _, err := os.Stat(e.log); err == nil {
		t.Fatalf("t3 ran: %q", readFile(t, e.log))
	}
}

func settingsPath(e env) string { return filepath.Join(e.home, ".t3", "userdata", "settings.json") }

func topKeys(t *testing.T, b []byte) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	must(t, json.Unmarshal(b, &m))
	return m
}

func favorites(t *testing.T, e env) (fs []ModelChoice) {
	t.Helper()
	must(t, json.Unmarshal(topKeys(t, []byte(readFile(t, settingsPath(e))))["favorites"], &fs))
	return
}

// JSON.stringify(v, null, 2) layout, as T3 writes it.
const starSettings = `{
  "zeta": {
    "nested": [
      1,
      {
        "b": "x & <y> é"
      }
    ],
    "empty": {}
  },
  "favorites": [
    {
      "provider": "claudeAgent",
      "model": "claude-opus-5-5"
    }
  ],
  "num": 1.50,
  "providerInstances": {
    "claudeMax": {
      "driver": "claudeAgent",
      "displayName": "Claude (Max)",
      "enabled": true
    }
  }
}
`

func TestStarModelKeepsOtherKeys(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	writeT3(t, e, "userdata/settings.json", starSettings)
	b, ctx := machine(t, LocalLabel), context.Background()
	codex := ModelChoice{"codex", "gpt-6.2-sol"}
	must(t, b.StarModel(ctx, codex, true))
	must(t, b.StarModel(ctx, codex, true)) // idempotent
	if fs := favorites(t, e); !reflect.DeepEqual(fs, []ModelChoice{{"claudeAgent", "claude-opus-5-5"}, codex}) {
		t.Fatalf("on: %+v", fs)
	}
	orig, now := topKeys(t, []byte(starSettings)), topKeys(t, []byte(readFile(t, settingsPath(e))))
	for k, v := range orig {
		if k != "favorites" && !bytes.Equal(v, now[k]) {
			t.Fatalf("key %s changed:\n%s\n%s", k, v, now[k])
		}
	}
	must(t, b.StarModel(ctx, codex, false))
	if fs := favorites(t, e); !reflect.DeepEqual(fs, []ModelChoice{{"claudeAgent", "claude-opus-5-5"}}) {
		t.Fatalf("off: %+v", fs)
	}
	if now := topKeys(t, []byte(readFile(t, settingsPath(e)))); len(now) != len(orig) || !bytes.Equal(now["zeta"], orig["zeta"]) {
		t.Fatalf("after off: %s", readFile(t, settingsPath(e)))
	}
}

func TestStarModelRetriesWhenFileChanged(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	writeT3(t, e, "userdata/settings.json", starSettings)
	b, ctx := machine(t, LocalLabel), context.Background()
	n := 0
	outside := func() { // another writer (the T3 app) changes one key
		n++
		writeT3(t, e, "userdata/settings.json", strings.Replace(starSettings, `"num": 1.50`, `"num": `+strconv.Itoa(n), 1))
	}
	beforeRename = func() {
		if n == 0 {
			outside()
		}
	}
	defer func() { beforeRename = nil }()
	must(t, b.StarModel(ctx, ModelChoice{"codex", "gpt-6.2-sol"}, true))
	got := readFile(t, settingsPath(e))
	if !strings.Contains(got, `"num": 1,`) || len(favorites(t, e)) != 2 {
		t.Fatalf("both changes kept: %s", got)
	}

	beforeRename = outside
	err := b.StarModel(ctx, ModelChoice{"codex", "gpt-6-astra"}, true)
	if err == nil || !strings.Contains(err.Error(), "settings.json kept changing; try again") || n != 4 {
		t.Fatalf("%v after %d outside changes", err, n)
	}
	if got := readFile(t, settingsPath(e)); got != strings.Replace(starSettings, `"num": 1.50`, `"num": 4`, 1) {
		t.Fatalf("file must be the last outside change: %s", got)
	}
}

func TestStarModelBadFile(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	b, ctx := machine(t, LocalLabel), context.Background()
	for _, c := range []ModelChoice{{"nope", "claude-opus-5-5"}, {"codex", "nope"}, {"cursor", "m"}} {
		before := readFile(t, settingsPath(e))
		if err := b.StarModel(ctx, c, true); err == nil || readFile(t, settingsPath(e)) != before {
			t.Fatalf("%+v: %v", c, err)
		}
	}
	writeT3(t, e, "userdata/settings.json", "not json {")
	if err := b.StarModel(ctx, ModelChoice{"codex", "gpt-6.2-sol"}, true); err == nil || readFile(t, settingsPath(e)) != "not json {" {
		t.Fatalf("%v", err)
	}
	// code check r1 #5: JSON that is not an object (null parses into a nil map) is refused, never written
	for _, body := range []string{"null", "[]", "3"} {
		writeT3(t, e, "userdata/settings.json", body)
		for _, on := range []bool{true, false} {
			if err := b.StarModel(ctx, ModelChoice{"codex", "gpt-6.2-sol"}, on); err == nil || readFile(t, settingsPath(e)) != body {
				t.Fatalf("%s, on %v: %v", body, on, err)
			}
		}
	}
	writeT3(t, e, "userdata/settings.json", "null")
	if _, err := starOnce(settingsPath(e), favorite{Provider: "codex", Model: "gpt-6.2-sol"}, false); err == nil || err.Error() != "settings.json: not an object" {
		t.Fatalf("starOnce on %q: %v", readFile(t, settingsPath(e)), err)
	}
}

func TestStarModelSymlinkAndMode(t *testing.T) {
	e := setup(t)
	useCatalog(t, e, "mac")
	real := filepath.Join(e.home, "dotfiles", "settings.json")
	must(t, os.MkdirAll(filepath.Dir(real), 0o755))
	must(t, os.WriteFile(real, []byte(starSettings), 0o644))
	must(t, os.Chmod(real, 0o644))
	must(t, os.Remove(settingsPath(e)))
	must(t, os.Symlink(real, settingsPath(e)))
	must(t, machine(t, LocalLabel).StarModel(context.Background(), ModelChoice{"codex", "gpt-6.2-sol"}, true))
	if fi, err := os.Lstat(settingsPath(e)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v %v", fi, err)
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if !strings.Contains(readFile(t, real), "gpt-6.2-sol") {
		t.Fatal("target not written")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(real), "*")); len(left) != 1 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestRemoteCatalogUnknownVerbStaysReachable(t *testing.T) {
	setup(t)
	old := filepath.Join(t.TempDir(), "old-tec-h")
	must(t, os.WriteFile(old, []byte("#!/bin/sh\necho '{\"error\":\"unknown verb catalog\"}'\nexit 1\n"), 0o755))
	t.Setenv("FAKE_SSH_EXEC", old)
	b := machine(t, "devbox")
	if _, err := b.Catalog(context.Background()); err == nil || err.Error() != "unknown verb catalog" || !b.Machine().Reachable {
		t.Fatalf("%v %+v", err, b.Machine())
	}
}
