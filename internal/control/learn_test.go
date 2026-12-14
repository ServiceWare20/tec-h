package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// learnEnv is a temp HOME, XDG dirs and Claude/Codex homes, plus a copy of the fixture account home.
func learnEnv(t *testing.T) (home string) {
	t.Helper()
	d := t.TempDir()
	for k, v := range map[string]string{"HOME": d, "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache", "XDG_DATA_HOME": "data", "CLAUDE_CONFIG_DIR": "cc", "CODEX_HOME": "codex"} {
		if k != "HOME" {
			v = filepath.Join(d, v)
		}
		t.Setenv(k, v)
	}
	home = filepath.Join(d, ".claude")
	if err := os.CopyFS(home, os.DirFS("testdata/learn/home")); err != nil {
		t.Fatal(err)
	}
	return home
}

var learnT0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// learnStops: two stops of one rule, one rule-less stop, one rule no skill matches, one too old, one with a
// control character.
func learnStops(t *testing.T) {
	t.Helper()
	for _, s := range []struct {
		why string
		at  time.Time
	}{
		{"9.1 GB > 6 GB cap (rule caps.memory)", learnT0.Add(-time.Hour)},
		{"7.0 GB > 6 GB cap (rule caps.memory)", learnT0},
		{"disk writer filled 40 GB\x1b[2J", learnT0},
		{"sent 3 GB out (rule net.egress)", learnT0},
		{"old (rule caps.cpu)", learnT0.Add(-31 * 24 * time.Hour)},
	} {
		if err := AppendStop("c1", "pid 4242", s.why, s.at); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLearnGuardLessons(t *testing.T) {
	learnEnv(t)
	learnStops(t)
	ls, err := GuardLessons(learnT0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 3 {
		t.Fatalf("want 3 lessons (one per rule, old one dropped), got %d: %+v", len(ls), ls)
	}
	mem := ls[slices.IndexFunc(ls, func(l Lesson) bool { return strings.Contains(l.Text, "caps.memory") })]
	if mem.Seen != 2 || !mem.Last.Equal(learnT0) {
		t.Fatalf("caps.memory lesson: %+v", mem)
	}
	for _, l := range ls {
		if strings.ContainsAny(l.Text, "\x1b\n") || strings.Contains(l.Text, "caps.cpu") {
			t.Fatalf("lesson text: %q", l.Text)
		}
	}
}

// TestLearnWritesOnlyProposals: risky logic (plan K3). Every file Learn opens for writing or removes is under the
// proposals folder, it reads only the home's skills, and it never adds a skill.
func TestLearnWritesOnlyProposals(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	dir, err := ProposalsDir()
	if err != nil {
		t.Fatal(err)
	}
	// A stale proposal of this home is removed; another home's is kept.
	sub := filepath.Join(dir, learnSub(home))
	if !strings.HasPrefix(filepath.Base(sub), "claude-") {
		t.Fatalf("home folder %s", sub)
	}
	for _, p := range []string{filepath.Join(sub, "gone.diff"), filepath.Join(dir, "other", "x.diff")} {
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte("x"), 0o600)
	}
	var writes, reads []string
	oldOpen, oldRead, oldRemove := learnOpen, OpenFile, learnRemove
	t.Cleanup(func() { learnOpen, OpenFile, learnRemove = oldOpen, oldRead, oldRemove })
	learnOpen = func(p string, flag int, perm os.FileMode) (*os.File, error) {
		writes = append(writes, p)
		return oldOpen(p, flag, perm)
	}
	learnRemove = func(p string) error { writes = append(writes, p); return oldRemove(p) }
	OpenFile = func(p string, flag int) (*os.File, error) { reads = append(reads, p); return oldRead(p, flag) }

	ls, err := GuardLessons(learnT0)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) == 0 {
		t.Fatal("nothing written")
	}
	for _, p := range writes {
		if !within(p, dir) {
			t.Fatalf("wrote outside proposals/: %s", p)
		}
	}
	for _, p := range reads {
		if !within(p, filepath.Join(home, "skills")) {
			t.Fatalf("read outside the home's skills: %s", p)
		}
	}
	want := []string{filepath.Join(sub, "escape.diff"), filepath.Join(sub, "guard-limits.diff")}
	if !slices.Equal(r.Proposals, want) {
		t.Fatalf("proposals %v, want %v", r.Proposals, want)
	}
	if len(r.Unmatched) != 1 || !strings.Contains(r.Unmatched[0].Text, "net.egress") {
		t.Fatalf("unmatched: %+v", r.Unmatched)
	}
	if _, err := os.Stat(filepath.Join(sub, "gone.diff")); !os.IsNotExist(err) {
		t.Fatalf("stale proposal kept: %v", err)
	}
	if n, err := OpenProposals(); n != 3 || err != nil { // two of this home, one of another
		t.Fatalf("OpenProposals = %d, %v", n, err)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "skills"))
	if len(ents) != 6 {
		t.Fatalf("skills changed: %d folders", len(ents))
	}
}

// TestLearnProposalApplies: each diff applies with git apply, adds the lesson under ## Lessons, keeps the front
// matter (writing-skills: the description is not touched), and once applied Learn has nothing left to propose.
func TestLearnProposalApplies(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 2 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	before, _ := os.ReadFile(filepath.Join(home, "skills", "guard-limits", "SKILL.md"))
	for _, p := range r.Proposals {
		b, _ := os.ReadFile(p)
		if !strings.Contains(string(b), "#   patch -p1 -d "+shellQuote(home)+" -i "+shellQuote(p)+"\n") {
			t.Fatalf("header lacks the patch command:\n%s", b)
		}
		// Run from an unrelated folder: the command in the header works wherever the owner runs it.
		cmd := exec.Command("patch", "-s", "-p1", "-d", home, "-i", p)
		cmd.Dir = t.TempDir()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("patch %s: %v\n%s\n%s", p, err, out, b)
		}
	}
	after, _ := os.ReadFile(filepath.Join(home, "skills", "guard-limits", "SKILL.md"))
	if !strings.HasPrefix(string(after), string(frontMatterBlock(before))) {
		t.Fatal("front matter changed")
	}
	lessons, _, _ := strings.Cut(strings.SplitN(string(after), "## Lessons\n", 2)[1], "## Reference")
	if !strings.Contains(lessons, "- Run one test package") || !strings.Contains(lessons, "caps.memory") {
		t.Fatalf("lesson not under ## Lessons:\n%s", after)
	}
	esc, _ := os.ReadFile(filepath.Join(home, "skills", "escape", "SKILL.md"))
	if !strings.Contains(string(esc), "No trailing newline on purpose.\n\n## Lessons\n\n- ") {
		t.Fatalf("escape skill:\n%s", esc)
	}
	r, err = Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 0 {
		t.Fatalf("after apply: %v %v", r.Proposals, err)
	}
	if n, _ := OpenProposals(); n != 0 {
		t.Fatalf("applied proposals still open: %d", n)
	}
}

// TestLearnDuplicates: risky logic (plan K3). A duplicate is found by name (pdf and pdf-tools named "PDF") and by
// description (writer and humanize say the same words); different skills are not flagged.
func TestLearnDuplicates(t *testing.T) {
	home := learnEnv(t)
	r, err := Learn(home, Kit{}, nil, learnT0)
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"humanize", "writer"}, {"pdf", "pdf-tools"}}
	if !slices.Equal(r.Duplicates, want) {
		t.Fatalf("duplicates %v, want %v", r.Duplicates, want)
	}
}

// TestLearnUnused: unused comes from the Kit's measured use (K2), by folder name; nothing when not measured.
func TestLearnUnused(t *testing.T) {
	home := learnEnv(t)
	kit := Kit{Measured: true, Skills: map[string]Use{"pdf": {Calls: 2}, "writer": {Calls: 1}}}
	r, _ := Learn(home, kit, nil, learnT0)
	if want := []string{"escape", "guard-limits", "humanize", "pdf-tools"}; !slices.Equal(r.Unused, want) {
		t.Fatalf("unused %v, want %v", r.Unused, want)
	}
	if r, _ := Learn(home, Kit{}, nil, learnT0); r.Unused != nil {
		t.Fatalf("not measured: %v", r.Unused)
	}
}

func frontMatterBlock(b []byte) []byte {
	i := strings.Index(string(b[4:]), "\n---\n")
	return b[:4+i+5]
}

// tree lists every path under root with its link target or file content, to show nothing in it changed.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		v := fi.Mode().Type().String()
		if l, err := os.Readlink(p); err == nil {
			v += " -> " + l
		} else if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			v += " " + string(b)
		}
		out[p] = v
		return nil
	})
	return out
}

// TestLearnLinkedProposals: risky logic (plan K3, code-check-R2-K3-r1 #1-#3, attacks A1 and A1b). When the
// proposals folder or the home's folder in it is a link, Learn refuses before it creates, writes or removes
// anything, with lessons and without.
func TestLearnLinkedProposals(t *testing.T) {
	for _, c := range []struct {
		name          string
		linkSub, with bool
	}{{"proposals linked, no lessons", false, false}, {"proposals linked, lessons", false, true}, {"home folder linked, no lessons", true, false}, {"home folder linked, lessons", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			home := learnEnv(t)
			learnStops(t)
			dir, _ := ProposalsDir()
			victim := t.TempDir()
			keep := filepath.Join(victim, learnSub(home), "keep.diff")
			link, target := dir, victim
			if c.linkSub {
				link, target = filepath.Join(dir, learnSub(home)), filepath.Dir(keep)
			}
			os.MkdirAll(filepath.Dir(keep), 0o700)
			os.WriteFile(keep, []byte("x"), 0o600)
			os.MkdirAll(filepath.Dir(link), 0o700)
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			var ls []Lesson
			if c.with {
				ls, _ = GuardLessons(learnT0)
			}
			before := tree(t, victim)
			if _, err := Learn(home, Kit{}, ls, learnT0); err == nil {
				t.Fatal("Learn went on through a linked folder")
			}
			if after := tree(t, victim); !maps.Equal(before, after) {
				t.Fatalf("link target changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// TestLearnAppliedLessonStays (code-check-R2-K3-r2 #1, attack N4): once the owner applies the diffs, newer stops of
// the same rule, or rule-less stops that differ only in numbers, propose nothing again.
func TestLearnAppliedLessonStays(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 2 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	for _, p := range r.Proposals {
		if out, err := exec.Command("patch", "-s", "-p1", "-d", home, "-i", p).CombinedOutput(); err != nil {
			t.Fatalf("patch %s: %v\n%s", p, err, out)
		}
	}
	later := learnT0.Add(time.Minute)
	AppendStop("c1", "pid 9", "8.2 GB > 6 GB cap (rule caps.memory)", later)
	AppendStop("c1", "pid 9", "disk writer filled 41 GB\x1b[2J", later) // learnStops' rule-less stop, other numbers
	// The same rule with other example words (r3 #2, attack R1): only the rule-id match keeps it out.
	AppendStop("c1", "pid 9", "cgroup oom-kill of the test runner (rule caps.memory)", later.Add(time.Second))
	later = later.Add(time.Second)
	ls, _ = GuardLessons(later)
	r, err = Learn(home, Kit{}, ls, later)
	if err != nil || len(r.Proposals) != 0 {
		b := []byte{}
		if len(r.Proposals) > 0 {
			b, _ = os.ReadFile(r.Proposals[0])
		}
		t.Fatalf("applied lessons proposed again: %v %v\n%s", r.Proposals, err, b)
	}
}

// TestLearnLongLessonStays (code-check-R2-K3-r3 #1, attack R3): a rule-less lesson longer than the line cap stays
// applied when a newer stop's number has another length, which moves where the line is cut.
func TestLearnLongLessonStays(t *testing.T) {
	home := learnEnv(t)
	long := "disk writer filled %d GB while " + strings.Repeat("copying the build cache again ", 10)
	AppendStop("c1", "pid 1", fmt.Sprintf(long, 4000), learnT0)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 1 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	if out, err := exec.Command("patch", "-s", "-p1", "-d", home, "-i", r.Proposals[0]).CombinedOutput(); err != nil {
		t.Fatalf("patch: %v\n%s", err, out)
	}
	later := learnT0.Add(time.Minute)
	AppendStop("c1", "pid 1", fmt.Sprintf(long, 4), later)
	ls, _ = GuardLessons(later)
	if r, err = Learn(home, Kit{}, ls, later); err != nil || len(r.Proposals) != 0 {
		t.Fatalf("applied long lesson proposed again: %v %v", r.Proposals, err)
	}
}

// TestLearnLinkedHome (code-check-R2-K3-r2 #2, attack N1): one home reached through a link is one proposals folder.
func TestLearnLinkedHome(t *testing.T) {
	home := learnEnv(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	if learnSub(link) != learnSub(home) {
		t.Fatalf("%s vs %s", learnSub(link), learnSub(home))
	}
}

// TestLearnTwoHomes (#4, attack A4): two homes with the same folder name get their own proposals folders, so one
// home's pass never removes or overwrites the other's diffs, and each diff names its home.
func TestLearnTwoHomes(t *testing.T) {
	learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	var homes []string
	for _, n := range []string{"work", "personal"} {
		h := filepath.Join(t.TempDir(), n, ".claude")
		if err := os.CopyFS(h, os.DirFS("testdata/learn/home")); err != nil {
			t.Fatal(err)
		}
		homes = append(homes, h)
	}
	if learnSub(homes[0]) == learnSub(homes[1]) {
		t.Fatalf("one folder for two homes: %s", learnSub(homes[0]))
	}
	a, err := Learn(homes[0], Kit{}, ls, learnT0)
	if err != nil || len(a.Proposals) != 2 {
		t.Fatalf("%v %v", a.Proposals, err)
	}
	if _, err := Learn(homes[1], Kit{}, nil, learnT0); err != nil {
		t.Fatal(err)
	}
	for _, p := range a.Proposals {
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), shellQuote(homes[0])) {
			t.Fatalf("home A's %s after home B's pass: %v\n%s", p, err, b)
		}
	}
}

// TestLearnSkipsCutSkill (#5 and #7, attack A3): a SKILL.md the reader cut at its 1 MiB cap, and one whose diff
// would pass learnMaxProposal, get no diff and are named in Skipped.
func TestLearnSkipsCutSkill(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	big := filepath.Join(home, "skills", "guard-limits", "SKILL.md")
	b, _ := os.ReadFile(big)
	os.WriteFile(big, append(bytes.Clone(b), strings.Repeat("filler line\n", 120_000)...), 0o600)
	long := filepath.Join(home, "skills", "escape", "SKILL.md")
	b, _ = os.ReadFile(long)
	os.WriteFile(long, append(bytes.Clone(b), strings.Repeat("x", learnMaxProposal)...), 0o600)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Proposals) != 0 || !slices.Equal(r.Skipped, []string{"escape", "guard-limits"}) {
		t.Fatalf("proposals %v, skipped %v", r.Proposals, r.Skipped)
	}
}

// TestLearnColonFolder (#6, attack A2b): a skill folder with ":" (a plugin-style name) is skipped and the pass goes on.
func TestLearnColonFolder(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	d := filepath.Join(home, "skills", "plug:guard-caps")
	os.MkdirAll(d, 0o700)
	os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: plug:guard-caps\ndescription: Use when Guard memory caps stop work\n---\n\n# x\n"), 0o600)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 2 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
}

// learnJSON reads one of the proposals folder's state files of home; nil when it does not exist.
func learnJSON(t *testing.T, home, name string, v any) {
	t.Helper()
	dir, _ := ProposalsDir()
	b, err := os.ReadFile(filepath.Join(dir, learnSub(home), name))
	if os.IsNotExist(err) {
		return
	}
	if err != nil || json.Unmarshal(b, v) != nil {
		t.Fatalf("%s: %v\n%s", name, err, b)
	}
}

// TestLearnRejectedStaysGone (plan-r2x X.K): a diff the owner deletes is not proposed again, on any later pass
// (no expiry, owner Q6); rejected.json names its mark; a new lesson for the same skill still proposes.
func TestLearnRejectedStaysGone(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 2 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	gl := r.Proposals[1]
	if err := os.Remove(gl); err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{learnT0.Add(time.Minute), learnT0.Add(400 * 24 * time.Hour)} {
		if r, err = Learn(home, Kit{}, ls, now); err != nil || !slices.Equal(r.Proposals, []string{filepath.Join(filepath.Dir(gl), "escape.diff")}) {
			t.Fatalf("%s: %v %v", now, r.Proposals, err)
		}
	}
	var rej map[string]map[string]string
	learnJSON(t, home, "rejected.json", &rej)
	if len(rej) != 1 || len(rej["guard-limits"]) != 1 || rej["guard-limits"]["Guard stops work that breaks rule caps.memory ("] != "2026-12-13" {
		t.Fatalf("rejected.json: %v", rej)
	}
	AppendStop("c1", "pid 9", "swap full (rule caps.memory.swap)", learnT0.Add(time.Hour))
	ls, _ = GuardLessons(learnT0.Add(time.Hour))
	r, err = Learn(home, Kit{}, ls, learnT0.Add(time.Hour))
	if err != nil || !slices.Contains(r.Proposals, gl) {
		t.Fatalf("new lesson: %v %v", r.Proposals, err)
	}
	b, _ := os.ReadFile(gl)
	if !strings.Contains(string(b), "caps.memory.swap") || strings.Contains(string(b), "rule caps.memory (") {
		t.Fatalf("diff after rejection:\n%s", b)
	}
}

// TestLearnAppliedNotRejected (review focus 3): a diff the owner applied and then deleted is not a rejection.
func TestLearnAppliedNotRejected(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 2 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	for _, p := range r.Proposals {
		if out, err := exec.Command("patch", "-s", "-p1", "-d", home, "-i", p).CombinedOutput(); err != nil {
			t.Fatalf("patch %s: %v\n%s", p, err, out)
		}
		os.Remove(p)
	}
	if _, err := Learn(home, Kit{}, ls, learnT0); err != nil {
		t.Fatal(err)
	}
	var rej map[string]map[string]string
	learnJSON(t, home, "rejected.json", &rej)
	if len(rej) != 0 {
		t.Fatalf("applied lessons counted as rejected: %v", rej)
	}
}

// TestLearnObsoleteRemovalNotRejected: a diff the pass itself removes (its lessons aged out) is not a rejection.
func TestLearnObsoleteRemovalNotRejected(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	if r, err := Learn(home, Kit{}, ls, learnT0); err != nil || len(r.Proposals) != 2 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	if r, err := Learn(home, Kit{}, nil, learnT0); err != nil || len(r.Proposals) != 0 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	if r, err := Learn(home, Kit{}, ls, learnT0); err != nil || len(r.Proposals) != 2 {
		t.Fatalf("lessons back: %v %v", r.Proposals, err)
	}
	var rej map[string]map[string]string
	learnJSON(t, home, "rejected.json", &rej)
	if len(rej) != 0 {
		t.Fatalf("own removals counted as rejected: %v", rej)
	}
}

// TestLearnRejectedUnreadable (X.K 4.4): a state file that does not parse, cannot be read or is a link stops the
// pass with an error before any diff is written; it is never taken as empty.
func TestLearnRejectedUnreadable(t *testing.T) {
	for _, c := range []struct{ name, file, body string }{
		{"offered garbage", "offered.json", "{"},
		{"rejected garbage", "rejected.json", `{"guard-limits": 1}`},
		{"rejected unreadable", "rejected.json", "-"},
		{"offered link", "offered.json", "link"},
		{"offered bad skill name", "offered.json", `{"../x": ["a"]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := learnEnv(t)
			learnStops(t)
			dir, _ := ProposalsDir()
			sub := filepath.Join(dir, learnSub(home))
			os.MkdirAll(sub, 0o700)
			p := filepath.Join(sub, c.file)
			switch c.body {
			case "link":
				target := filepath.Join(t.TempDir(), "o.json")
				os.WriteFile(target, []byte("{}"), 0o600)
				os.Symlink(target, p)
			case "-":
				os.WriteFile(p, []byte("{}"), 0o000)
				if f, err := os.Open(p); err == nil { // root reads it anyway
					f.Close()
					t.Skip("file mode not enforced")
				}
			default:
				os.WriteFile(p, []byte(c.body), 0o600)
			}
			ls, _ := GuardLessons(learnT0)
			if _, err := Learn(home, Kit{}, ls, learnT0); err == nil {
				t.Fatal("Learn went on with a broken " + c.file)
			}
			if n, _ := OpenProposals(); n != 0 {
				t.Fatalf("%d diffs written", n)
			}
		})
	}
}

// TestLearnStateCrash (code-check-R2X-FHK-r1 #2): a write of offered.json that dies half way leaves the old file
// whole, so the next pass runs; a leftover half-written temp file does not stop it either.
func TestLearnStateCrash(t *testing.T) {
	home := learnEnv(t)
	learnStops(t)
	ls, _ := GuardLessons(learnT0)
	if _, err := Learn(home, Kit{}, ls, learnT0); err != nil {
		t.Fatal(err)
	}
	var before map[string][]string
	learnJSON(t, home, "offered.json", &before)
	old := learnOpen
	t.Cleanup(func() { learnOpen = old })
	learnOpen = func(p string, flag int, perm os.FileMode) (*os.File, error) {
		if strings.HasPrefix(filepath.Base(p), "offered.json") {
			f, err := old(p, flag, perm)
			if err == nil {
				f.WriteString(`{"esc`) // the crash: half the bytes, then the write fails
				f.Close()
			}
			return f, err // WriteString on the closed file fails
		}
		return old(p, flag, perm)
	}
	if _, err := Learn(home, Kit{}, nil, learnT0); err == nil {
		t.Fatal("failed state write not reported")
	}
	learnOpen = old
	var after map[string][]string
	learnJSON(t, home, "offered.json", &after)
	if !maps.EqualFunc(before, after, slices.Equal) {
		t.Fatalf("offered.json changed by a failed write: %v -> %v", before, after)
	}
	if _, err := Learn(home, Kit{}, ls, learnT0); err != nil {
		t.Fatalf("pass after a crash: %v", err)
	}
}

// TestLearnProposalCap (#7, attack A5): 2,000 stops give at most learnMaxLessons new lines to one skill, the newest,
// and a diff within learnMaxProposal; rule-less stops that differ only in numbers are one lesson.
func TestLearnProposalCap(t *testing.T) {
	home := learnEnv(t)
	for i := range 2000 {
		why := fmt.Sprintf("disk writer filled %d GB", i)
		if i%2 == 1 {
			why = fmt.Sprintf("disk writer burst (rule disk.writer.r%03d)", i)
		}
		if err := AppendStop("c1", "pid 1", why, learnT0.Add(time.Duration(i-2000)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	ls, _ := GuardLessons(learnT0)
	if n := len(slices.DeleteFunc(slices.Clone(ls), func(l Lesson) bool { return strings.Contains(l.Text, "rule") })); n != 1 {
		t.Fatalf("rule-less stops differing in numbers: %d lessons", n)
	}
	r, err := Learn(home, Kit{}, ls, learnT0)
	if err != nil || len(r.Proposals) != 1 {
		t.Fatalf("%v %v", r.Proposals, err)
	}
	b, _ := os.ReadFile(r.Proposals[0])
	if len(b) > learnMaxProposal || strings.Count(string(b), "\n+- ") != learnMaxLessons || !strings.Contains(string(b), "r1999") {
		t.Fatalf("%d bytes, %d lessons, newest kept %v", len(b), strings.Count(string(b), "\n+- "), strings.Contains(string(b), "r1999"))
	}
}
