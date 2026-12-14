package control

// K3 skill learning (plan R2.K3): lessons, such as Guard stops, become diffs to the account home's existing skills,
// written only into tec-h's proposals folder; the owner applies them (`patch -p1 -d <home> -i <file>`, in each file's header). Learn never adds
// a skill and never writes under the home. It also flags unused skills (K2's measured use) and duplicates.

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// Lesson is one line to add to a skill's ## Lessons section. Keys are the words that pick the skill (two must be in
// its name or description); Seen and Last are the evidence shown in the proposal. Mark is the stable start of Text
// (the part a newer example does not change): a skill holding a line that starts with it, numbers aside, already
// has the lesson. "" means all of Text.
type Lesson struct {
	Text string
	Mark string
	Keys []string
	Seen int
	Last time.Time
}

// LearnReport is one Learn pass over a home: the diffs written, lessons no skill matched (never turned into a new
// skill), skills unused for 30 days, pairs of duplicate skills, and skills given no diff because their SKILL.md
// passes the reader's 1 MiB cap or their diff would pass learnMaxProposal (folder names, sorted).
type LearnReport struct {
	Proposals  []string
	Unmatched  []Lesson
	Unused     []string
	Duplicates [][2]string
	Skipped    []string
}

const (
	learnMaxLessons  = 10       // new lines one proposal adds to a skill, the newest
	learnMaxProposal = 64 << 10 // bytes of one proposal file
)

// learnOpen and learnRemove are Learn's only writes; tests replace them to record the paths.
var (
	learnOpen   = os.OpenFile
	learnRemove = os.Remove
)

var (
	ruleRe     = regexp.MustCompile(`\(rule ([^)]+)\)\s*$`)
	digitsRe   = regexp.MustCompile(`[0-9]+`)
	notNameRe  = regexp.MustCompile(`[^A-Za-z0-9._-]`)
	lessonsRe  = regexp.MustCompile(`^##\s+Lessons\s*$`)
	headingRe  = regexp.MustCompile(`^#{1,2}\s`)
	learnLimit = 200 // runes of a lesson line
)

// ProposalsDir is tec-h's proposals folder: <state>/proposals, protected from agents like the rest of the state.
func ProposalsDir() (string, error) { return inDir(paths.State(), "proposals") }

// OpenProposals is the Kit's open-proposal count: diffs in the proposals folder not yet applied or deleted.
func OpenProposals() (int, error) {
	dir, err := ProposalsDir()
	if err != nil {
		return 0, err
	}
	m, err := filepath.Glob(filepath.Join(dir, "*", "*.diff"))
	return len(m), err
}

// GuardLessons turns the Guard stops of the last 30 days (guard-stops.jsonl, all chats) into lessons, one per rule
// (stops without a rule are one lesson per text with the numbers left out).
func GuardLessons(now time.Time) ([]Lesson, error) {
	p, err := stopsPath()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Lesson
	at := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var s Stop
		if json.Unmarshal(sc.Bytes(), &s) != nil || now.Sub(s.At) > useWindow {
			continue
		}
		_, why, _ := strings.Cut(Printable(s.Text), ": ")
		why = strings.TrimSpace(why)
		key, text, keys, mark := digitsRe.ReplaceAllString(why, "#"), "Guard stopped work: "+why+". Plan the work so it does not happen again.", words(why, 4), ""
		if m := ruleRe.FindStringSubmatch(why); m != nil {
			key, mark = m[1], cut("Guard stops work that breaks rule "+m[1]+" (", learnLimit)
			text = "Guard stops work that breaks rule " + m[1] + " (for example " + strings.TrimSpace(why[:len(why)-len(m[0])]) + "); plan the work to stay inside it."
			keys = words(m[1], 3)
		}
		i, ok := at[key]
		if !ok {
			i, at[key] = len(out), len(out)
			out = append(out, Lesson{Text: cut(text, learnLimit), Mark: mark, Keys: append([]string{"guard"}, keys...)})
		}
		out[i].Seen++
		if !s.At.Before(out[i].Last) { // the newest stop is the example
			out[i].Text, out[i].Last = cut(text, learnLimit), s.At
		}
	}
	return out, sc.Err()
}

type skillDoc struct {
	dir, name, desc string
	body            []byte
	cut             bool // the reader stopped at its cap: a diff of body would not apply
}

// Learn writes one diff per skill that has lessons to add into <proposals>/<learnSub(home)>/<skill>.diff and removes
// that home's older diffs it no longer needs. kit is K2's ReadKit of the same home (unused needs Measured). It
// checks both folders first and touches nothing when either is a link.
// offered.json holds the marks of each diff written; when the owner deletes a diff without applying it, its marks
// go into rejected.json and are never proposed again for that skill, until the owner deletes rejected.json.
func Learn(home string, kit Kit, lessons []Lesson, now time.Time) (LearnReport, error) {
	var r LearnReport
	dir, err := ProposalsDir()
	if err != nil {
		return r, err
	}
	folder, err := proposalFolder(dir, learnSub(home))
	if err != nil {
		return r, err
	}
	var offered map[string][]string
	var rejected map[string]map[string]string
	if err := readLearnState(folder, "offered.json", &offered); err != nil {
		return r, err
	}
	if err := readLearnState(folder, "rejected.json", &rejected); err != nil {
		return r, err
	}
	if rejected == nil {
		rejected = map[string]map[string]string{}
	}
	skills := readSkills(home)
	for s, marks := range offered {
		if notNameRe.MatchString(s) {
			return r, fmt.Errorf("offered.json names %q, not a plain name", s)
		}
		if _, err := os.Lstat(filepath.Join(folder, s+".diff")); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		body := ""
		if i := slices.IndexFunc(skills, func(d skillDoc) bool { return d.dir == s }); i >= 0 {
			body = string(skills[i].body)
		}
		for _, m := range marks {
			if holds(body, m) { // the owner applied it, then deleted the diff
				continue
			}
			if rejected[s] == nil {
				rejected[s] = map[string]string{}
			}
			if _, ok := rejected[s][m]; !ok {
				rejected[s][m] = now.UTC().Format("2006-01-02")
			}
		}
	}
	if err := writeLearnState(folder, "rejected.json", rejected); err != nil {
		return r, err
	}
	var loads Loads
	for _, s := range skills {
		loads.Skills = append(loads.Skills, LoadedSkill{Name: s.dir})
	}
	for _, it := range kit.Items(loads) {
		if it.Kind == "skill" && it.Listed && it.Unused {
			r.Unused = append(r.Unused, it.Name)
		}
	}
	for i, a := range skills {
		for _, b := range skills[i+1:] {
			if norm(a.name) == norm(b.name) || jaccard(words(a.desc, 3), words(b.desc, 3)) >= 0.8 {
				r.Duplicates = append(r.Duplicates, [2]string{a.dir, b.dir})
			}
		}
	}
	add := map[string][]Lesson{}
	for _, l := range lessons {
		best, score := "", 1
		for _, s := range skills {
			w := words(s.name+" "+s.dir+" "+s.desc, 3)
			n := 0
			for _, k := range l.Keys {
				if slices.Contains(w, k) {
					n++
				}
			}
			if n > score {
				best, score = s.dir, n
			}
		}
		if best == "" {
			r.Unmatched = append(r.Unmatched, l)
		} else {
			add[best] = append(add[best], l)
		}
	}
	keep := map[string]bool{}
	next := map[string][]string{} // offered.json after this pass: only the diffs it leaves, so its own removals are no rejections
	for _, s := range skills {
		if s.cut {
			r.Skipped = append(r.Skipped, s.dir)
			continue
		}
		ls := add[s.dir]
		slices.SortStableFunc(ls, func(a, b Lesson) int { return b.Last.Compare(a.Last) })
		p := filepath.Join(folder, s.dir+".diff")
		diff, marks := skillDiff(s, ls, rejected[s.dir], home, p, now)
		if diff == "" {
			continue
		}
		if len(diff) > learnMaxProposal {
			r.Skipped = append(r.Skipped, s.dir)
			continue
		}
		if err := writeProposal(folder, s.dir+".diff", diff); err != nil {
			return r, err
		}
		keep[p] = true
		next[s.dir] = marks
		r.Proposals = append(r.Proposals, p)
	}
	if err := writeLearnState(folder, "offered.json", next); err != nil { // before the removals below
		return r, err
	}
	old, _ := filepath.Glob(filepath.Join(folder, "*.diff"))
	for _, p := range old {
		if !keep[p] {
			if err := learnRemove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return r, err
			}
		}
	}
	return r, nil
}

// readSkills reads every skill of the home through K2's allowlisted reader, sorted by folder; a folder whose name
// is not a plain name, or whose SKILL.md has no front matter, is skipped.
func readSkills(home string) []skillDoc {
	f, err := AllowOpen(home, "skills")
	if err != nil {
		return nil
	}
	ents, _ := f.ReadDir(-1)
	f.Close()
	var out []skillDoc
	for _, e := range ents {
		if _, ok := cleanName(e.Name()); !ok || notNameRe.MatchString(e.Name()) { // ":" (plugin-style) makes no file name
			continue
		}
		b, err := ReadAllowed(home, "skills/"+e.Name()+"/SKILL.md")
		fm := frontMatter(b)
		if err != nil || fm == nil {
			continue
		}
		s := skillDoc{dir: e.Name(), name: e.Name(), body: b, cut: len(b) >= 1<<20}
		var key string
		for _, line := range strings.Split(string(fm), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, " ") {
				key, v = k, strings.Trim(strings.TrimSpace(v), `"'>|`)
				switch key {
				case "name":
					if v != "" {
						s.name = v
					}
				case "description":
					s.desc = v
				}
			} else if key == "description" { // a folded or literal description continues on indented lines
				s.desc += " " + strings.TrimSpace(line)
			}
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b skillDoc) int { return strings.Compare(a.dir, b.dir) })
	return out
}

// skillDiff is a unified diff (paths relative to the home) adding the lessons the skill does not already hold at
// the end of its ## Lessons section, or a new section at the end. The front matter is never touched
// (writing-skills: the description says only when to use the skill). "" when there is nothing to add.
// lessons come newest first; at most learnMaxLessons are added, none whose mark is in rejected. The header names the
// home and file it is for. It also returns the marks of the lessons added.
func skillDiff(s skillDoc, lessons []Lesson, rejected map[string]string, home, file string, now time.Time) (string, []string) {
	text := string(s.body)
	held, heldNum := text, digitsRe.ReplaceAllString(text, "#")
	var add, why, marks []string
	for _, l := range lessons {
		// A rule's Mark is exact (rule ids differ by numbers); a lesson without one matches with numbers aside.
		in, key := &held, l.Mark
		if l.Mark == "" {
			// Half the line cap: a number of another length moves where Text was cut, never this far in.
			in, key = &heldNum, cut(digitsRe.ReplaceAllString(l.Text, "#"), learnLimit/2)
		}
		if _, no := rejected[key]; !no && len(add) < learnMaxLessons && !strings.Contains(*in, "\n- "+key) {
			*in += "\n- " + key // one line per lesson in this diff too
			marks = append(marks, key)
			add = append(add, "- "+l.Text)
			why = append(why, fmt.Sprintf("#   %s (seen %d times in 30 days, last %s)", l.Text, l.Seen, l.Last.UTC().Format("2006-01-02")))
		}
	}
	if len(add) == 0 {
		return "", nil
	}
	noEOL := !strings.HasSuffix(text, "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	at := slices.IndexFunc(lines, func(l string) bool { return lessonsRe.MatchString(l) })
	if at < 0 {
		at = len(lines)
		add = append([]string{"", "## Lessons", ""}, add...)
	} else {
		end := at + 1
		for end < len(lines) && !headingRe.MatchString(lines[end]) {
			end++
		}
		for end > at+1 && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		at = end
	}
	before, after := lines[max(0, at-3):at], lines[at:min(len(lines), at+3)]
	var h []string
	ctx := func(ls []string) {
		for _, l := range ls {
			h = append(h, " "+l)
		}
	}
	oldN, newN := len(before)+len(after), len(before)+len(after)+len(add)
	if noEOL && at == len(lines) { // the last line gains its newline
		ctx(before[:len(before)-1])
		h = append(h, "-"+before[len(before)-1], `\ No newline at end of file`, "+"+before[len(before)-1])
	} else {
		ctx(before)
	}
	for _, l := range add {
		h = append(h, "+"+l)
	}
	ctx(after)
	if noEOL && len(after) > 0 && at+len(after) == len(lines) {
		h = append(h, `\ No newline at end of file`)
	}
	rel := "skills/" + s.dir + "/SKILL.md"
	start := at - len(before) + 1
	return strings.Join(append([]string{
		"# tec-h skill-learning proposal (" + now.UTC().Format("2006-01-02") + ") for the account home " + Printable(home) + ". Nothing is applied until the owner runs:",
		"#   patch -p1 -d " + Printable(shellQuote(home)) + " -i " + Printable(shellQuote(file)),
		"# Lessons:",
	}, why...), "\n") + "\n" + fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n", rel, rel, start, oldN, start, newN) + strings.Join(h, "\n") + "\n", marks
}

// holds reports whether a SKILL.md has a lesson line starting with mark, as skillDiff checks it: a rule's mark as
// written, a rule-less one (its numbers already "#") with the body's numbers aside.
func holds(body, mark string) bool {
	return strings.Contains(body, "\n- "+mark) || strings.Contains(digitsRe.ReplaceAllString(body, "#"), "\n- "+mark)
}

// readLearnState reads the JSON file folder/name into v without following a link. A missing file leaves v as it is;
// any other failure is an error, never an empty state, which would bring every rejected proposal back.
func readLearnState(folder, name string, v any) error {
	f, err := os.OpenFile(filepath.Join(folder, name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.NewDecoder(f).Decode(v)
		f.Close()
	}
	if err != nil {
		return fmt.Errorf("proposals state %s: %w", name, err)
	}
	return nil
}

func writeLearnState(folder, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// Written beside it, then renamed: a crash mid-write must not leave a broken state file that stops every pass.
	if err := writeProposal(folder, name+".tmp", string(b)+"\n"); err != nil {
		return err
	}
	return os.Rename(filepath.Join(folder, name+".tmp"), filepath.Join(folder, name))
}

// learnSub is the home's folder under proposals: its folder name plus a short hash of its absolute path, so two
// homes never share one (two `.claude` folders in different places).
func learnSub(home string) string {
	abs, err := filepath.EvalSymlinks(home) // one home spelled two ways (a link, /var vs /private/var) is one folder
	if err == nil {
		abs, err = filepath.Abs(abs)
	}
	if err != nil {
		abs, _ = filepath.Abs(home)
	}
	sum := sha256.Sum256([]byte(abs))
	base := strings.TrimLeft(notNameRe.ReplaceAllString(filepath.Base(abs), "_"), "._-")
	if base == "" {
		base = "home"
	}
	return base + "-" + hex.EncodeToString(sum[:4])
}

// proposalFolder makes dir/sub one level at a time (never MkdirAll inside dir) and returns it only when dir and
// dir/sub are both plain folders, not links; nothing is created under a link's target.
func proposalFolder(dir, sub string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, sub)
	for _, d := range []string{dir, p} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		if fi, err := os.Lstat(d); err != nil || !fi.IsDir() {
			return "", fmt.Errorf("proposals folder %s is not a plain folder", d)
		}
	}
	return p, nil
}

// writeProposal writes folder/name, name a plain file name, opened without following a link.
func writeProposal(folder, name, text string) error {
	if notNameRe.MatchString(name) {
		return fmt.Errorf("proposal name %q is not a plain name", name)
	}
	f, err := learnOpen(filepath.Join(folder, name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

// words is the lower-case words of s with at least n letters or digits.
func words(s string, n int) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) >= n && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func jaccard(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	both := 0
	for _, w := range a {
		if slices.Contains(b, w) {
			both++
		}
	}
	return float64(both) / float64(len(a)+len(b)-both)
}

func norm(s string) string { return strings.Join(words(s, 1), "") }

func cut(s string, n int) string {
	r := []rune(s)
	return string(r[:min(len(r), n)])
}
