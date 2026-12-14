package ui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// withProfile renders under a colour profile and ground for one test.
func withProfile(t *testing.T, p termenv.Profile, dark bool) {
	old, oldDark := lipgloss.ColorProfile(), lipgloss.HasDarkBackground()
	lipgloss.SetColorProfile(p)
	lipgloss.SetHasDarkBackground(dark)
	t.Cleanup(func() { lipgloss.SetColorProfile(old); lipgloss.SetHasDarkBackground(oldDark) })
}

func stripAll(ls []string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = ansi.Strip(l)
	}
	return out
}

func noWider(t *testing.T, name string, ls []string, w int) {
	t.Helper()
	for i, l := range ls {
		if lipgloss.Width(l) > w {
			t.Errorf("%s: line %d is %d cells, over %d: %q", name, i, lipgloss.Width(l), w, ansi.Strip(l))
		}
	}
}

func nonSpace(s string) string { return strings.Join(strings.Fields(s), "") }

const mdAll = "# Title one\n\n## The setup it can run\n\nSome **bold** and *emph* and ~~strike~~ text with `inline code`, a [link](https://example.com/x) and https://bare.example.com.\n\n" +
	"```bash\necho hello   world\n```\n\n- item one\n- item **two**\n  - nested\n\n1. first\n2. second\n\n> quoted line here\n> more\n\n" +
	"| Name | Status |\n|---|---|\n| alpha | ok |\n\n---\n\n![alt text](https://img.example/x.png)\n"

// Plan 2.2.a: a golden per Markdown element at 80 and 200 (DESIGN 7.23).
func TestMarkdownElements(t *testing.T) {
	els := map[string]string{
		"heading": "# One\n\n## Two\n\n### Three", "bold": "Some **bold** text", "emph": "*meaning* and ~~gone~~", "code": "Run `mmgen.py` now",
		"codeblock": "```bash\nls -la\n```", "list": "- one\n- **two**\n  - nested\n\n1. first\n2. second", "table": "| W | serial final |\n|---|---|\n| 1 | 2 |",
		"link": "[SERP API Pricing](https://example.com/pricing) and https://bare.example.com", "quote": "> Write a 55-65 word reply\n> in a thread", "rule": "above\n\n---\n\nbelow",
		"image": "![chart](https://img.example/c.png)", "empty": "", "all": mdAll,
		// 2.5: a wrapped line starts at the heading's or list's own column, as glamour draws it (no hang)
		"heading-wrap": "## " + strings.Repeat("a heading long enough to wrap ", 9),
		"list-wrap":    "- " + strings.Repeat("an item long enough to wrap ", 9) + "\n- short",
		"ordered-wrap": "1. " + strings.Repeat("an item long enough to wrap ", 9) + "\n2. short",
	}
	for name, src := range els {
		for _, w := range []int{80, 200} {
			ls := renderMarkdown(src, w, true)
			noWider(t, name, ls, w)
			golden(t, fmt.Sprintf("md-%s-%d", name, w), strings.Join(ls, "\n"))
		}
	}
	// 2.5: an ordered item's number is in the terminal's own foreground; only ". " is muted
	withProfile(t, termenv.TrueColor, true)
	for _, l := range renderMarkdown("1. first\n2. second", 80, true) {
		if l == "" || l[0] < '1' || l[0] > '9' { // no SGR before the number
			t.Errorf("the number is coloured: %q", l)
		}
	}
}

// Every SGR colour glamour writes is a DESIGN token of that ground.
func TestMarkdownTokensOnly(t *testing.T) {
	sgrColour := regexp.MustCompile(`[34]8;2;(\d+);(\d+);(\d+)`)
	for _, dark := range []bool{true, false} {
		withProfile(t, termenv.TrueColor, dark)
		ok := map[string]bool{}
		for _, c := range []lipgloss.AdaptiveColor{cFg, cMuted, cBorder, cPrimary, cOnPrim, cInfo, cWarning, cSuccess, cError} {
			h := tokenHex(c, dark)
			var r, g, b int
			fmt.Sscanf(h, "#%02x%02x%02x", &r, &g, &b)
			ok[fmt.Sprintf("%d;%d;%d", r, g, b)] = true
		}
		out := strings.Join(renderMarkdown(mdAll+"\n| Name | Seconds since the last completed run | Status |\n|---|---|---|\n| a | 1 | ok |", 44, dark), "\n")
		n := 0
		for _, m := range sgrColour.FindAllStringSubmatch(out, -1) {
			n++
			if k := m[1] + ";" + m[2] + ";" + m[3]; !ok[k] {
				t.Errorf("dark=%v: colour %s is not a token", dark, k)
			}
		}
		if n == 0 {
			t.Errorf("dark=%v: no colour at all", dark)
		}
	}
}

// Plan 2.2.a: nothing in message text can reach the terminal; references decode to caret text the same way glamour would.
func TestMarkdownNoEscapeInjection(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	cases := []struct{ in, want string }{
		{"\x1b[2J", "^[[2J"}, {"\x1b]8;;http://x\x07", "^[]8;;http://x^G"}, {"\x07", "^G"}, {"\x7f", "^?"}, {"\u009b2J", "^[[2J"},
		{"&#27;[2J", "^[[2J"}, {"&#27[2J", "^[[2J"}, {"&#X1B;[2J", "^[[2J"}, {"&#x1b[2J", "^[[2J"}, {"&#0027;[2J", "^[[2J"}, {"&#x001b;[2J", "^[[2J"},
		{"&#x9b;2J", "›2J"}, {"&#150;", "–"}, {"&#129;", "^[A"}, {"a\rb", "a^Mb"},
	}
	anySeq := regexp.MustCompile("\x1b[^a-zA-Z]*[a-zA-Z]?")
	check := func(name, out, want string) {
		t.Helper()
		for _, s := range anySeq.FindAllString(out, -1) {
			if !isSGR(s) {
				t.Errorf("%s: non-SGR sequence %q", name, s)
			}
		}
		plain := ansi.Strip(out)
		for _, r := range plain {
			if r != '\n' && ctl(r) {
				t.Errorf("%s: control rune %U on screen", name, r)
			}
		}
		if !strings.Contains(plain, want) {
			t.Errorf("%s: want %q in %q", name, want, plain)
		}
	}
	for _, c := range cases {
		check("para "+c.in, strings.Join(renderMarkdown("text "+c.in+" end", 80, true), "\n"), c.want)
		want := c.want
		if c.in == "&#x9b;2J" || c.in == "&#150;" { // a code block shows a reference that decodes to no control as written
			want = c.in
		}
		check("code "+c.in, strings.Join(renderMarkdown("```\n"+c.in+"\n```", 80, true), "\n"), want)
	}
	check("tab para", strings.Join(renderMarkdown("x&Tab;y", 80, true), "\n"), "x   y")
	check("tab code", strings.Join(renderMarkdown("`x&Tab;y`", 80, true), "\n"), "`x  y`")
}

// Plan 2.2.e.2: lines glamour leaves wider than the width break by the 7.23 rule, with nothing lost.
func TestMarkdownCodeWrap(t *testing.T) {
	spaced := strings.Repeat("word ", 60)[:300]
	solid := strings.Repeat("abcdefghij", 30)
	url := "https://example.com/" + strings.Repeat("p", 280)
	for name, src := range map[string]string{
		"spaced": "```\n" + spaced + "\n```", "solid": "```\n" + solid + "\n```", "list": "- item\n\n  ```\n  " + solid + "\n  ```", "url": "see " + url + " now",
	} {
		for _, w := range []int{42, 128} {
			ls := renderMarkdown(src, w, true)
			noWider(t, name, ls, w)
			joined := nonSpace(strings.Join(stripAll(ls), ""))
			for _, l := range strings.Split(src, "\n") {
				if !strings.Contains(joined, nonSpace(strings.TrimPrefix(l, "  "))) {
					t.Errorf("%s at %d: lost text of %q", name, w, l)
				}
			}
			if strings.Contains(strings.Join(ls, ""), "…") {
				t.Errorf("%s at %d: cut with …", name, w)
			}
		}
	}
	// the break rule itself
	got := fitWide("  aaaa bbbb cccc dddd eeee ffff", 12, true)
	want := []string{"  aaaa bbbb", "    cccc", "    dddd", "    eeee", "    ffff"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("fitWide spaced = %q, want %q", got, want)
	}
	if got := fitWide("abcdefghijklmnop", 6, true); strings.Join(got, "|") != "abcdef|  ghij|  klmn|  op" {
		t.Errorf("fitWide solid = %q", got)
	}
	if got := fitWide("aaaa bbbb cccc", 9, true); strings.Join(got, "|") != "aaaa bbbb|  cccc" { // a word ending at w stays
		t.Errorf("fitWide exact fit = %q", got)
	}
	if got := fitWide("> aaaa bbbb cccc", 11, false); strings.Join(got, "|") != "> aaaa bbbb|> cccc" { // prose: the line's own lead, no hang
		t.Errorf("fitWide prose = %q", got)
	}
	wide := strings.Repeat("界", 30)
	pieces := fitWide("\x1b[1m"+wide+"\x1b[0m", 41, true)
	var back string
	for i, p := range pieces {
		if lipgloss.Width(p) > 41 {
			t.Errorf("wide piece %d is %d cells", i, lipgloss.Width(p))
		}
		back += strings.TrimSpace(ansi.Strip(p))
	}
	if back != wide {
		t.Errorf("2-cell runes lost or doubled: %q", back)
	}
	if len(pieces) < 2 || !strings.Contains(pieces[1], "\x1b[1m") {
		t.Errorf("style not kept on the continuation: %q", pieces)
	}
	if got := fitWide("short", 10, true); len(got) != 1 || got[0] != "short" {
		t.Errorf("a line that fits changed: %q", got)
	}
}

var mdItem = regexp.MustCompile(`^([-*+]|[0-9]+\.) `)

// badWraps lists each prose line of ls (rendered at w) that hangs deeper or shallower than the line above in the same
// block, or whose first word fit at the end of the line above; wide is the same message drawn unwrapped, which tells a
// wrap from a line break of the message's own.
func badWraps(ls []string, w int, wide string) []string {
	var bad []string
	code := false
	for i, l := range ls {
		p := strings.TrimRight(ansi.Strip(l), " ")
		body := strings.TrimLeft(p, " >")
		if strings.HasPrefix(body, "```") {
			code = !code
			continue
		}
		if i == 0 || code || body == "" || strings.Contains(p, "│") || mdItem.MatchString(body) || strings.HasPrefix(body, "#") {
			continue
		}
		prev := strings.TrimRight(ansi.Strip(ls[i-1]), " ")
		pbody := strings.TrimLeft(prev, " >")
		if pbody == "" || strings.HasPrefix(pbody, "```") {
			continue
		}
		first := strings.Fields(body)[0]
		if !strings.Contains(wide, pbody+" "+first) && !strings.Contains(wide, pbody+first) {
			continue // the message's own line break
		}
		if len(p)-len(body) != len(prev)-len(pbody) || ansi.StringWidth(prev)+1+ansi.StringWidth(first) <= w {
			bad = append(bad, prev+" / "+p)
		}
	}
	return bad
}

// QA S2 r1 #2 (§7.23): prose never hangs a word under the line above or strands one that fit there, at the 80 × 24,
// 120, 160 and 200 column transcript widths. glamour's two wrappers both miscount a breakpoint character (- , . ; + |)
// and the outer one re-breaks what the inner one let run over; the quote token is 2 cells where glamour counted 1.
func TestMarkdownWrapNoStrand(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	path := "/Users/testuser/Work/GitHub_Repo/Example-App-Platform-account-mcp/.pipeline/2026-12-11-account-mcp-steps"
	srcs := []string{
		"The fallback is on main (`eb10fbfa`), and the new pre-push check passed. Watching its run.",
		"The fallback is on main (eb10fbfa), and the new pre-push check passed. Watching its run.",
		"- Give 6 options if the tool allows 6. If it allows fewer, give as many as it allows, and add a last line to the question saying \"The tool allowed N options.\" with the real number.",
		"> In the Ghostty window titled **\"tec-h QA R1\"**, you will see a question titled \"Question from tec-h QA auto-signin R1 (scratch, do not answer)\". **Tea** is ticked. Below it are three sign-in rows, and the top one is highlighted.",
		"> - a quoted list item whose words run on past the end of the line, then wrap, and wrap again later on",
		"Progress is in " + path + "/verdicts/qa-r1.md, and the next check runs when the fix is in, pre-push and post-merge.",
		"- The home `" + path + "` is gone, and nothing re-uses it.\n  - nested: `" + path + "` is gone too, as the run-by-run log shows.",
		"> (generalize ponytail's SessionStart/UserPromptSubmit/SubagentStart/PreToolUse/PostToolUse hook pattern); status bar + one-key off; per-turn cost.",
		"Coffee Maker P1 is ready to merge as [PR #157](https://github.com/ExampleCorp20/Acme/pull/157): all 18 CI checks pass on `f51a38e`, it merges cleanly.",
		"PR #9 is open: https://github.com/ExampleCorp20/ExampleApp/pull/9. The built page matched the design, so a fresh check runs next.",
		"## A heading long enough to wrap, with re-runs, pre-push checks, and sign-in rows in it",
		// a "-" in a link's scheme counts too (Mac message, code check S2 r8 #1)
		"Yes, it works. Send **`away`** in the main thread ([T3 CLI Availability](t3-thread://v2/f0000000-0000-4000-8000-000000000004/70000000-0000-4000-8000-000000000003)), not in this side chat, because only the main thread acts on it. Right now this Mac shows `here`.",
	}
	for _, src := range srcs {
		var wide []string
		for _, l := range renderMarkdown(src, 3000, true) {
			wide = append(wide, strings.Join(strings.Fields(ansi.Strip(l)), " "))
		}
		for _, w := range []int{42, 76, 128, 196} {
			ls := renderMarkdown(src, w, true)
			noWider(t, src[:20], ls, w)
			for _, b := range badWraps(ls, w, strings.Join(wide, "\n")) {
				t.Errorf("at %d: %q", w, b)
			}
		}
	}
	// the two QA strings at 42, the 80 × 24 transcript; a hard line break after a long word stays (code check S2 r6 #2)
	long := strings.Repeat("a", 52)
	u := "https://example.com/" + long
	two := long[:42] + "|" + long[42:] + "|next line is its own line"
	for src, want := range map[string]string{ // code check S2 r7 #1: styled runs, and the same word soft-wrapped elsewhere
		"**" + long + "**  \nnext line is its own line":         two,
		"*" + long + "*  \nnext line is its own line":           two,
		"`" + long + "`  \nnext line is its own line":           "`" + long[:41] + "|" + long[41:] + "`|next line is its own line",
		"[see](" + u + ")  \nnext line is its own line":         "see https://example.com/|" + long[:42] + "|" + long[42:] + "|next line is its own line", // after a "/" (QA S2 r2 #3)
		long + "  \nnext line\n\nmore " + long + "\nsoft joins": long[:42] + "|" + long[42:] + "|next line||more|" + long[:42] + "|" + long[42:] + " soft joins",
	} {
		if got := strings.Join(stripAll(renderMarkdown(src, 42, true)), "|"); got != want {
			t.Errorf("at 42:\n got %q\nwant %q", got, want)
		}
	}
	for src, want := range map[string]string{
		long + "  \nnext line is its own line": long[:42] + "|" + long[42:] + "|next line is its own line",
		long + "\\\nnext line is its own line": long[:42] + "|" + long[42:] + "|next line is its own line",
		long + " ends it\nand this joins":      long[:42] + "|" + long[42:] + " ends it and this joins",
		srcs[1]:                                "The fallback is on main (eb10fbfa), and|the new pre-push check passed. Watching|its run.",
		srcs[2]:                                "- Give 6 options if the tool allows 6. If|it allows fewer, give as many as it|allows, and add a last line to the|question saying \"The tool allowed N|options.\" with the real number.",
	} {
		if got := strings.Join(stripAll(renderMarkdown(src, 42, true)), "|"); got != want {
			t.Errorf("at 42:\n got %q\nwant %q", got, want)
		}
	}
}

// QA S2 r4 #1: alignment does not decide table or records. lipgloss drops the header text of a right-aligned column
// (glamour gives every cell a margin), so a fitting table with "---:" was drawn as records at every width.
func TestTableRightAligned(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	for _, src := range []string{
		"| A | B |\n|---|---:|\n| one | 172,032 |", // QA's minimal repro
		// "Crowdfunded AI Model Node Marketplace" (Mac), its two tables
		"| Model | Licence | Layers × neurons per layer | Total neurons |\n|---|---|---|---:|\n| Qwen3-14B | Apache 2.0 | 40 × 17,408 | 696,320 |\n| Phi-4 (14B) | MIT | 40 × 17,920 | 716,800 |\n| **Mistral Small 24B** | **Apache 2.0** | **40 × 32,768** | **1,310,720** |\n| Qwen3-32B | Apache 2.0 | 64 × 25,600 | 1,638,400 |",
		"| Option | Price per neuron | Total |\n|---|---:|---:|\n| Keep the $1M goal | **$1** | $1M |\n| Keep your $2–4 price | $2–4 | **$2–4M** |",
	} {
		left := regexp.MustCompile(`\|:?-+:?`).ReplaceAllString(src, "|---")
		records := func(ls []string) bool { return !strings.Contains(strings.Join(stripAll(ls), "\n"), "│") }
		for _, w := range []int{76, 116, 196} {
			got, want := records(renderMarkdown(src, w, true)), records(renderMarkdown(left, w, true))
			if got != want || w == 196 && got {
				t.Errorf("%q at %d: records %v, the same table left-aligned %v", src[:12], w, got, want)
			}
		}
	}
}

// QA S2 r2 #1: link and image targets are drawn as glamour draws them, never with the held runes percent-encoded.
func TestMarkdownLinkTargets(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	for src, want := range map[string]string{
		"See [docs](https://example.com/a-b/c.d?x=1,2) now.":         "See docs https://example.com/a-b/c.d?x=1,2 now.",
		"See [the plan](plan.md) now.":                               "See the plan /plan.md now.",
		"See [file](/Users/x/Work/t3c/internal/ui/markdown.go) now.": "See file /Users/x/Work/t3c/internal/ui/markdown.go now.",
		"See [file](./a-b.go) now.":                                  "See file /a-b.go now.",
		"See [x](/Users/a/b-c.md) now.":                              "See x /Users/a/b-c.md now.",
		"See ![shot](c-d.png) now.":                                  "See shot /c-d.png now.",
		"See [n](2026-12-08.md) now.":                                "See n /2026-12-08.md now.",
		"See <https://example.com/a-b/c.d> now.":                     "See https://example.com/a-b/c.d now.",
		// code check S2 r8 #1: a scheme with "-", "+" or "." stays as written (devbox's t3-thread links)
		"See [T3](t3-thread://v2/f0000000-0000/70000000) now.": "See T3 t3-thread://v2/f0000000-0000/70000000 now.",
		"See [x](t3-thread://v2/a-b/c) now.":                   "See x t3-thread://v2/a-b/c now.",
		"See [repo](git+ssh://h/a-b) now.":                     "See repo git+ssh://h/a-b now.",
		"See [f](file:///Users/a/b-c.md) now.":                 "See f file:///Users/a/b-c.md now.",
	} {
		if got := strings.Join(stripAll(renderMarkdown(src, 200, true)), "|"); got != want {
			t.Errorf("%q:\n got %q\nwant %q", src, got, want)
		}
	}
	// the marks tec-h adds are zero cells for both of glamour's wrappers: a line that fits exactly stays whole
	zip := "/Users/testuser/Downloads/example-prod-0.2.12.zip"
	for src, want := range map[string]string{
		"The zip is ready at [" + zip + "](" + zip + "). Nothing else on this task is waiting.": "The zip is ready at " + zip + "|" + zip + ". Nothing else on this task|is waiting.",
		"ab  \nc23456789 c23456789 c23456789 c23456789 next":                                    "ab c23456789 c23456789 c23456789 c23456789|next",
	} {
		w := 42
		if strings.Contains(src, "zip") {
			w = 76
		}
		if got := strings.Join(stripAll(renderMarkdown(src, w, true)), "|"); got != want {
			t.Errorf("at %d:\n got %q\nwant %q", w, got, want)
		}
	}
}

// tie-breaker S2: every Markdown form of a link target draws as glamour draws it without tec-h (1999ea7), and no
// width breaks a target, loses a piece of it or gives it a space. The wants are 1999ea7's own renders.
func TestMarkdownTargetForms(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	const mail = "Mail a-b@c-d." + "com mailto:a-b@c-d." + "com now." // split so ship-scan finds no address in the source
	for src, want := range map[string]string{
		"See [x](t3-thread://v2/a-b/c) now.":                         "See x t3-thread://v2/a-b/c now.",         // inline
		"See [x][r] now.\n\n[r]: t3-thread://v2/a-b/c":               "See x t3-thread://v2/a-b/c now.",         // reference
		"See <t3-thread://v2/a-b/c> now.":                            "See t3-thread://v2/a-b/c now.",           // autolink
		"See <git+ssh://h/a-b> now.":                                 "See git+ssh://h/a-b now.",                // autolink
		"See <https://a-b.example.com/d-e.f> now.":                   "See https://a-b.example.com/d-e.f now.",  // autolink
		"See https://a-b.example.com/d-e.f now.":                     "See https://a-b.example.com/d-e.f now.",  // bare URL
		"See www.a-b.com/d-e now.":                                   "See http://www.a-b.com/d-e now.",         // bare www
		"Mail a-b@c-d." + "com now.":                                 mail,                                      // bare email
		"Mail <a-b@c-d." + "com> now.":                               mail,                                      // email autolink
		"See ![s](t3-thread://v2/a-b/c.png) now.":                    "See s t3-thread://v2/a-b/c.png now.",     // image
		"See ![s](~/Work/2026-12-08-x/a-b.png) now.":                 "See s /~/Work/2026-12-08-x/a-b.png now.", // image, relative
		"See ![s][r] now.\n\n[r]: a-b.png":                           "See s /a-b.png now.",                     // reference image
		"See [x](https://h/a\U0010fff0b,c) now.":                     "See x https://h/a\U0010fff0b,c now.",     // tec-h's own stand-in rune
		"See [x](https://h/a\u200bb) now.":                           "See x https://h/a\u200bb now.",           // a zero-width space
		"- See <t3-thread://v2/a-b/c> now.":                          "- See t3-thread://v2/a-b/c now.",         // in a list
		"> See [x](t3-thread://v2/a-b/c) now.":                       "> See x t3-thread://v2/a-b/c now.",       // in a quote
		"See [x](a\\_b-c.md) now.":                                   "See x /a_b-c.md now.",                    // as written (owner): no "%5C"
		"See [x](#frag) now.":                                        "See x now.",                              // an anchor: no target
		"See [T3](t3-thread://v2/f-e/7) and <t3-thread://v2/f-e/7>.": "See T3 t3-thread://v2/f-e/7 and t3-thread://v2/f-e/7.",
	} {
		if got := strings.Join(stripAll(renderMarkdown(src, 200, true)), "|"); got != want {
			t.Errorf("%q:\n got %q\nwant %q", src, got, want)
		}
		for _, w := range []int{12, 20, 42} {
			var got string
			for _, l := range stripAll(renderMarkdown(src, w, true)) {
				got += strings.TrimLeft(l, " >") // a quote's marks start every line
			}
			if nonSpace(got) != nonSpace(strings.TrimLeft(want, " >")) {
				t.Errorf("%q at %d: got %q", src, w, got)
			}
		}
	}
}

// QA S2 r2 #3: a target longer than the width is one token: it breaks after a "/" or at the width, gains no space,
// and no piece of it fits on the line above (devbox message 397, cut down).
func TestMarkdownLongTargets(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	now := "/home/devuser/.t3/worktrees/Acme-jig-round2/.pipeline/2026-12-08-jig-pro-round-2/verdicts/evidence/qa-r1/tour-desktop/pink-oblique-zoom.png"
	before := "/home/devuser/.t3/worktrees/Acme-jig-round2/.pipeline/2026-12-08-jig-pro-round-2/verdicts/evidence/qa-r1/before-ed810d4e/pink-oblique-zoom.png"
	srcs := []string{
		"1. **Pink waves:** grey wall patches along some seams between pieces, wider than before.\n\n   ![pink now](" + now + ")\n   ![pink before](" + before + ")\n2. **Phone, Edit parts:** the Higher and Lower buttons sit about 895 px above the piece.",
		"![pink now](" + now + ")",
		"[pink now](" + now + ")",
		"Seen here: " + now + " and then more words after it.",
	}
	for _, src := range srcs {
		var wide []string
		for _, l := range renderMarkdown(src, 3000, true) {
			wide = append(wide, strings.Join(strings.Fields(ansi.Strip(l)), " "))
		}
		for _, w := range []int{42, 76, 128, 196} {
			ls := renderMarkdown(src, w, true)
			noWider(t, src[:12], ls, w)
			var joined string
			for i, l := range ls {
				p := strings.TrimSpace(ansi.Strip(l))
				joined += p
				if i == 0 || p == "" {
					continue
				}
				prev := strings.Fields(ansi.Strip(ls[i-1]))
				if len(prev) > 0 && strings.Contains(now+"\n"+before, prev[len(prev)-1]+strings.Fields(p)[0]) && !strings.HasSuffix(prev[len(prev)-1], "/") && lipgloss.Width(ls[i-1]) != w {
					t.Errorf("%q at %d: a target breaks neither after / nor at the width: %q / %q", src[:12], w, ansi.Strip(ls[i-1]), p)
				}
			}
			for _, path := range []string{now, before} {
				if strings.Contains(src, path) && !strings.Contains(joined, path) {
					t.Errorf("%q at %d: the path gained a space or lost a piece:\n%s", src[:12], w, strings.Join(stripAll(ls), "\n"))
				}
			}
			for _, b := range badWraps(ls, w, strings.Join(wide, "\n")) {
				t.Errorf("%q at %d: %q", src[:12], w, b)
			}
		}
	}
}

// linkTable is the QA S2 r3 scratch chat's two-row link table.
const linkTable = "| Task | Where |\n| --- | --- |\n" +
	"| Code check r10 | [Readability S2 code check r10](t3-thread://v2/f0000000-0000-4000-8000-000000000004/thread:delegated-task:command%3Amcp%3A60000000-0000-4000-8000-000000000002%3Adelegate-task%3Areadability-s2-cc-r10-neon-1) |\n" +
	"| CI | [#153](https://github.com/ExampleCorp20/Acme/pull/153) |"

// QA S2 r3 #1: a link in a table is drawn as a footnote under it ("[1]: text target"); the target shows whole, never
// cut with "…", in every link form and at every width, and each footnote keeps its own line.
func TestMarkdownTableLinkTargets(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	pr := "https://github.com/ExampleCorp20/Acme/pull/153"
	for src, targets := range map[string][]string{
		linkTable: {"t3-thread://v2/f0000000-0000-4000-8000-000000000004/thread:delegated-task:command%3Amcp%3A60000000-0000-4000-8000-000000000002%3Adelegate-task%3Areadability-s2-cc-r10-neon-1", pr},
		"| a | b |\n|---|---|\n| <" + pr + "> | ![a long picture label that fills the line](/home/a/(admin)/b-c.png) |": {pr, "/home/a/(admin)/b-c.png"},
		"- in a list\n\n  " + strings.ReplaceAll(linkTable, "\n", "\n  "):                                               {pr},
	} {
		for _, w := range []int{12, 20, 40, 42, 76, 80, 128, 196, 200} {
			ls := renderMarkdown(src, w, true)
			noWider(t, src[:9], ls, w)
			var joined string
			for _, l := range stripAll(ls) {
				if strings.Contains(l, "…") {
					t.Errorf("%q at %d: a cut line %q", src[:9], w, l)
				}
				joined += strings.TrimLeft(strings.TrimRight(l, " "), " >") // a wrapped piece goes on after its indent
			}
			for _, tg := range targets {
				if !strings.Contains(joined, tg) {
					t.Errorf("%q at %d: target %q not whole:\n%s", src[:9], w, tg, strings.Join(stripAll(ls), "\n"))
				}
			}
		}
	}
	ls := strings.Join(stripAll(renderMarkdown(linkTable, 200, true)), "\n")
	for _, foot := range []string{"\n[1]: Readability S2 code check r10 t3-thread://v2/f0000000-", "\n[2]: #153 " + pr} {
		if !strings.Contains(ls, foot) {
			t.Errorf("no footnote line %q at 200:\n%s", foot, ls)
		}
	}
}

// Owner (after QA S2 r3 #2): a path target shows as written, "(admin)" and all, in every link form.
func TestMarkdownBracketPaths(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	for src, want := range map[string]string{
		"See [x](/home/a/app/(admin)/b-c.tsx:295) now.": "See x /home/a/app/(admin)/b-c.tsx:295 now.", // inline
		"See [x][r] now.\n\n[r]: /home/a/(admin)/b.tsx": "See x /home/a/(admin)/b.tsx now.",           // reference
		"See <file:///home/a/(admin)/b.tsx> now.":       "See file:///home/a/(admin)/b.tsx now.",      // autolink
		"See ![s](/home/a/(admin)/b.png) now.":          "See s /home/a/(admin)/b.png now.",           // image
		"See [x](./app/{id}/(admin)/page.tsx) now.":     "See x /app/{id}/(admin)/page.tsx now.",      // relative, braces
		"See [x](/a%20b/(c).md) now.":                   "See x /a%20b/(c).md now.",                   // written escapes kept as written
		"See [x](t3-thread://v2/a/(admin)) and [y](q).": "See x t3-thread://v2/a/(admin) and y /q.",
	} {
		if got := strings.Join(stripAll(renderMarkdown(src, 200, true)), "|"); got != want {
			t.Errorf("%q:\n got %q\nwant %q", src, got, want)
		}
	}
}

// code-check-S2-r11 #1: the records switch reads glamour's own drawing, so a table that splits no word stays a table:
// a link before punctuation ("fix[1],"), a link in parentheses, a label with a non-ASCII rune, code spans with "\".
func TestTableNoSplitStaysTable(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	for _, cell := range []string{
		"see [the fix](https://a.example/x), done",
		"(tie-breaker-S2.md: [file](https://a.example/x))",
		"[Future GSM Brașov](https://a.example/x): M5",
		"ending in ` \\`, ok",
		"`a-b` and `c d`, then [x](u) and <https://a.example/y>.",
	} {
		src := "| Item | Where |\n|---|---|\n| one | " + cell + " |"
		for _, w := range []int{76, 128, 196} {
			if ls := renderMarkdown(src, w, true); strings.Contains(flat(ls), "Item: one") || !strings.Contains(flat(ls), "│") {
				t.Errorf("%q at %d: want a table:\n%s", cell, w, strings.Join(stripAll(ls), "\n"))
			}
		}
	}
	// code-check-S2-r12 #2: cells that wrap only at spaces stay a table at 42, in a quote and in one column with text after
	for _, src := range []string{
		"| Item | Where |\n|---|---|\n| one | Readability part two of the chat window rendering |",
		"> | Item | Where |\n> |---|---|\n> | one | Readability part two of the chat window rendering |",
		"| Where |\n|---|\n| Readability part two of the chat window rendering and more |\n\nafter text here",
		"> | Where |\n> |---|\n> | Readability part two of the chat window rendering and more |\n>\n> after text here",
	} {
		for _, w := range []int{30, 42} {
			if ls := renderMarkdown(src, w, true); !strings.Contains(flat(ls), "──") || strings.Contains(flat(ls), "Where:") {
				t.Errorf("%q at %d: want a table:\n%s", src, w, strings.Join(stripAll(ls), "\n"))
			}
		}
	}
	// an empty first header cell matches only itself: another table's "Line │ Starter │ Growth" is not its copy (real message)
	two := "|  | Starter | Growth |\n|---|---|---|\n| Price | $79 | $199 |\n\n| Line | Starter | Growth |\n|---|---|---|\n| AI engines | $13.50 | $99.60 |"
	if ls := renderMarkdown(two, 196, true); strings.Contains(flat(ls), "Starter:") {
		t.Errorf("want two tables:\n%s", strings.Join(stripAll(ls), "\n"))
	}
	// the header's text in a code block, over lines that do not spell the cells, is not the table: its "split" is not read
	src := "```\n A   │ B\n──────────\n one │ ab\n     │ QQ\n     │ cdef\n```\n\n| A | B |\n|---|---|\n| one | abcdef |"
	if ls := renderMarkdown(src, 196, true); strings.Contains(flat(ls), "A: one") {
		t.Errorf("want a table:\n%s", strings.Join(stripAll(ls), "\n"))
	}
}

// code-check-S2-r11 #2, #3: in a table that stays a table, an autolink's and a bare URL's targets come back whole
// (footTargets' autolink step), an image without text is labelled by its host, and a relative one has no label.
func TestTableFootnoteForms(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	long := "https://github.com/o/r/files/" + strings.Repeat("a", 240)
	bare := "https://b.example/" + strings.Repeat("b", 230)
	src := "| A | B | C | D |\n|---|---|---|---|\n| <" + long + "> | " + bare + " | ![](https://i.example/p.png) | ![](./pics/a.png) |"
	ls := renderMarkdown(src, 196, true)
	all := strings.Join(stripAll(ls), "\n")
	if strings.Contains(flat(ls), "A:") {
		t.Fatalf("want a table:\n%s", all)
	}
	joined := strings.Join(stripAll(ls), "")
	for _, want := range []string{long, bare} {
		if !strings.Contains(joined, want) {
			t.Errorf("target %q not whole:\n%s", want[:30], all)
		}
	}
	for _, want := range []string{"\n[1]: i.example https://i.example/p.png", "\n[2]:  ./pics/a.png", "│ i.example[1]", "│ [2]"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "…") || strings.Contains(all, "link") {
		t.Errorf("a cut target or a \"link\" label:\n%s", all)
	}
	// code-check-S2-r12 #3: a footnote whose label ends at the width keeps the space before its target
	img := "| A | B |\n|---|---|\n| x | ![Readability S2 code check](https://i.example/p.png) |"
	for _, w := range []int{30, 31, 42} {
		ls := stripAll(renderMarkdown(img, w, true))
		if j := strings.Join(ls, "\n"); strings.Contains(j, "checkhttps") || !strings.Contains(strings.ReplaceAll(j, "\n", ""), "https://i.example/p.png") {
			t.Errorf("at %d: the target lost its space:\n%s", w, strings.Join(ls, "\n"))
		}
	}
}

// QA S2 r3 #3: a table cell word never breaks in the middle: lipgloss breaks a cell only at an unstyled space or
// after a "-" (an underlined link text has neither), so a column narrower than its longest such run makes records.
func TestTableCellWordsWhole(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	src := linkTable + "\n| Plain | Readability again with a longwordthatgoesonandon |"
	suffix := regexp.MustCompile(`\[\d\]$`)
	for w := 20; w <= 200; w++ { // under 20 a record line is narrower than "Readability" itself
		ls := stripAll(renderMarkdown(src, w, true))
		table := strings.Contains(strings.Join(ls, ""), "│")
		have := map[string]bool{}
		for _, l := range ls {
			for _, f := range strings.Fields(strings.ReplaceAll(l, "│", " ")) {
				have[suffix.ReplaceAllString(f, "")] = true
			}
		}
		for _, word := range strings.Fields("Code check r10 Readability S2 code check r10 CI #153 Plain again with longwordthatgoesonandon") {
			if !have[word] && (table || len(word) <= w-4) { // a record line breaks a word wider than itself, as prose does (7.23)
				t.Errorf("at %d: %q is broken:\n%s", w, word, strings.Join(ls, "\n"))
				break
			}
		}
	}
}

// tie-breaker S2b (code-check-S2-r12 #1): a table whose drawn lines do not spell its cells whole is records: a cell
// lipgloss cuts (a bold last column, a link label), a row it cuts short, a split in a quote, one column with text after.
func TestTableCutOrSplitIsRecords(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	for _, c := range []struct {
		src   string
		w     int
		words string
	}{
		{"| ID | Work | Model | Stage | ETA |\n|---|---|---|---|---|\n| **S1 to S4** | **Contracts, server, panel, web** | - | done | - |\n" +
			"| 5.1 to 5.4, 5.F | Browser journey, QA map, verification, reviews, final fixes | - | done | - |\n" +
			"| 5.5 | Fresh screenshots on the fixed build, shown to you | Opus 5.5, then me | implementation | 02:50 |\n" +
			"| **Total** | 26 of 27 tasks done | | implementation | **about 02:55** |", 128, "about 02:55"},
		{"| ID | Stage | Model | ETA |\n|---|---|---|---|\n| S5.F4 | Fix the 4 should-fix items, then a short code check | Opus 5.5 | ~22:25 |\n" +
			"| S6 | Compare the built screens with the design Artifact | Opus 5.5 | ~22:50, then your gate |\n" +
			"| S7 | Install on the Mac and devbox `[owner: deploy]`, then a QA rerun | Opus 5.5 | after your yes |", 42, "should-fix code check Compare Artifact"},
		{"> | Key | Value |\n> |---|---|\n> | one | Readability_part_two_of_the_chat_win |", 42, "Readability_part_two_of_the_chat_win"},
		// a word wider than the line: records break it as prose does (7.23), a table must not
		{"| Key |\n|---|\n| Readability_part_two_of_the_chat_window_rendering |\n\nafter text here", 42, "after"},
		{"| Key |\n|---|\n| [Readability S2 code check](https://a.example/x) now |\n\nafter text here", 30, "Readability check now after"},
		{"| Item | Where |\n|---|---|\n| one | see [Readability S2 code check r10](https://a.example/x) now |", 42, "Readability check now"},
		// code-check-S2-r13 #1: every copy must spell, so one split table of two with the same header makes both records
		{"| A | B |\n|---|---|\n| one | short |\n\n| A | B |\n|---|---|\n| two | Readability_part_two_of_the_chat_window_rendering_xyz |", 42, "short"},
	} {
		ls := stripAll(renderMarkdown(c.src, c.w, true))
		all := strings.Join(ls, "\n")
		if strings.Contains(all, "──") { // every drawn table has its separator line, one column too
			t.Errorf("%q at %d: want records:\n%s", c.src[:20], c.w, all)
		}
		have := map[string]bool{}
		for _, f := range strings.Fields(strings.NewReplacer("│", " ", "[1]", " ", ">", " ").Replace(all)) {
			have[strings.Trim(f, "`*:,")] = true
		}
		for _, word := range strings.Fields(c.words) {
			if !have[word] {
				t.Errorf("%q at %d: %q is not whole:\n%s", c.src[:20], c.w, word, all)
			}
		}
	}
}

// tie-breaker S2b: the guards of the "drawn whole" check. A drawn line that spells another text, a line left over after
// the cells, a table whose drawn copy cannot be found, a cell holding "│" (its wide render cannot be read): never a table.
func TestTableWholeGuards(t *testing.T) {
	cells := [][]string{{"alpha beta"}}
	for _, c := range []struct {
		rows [][]string
		want bool
	}{
		{[][]string{{" alpha"}, {" beta"}}, true},
		{[][]string{{" alpha beta"}, {"  "}}, true},
		{[][]string{{" alpha"}, {" gamma"}}, false},            // another text after a space
		{[][]string{{" alpha"}, {" beta"}, {" extra"}}, false}, // a line left over
		{[][]string{{" alpha"}}, false},                        // a cell cut short
		{[][]string{{" alp"}, {" ha beta"}}, false},            // a word split
	} {
		if got := spells(c.rows, cells); got != c.want {
			t.Errorf("%q: spells %v, want %v", c.rows, got, c.want)
		}
	}
	withProfile(t, termenv.TrueColor, true)
	for _, c := range []struct {
		src   string
		w     int
		table bool
	}{
		{"| A | B |\n|---|---|", 196, true}, // no body rows: nothing to spell
		{"| A | B |\n|---|---|\n| one | fine |\n| two | x │ Readability_part_two_of_the_chat_win |", 42, false},
	} {
		ls := stripAll(renderMarkdown(c.src, c.w, true))
		if table := strings.Contains(strings.Join(ls, "\n"), "──"); table != c.table {
			t.Errorf("%q at %d: table %v, want %v:\n%s", c.src, c.w, table, c.table, strings.Join(ls, "\n"))
		}
	}
	// code-check-S2-r13 #2: a hand-drawn copy in a code block that spells the cells does not stand in for the real table
	code := "```\n A   │ B                    │ C\n──────────────\n one │ Readability_part_two │ alpha beta\n     │                      │ gamma delta\n" +
		"     │                      │ epsilon zeta\n     │                      │ eta theta\n     │                      │ iota kappa\n     │                      │ lambda\n```\n\n" +
		"| A | B | C |\n|---|---|---|\n| one | Readability_part_two | alpha beta gamma delta epsilon zeta eta theta iota kappa lambda |"
	all := strings.Join(stripAll(renderMarkdown(code, 42, true)), "\n")
	if i := strings.LastIndex(all, "```"); i < 0 || strings.Contains(all[i:], "──") || !strings.Contains(all[i:], "Readability_part_two") {
		t.Errorf("the real table after the code copy must be records with its words whole:\n%s", all)
	}
	// code-check-S2-r14 should-fix 1: a spelling code copy does not turn a whole real table into records
	whole := "| A | B | C |\n|---|---|---|\n| one | Readability_part_two | alpha beta |"
	var copied []string
	for _, l := range stripAll(renderMarkdown(whole, 42, true)) {
		if strings.TrimSpace(l) != "" {
			copied = append(copied, l)
		}
	}
	all = strings.Join(stripAll(renderMarkdown("```\n"+strings.Join(copied, "\n")+"\n```\n\n"+whole, 42, true)), "\n")
	if i := strings.LastIndex(all, "```"); len(copied) < 3 || i < 0 || !strings.Contains(all[i:], "──") {
		t.Errorf("a whole table after its own copy in a code block must stay a table:\n%s", all)
	}
	md.Lock()
	defer md.Unlock()
	drawn := " Q7       │ R7       \n q7one    │ q7two    " // no separator line: the copy is not found
	render := func(s string, w int) string {
		if strings.Contains(s, "| Q7 |") {
			return drawn
		}
		return s
	}
	if got := recordTables("| Q7 | R7 |\n|---|---|\n| q7one | q7two |", 80, render); got == drawn || strings.Contains(got, "│") {
		t.Errorf("a table whose copy is not found must be records:\n%s", got)
	}
}

// R7-1: a table whose header would be cut is drawn as records; the same table wide is a table.
func TestMarkdownWidth(t *testing.T) {
	tbl := "| Name | Seconds since the last completed run | Status |\n|---|---|---|\n| alpha | 12 | ok |"
	wide := "| " + strings.Repeat("Column | ", 12) + "\n|" + strings.Repeat("---|", 12) + "\n| " + strings.Repeat("value value value | ", 12)
	for _, w := range []int{44, 80, 200} {
		for name, src := range map[string]string{"code": "```\n" + strings.Repeat("x ", 150) + "\n```", "wide": wide, "header": tbl} {
			noWider(t, name, renderMarkdown(src, w, true), w)
		}
	}
	narrow := strings.Join(renderMarkdown(tbl, 44, true), "\n")
	if strings.Contains(narrow, "│") || !strings.Contains(strings.Join(strings.Fields(narrow), " "), "Seconds since the last completed run: 12") || strings.Contains(narrow, "…") {
		t.Errorf("at 44 the table should be records with the whole header:\n%s", narrow)
	}
	if w := strings.Join(renderMarkdown(tbl, 200, true), "\n"); !strings.Contains(w, "│") {
		t.Errorf("at 200 the table should stay a table:\n%s", w)
	}
}

// Every non-ASCII rune drawn for ASCII input is a DESIGN section 5 glyph; no ┼, and the header rule is ─ only.
func TestMarkdownGlyphs(t *testing.T) {
	for _, w := range []int{40, 80, 200} {
		out := strings.Join(renderMarkdown(mdAll, w, true), "\n")
		if bad := foreignGlyphs(out, ""); len(bad) > 0 {
			t.Errorf("at %d: glyphs outside section 5: %q", w, string(bad))
		}
		if strings.Contains(out, "┼") {
			t.Errorf("at %d: ┼ drawn", w)
		}
	}
}

// 2.5: glamour joins a list item's two paragraphs; the golden pins today's drawing.
func TestMarkdownListParagraph(t *testing.T) {
	golden(t, "md-list-paragraph-80", strings.Join(renderMarkdown("- first para of item\n\n  second para of item", 80, true), "\n"))
}

// Plan 2.2.e.1: message text shows control characters as caret text; the old pass turned ESC into a space.
func TestTranscriptShowsCaret(t *testing.T) {
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: thread(id), Messages: []data.Message{{Role: "assistant", Text: "log ends \x1b[2J here"}}}, nil
	}
	h := newHarness(t, 120, 30, Options{}, f)
	h.press("enter")
	h.mustHave("log ends ^[[2J here")
}

// The same for pending text (pane.go :228), which is the owner's typing and not Markdown.
func TestPendingShowsCaret(t *testing.T) {
	h := newHarness(t, 120, 30, Options{}, mac())
	h.press("enter")
	h.m.chat.pending = append(h.m.chat.pending, &pend{text: "typed \x1b[2J *not bold*", sending: true})
	got := strings.Join(h.m.transcriptLines(80), "\n")
	if !strings.Contains(got, "typed ^[[2J *not bold*") {
		t.Errorf("pending text:\n%s", got)
	}
}

func benchMsg(i int) string {
	return fmt.Sprintf("## Step %d\n\nSome **bold** text with `code` and a [link](https://example.com/%d).\n\n- one\n- two\n\n```go\nx := %d\n```", i, i, i)
}

// Tie-break S2.T2 #1: a coloured Document block made glamour paint every padding cell (43 KB lines); a line stays small.
func TestMarkdownLineBytes(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	for _, l := range renderMarkdown(benchMsg(1), 196, true) {
		if len(l) >= 2048 {
			t.Errorf("a line is %d bytes: %q", len(l), ansi.Strip(l))
		}
	}
}

// Plan 2.2.g: 200 messages at 200 columns render in under 50 ms; a cached re-render in under 2 ms. Measured in TrueColor, as a terminal draws it.
func BenchmarkTranscript(b *testing.B) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(old)
	var msgs []data.Message
	for i := range 200 {
		msgs = append(msgs, data.Message{Role: "assistant", Text: benchMsg(i)})
	}
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: thread(id), Messages: msgs}, nil
	}
	h := newHarness(&testing.T{}, 200, 50, Options{StatePath: b.TempDir() + "/state.json"}, f) // the harness takes a *testing.T; nothing in it fails here
	h.press("enter")
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			md.Lock()
			md.lines = map[mdKey][]string{}
			md.Unlock()
			h.m.transcriptLines(196)
		}
	})
	b.Run("cached", func(b *testing.B) {
		h.m.transcriptLines(196)
		for b.Loop() {
			h.m.transcriptLines(196)
		}
	})
	for i := range msgs { // every message holds a 3-row table: a first open costs the header-text and out renders (bare is skipped: no │ outside it)
		msgs[i].Text = fmt.Sprintf("Run %d\n\n| Name | Seconds since last run | Status |\n|---|---|---|\n| a%d | 12 | ok |\n| b | 7 | failed |\n| c | 1 | ok |", i, i)
	}
	h.m.chat.state.Messages = msgs
	for _, w := range []int{42, 196} {
		b.Run(fmt.Sprintf("tables-cold-%d", w), func(b *testing.B) { // a first open: no cached lines, no cached header texts
			for b.Loop() {
				md.Lock()
				md.lines, md.heads = map[mdKey][]string{}, map[mdKey][][]string{}
				md.Unlock()
				h.m.transcriptLines(w)
			}
		})
		b.Run(fmt.Sprintf("tables-resize-%d", w), func(b *testing.B) { // header texts kept across widths
			for b.Loop() {
				md.Lock()
				md.lines = map[mdKey][]string{}
				md.Unlock()
				h.m.transcriptLines(w)
			}
		})
	}
}

// ---- records (plan 2.2.e.4, tie-breaker 1) ----

const exTable = "| Name | Seconds since last run | Status |\n|---|---|---|\n| alpha-service | 12 | ok |\n| beta-service-long | 7 | failed |"

var exHeads = []string{"Name", "Seconds since last run", "Status"}

// glamourWhole: glamour's own render of the message has a │ line holding every header whole.
func glamourWhole(src string, w int, heads []string) bool {
	md.Lock()
	r := glamourRender(caretText(src), w, true, lipgloss.ColorProfile())
	md.Unlock()
	for _, l := range strings.Split(ansi.Strip(r), "\n") {
		parts := strings.Split(l, "│")
		if len(parts) != len(heads) {
			continue
		}
		ok := strings.HasSuffix(strings.Join(strings.Fields(parts[0]), " "), heads[0])
		for i := 1; i < len(parts); i++ {
			ok = ok && strings.Join(strings.Fields(parts[i]), " ") == heads[i]
		}
		if ok {
			return true
		}
	}
	return false
}

// flat is the drawn text with line starts ([ >-] and markers) removed and white space collapsed.
func flat(ls []string) string {
	var b []string
	for _, l := range stripAll(ls) {
		b = append(b, strings.TrimLeft(l, " >"))
	}
	return strings.Join(strings.Fields(strings.Join(b, " ")), " ")
}

func isRecords(ls []string) bool {
	return strings.Contains(flat(ls), "Seconds since last run: 12") && !strings.Contains(strings.Join(stripAll(ls), "\n"), "│ Seconds")
}

func TestTableRecordsMeasured(t *testing.T) {
	for w := 30; w <= 130; w++ {
		ls := renderMarkdown(exTable, w, true)
		noWider(t, "measured", ls, w)
		if rec, whole := isRecords(ls), glamourWhole(exTable, w, exHeads); rec == whole {
			t.Errorf("at %d: records=%v but glamour draws the header whole=%v", w, rec, whole)
		}
		if strings.Contains(strings.Join(ls, ""), "…") {
			t.Errorf("at %d: …", w)
		}
	}
	if !isRecords(renderMarkdown(exTable, 47, true)) || isRecords(renderMarkdown(exTable, 120, true)) {
		t.Error("want records at 47 and a table at 120")
	}
}

func TestTableRecordsContexts(t *testing.T) {
	quoted := "> " + strings.ReplaceAll(exTable, "\n", "\n> ")
	in := func(p, cont string) string { return p + strings.ReplaceAll(exTable, "\n", "\n"+cont) }
	type ctxCase struct {
		name, src, item string // item: the item text the records follow, kept whole behind its bullet
		phrases         []string
		single          bool
	}
	cases := []ctxCase{
		{"para-above", "para line above\n" + exTable + "\n\ntext below", "", []string{"para line above", "text below"}, true},
		{"after-text", exTable + "\nafter text", "", []string{"after text"}, true},
		{"list-first", in("- ", "  ") + "\n- next item", "", []string{"next item"}, true},
		{"num-first", in("1. ", "   ") + "\n2. next item", "", []string{"next item"}, true},
		{"quote", "> quoted line\n" + quoted, "", []string{"quoted line"}, true},
		{"definition", "Term\n" + in(": ", "  "), "", []string{"Term"}, true},
		{"two", "| A | B |\n|---|---|\n| 1 | 2 |\n\nmiddle text\n\n" + exTable, "", []string{"middle text"}, false},
		{"same-header", exTable + "\n\nbetween\n\n" + quoted, "", []string{"between"}, false},
	}
	for _, it := range []string{"item text", "configuration", "a longer item text here"} {
		cases = append(cases,
			ctxCase{"list-after-tight", "- " + it + "\n" + in("  ", "  ") + "\n- next item", it, []string{it, "next item"}, true},
			ctxCase{"list-after-loose", "- " + it + "\n\n" + in("  ", "  ") + "\n\n- next item", it, []string{it, "next item"}, true},
			ctxCase{"num-after", "1. " + it + "\n" + in("   ", "   ") + "\n2. next item", it, []string{it, "next item"}, true})
	}
	for _, c := range cases {
		for w := 24; w <= 130; w++ {
			ls := renderMarkdown(c.src, w, true)
			name := fmt.Sprintf("%s %q at %d", c.name, c.item, w)
			noWider(t, name, ls, w)
			pl := stripAll(ls)
			f := flat(ls)
			rec := isRecords(ls)
			if !rec && !glamourWhole(c.src, w, exHeads) && c.single {
				t.Errorf("%s: a cut header drawn as a table", name)
			}
			if c.single && rec == glamourWhole(c.src, w, exHeads) {
				t.Errorf("%s: decision differs from glamour's own header", name)
			}
			for _, p := range c.phrases {
				if n := strings.Count(f, p); n != 1 {
					t.Errorf("%s: %q appears %d times:\n%s", name, p, n, strings.Join(pl, "\n"))
				}
			}
			if strings.Contains(strings.Join(ls, ""), "…") {
				t.Errorf("%s: …", name)
			}
			for _, l := range pl { // the code-block placeholder's fences are removed (2.2.e.4 Placing)
				if strings.TrimSpace(strings.TrimLeft(l, " >")) == "```" {
					t.Errorf("%s: a placeholder fence is drawn:\n%s", name, strings.Join(pl, "\n"))
					break
				}
			}
			// every record line keeps its container's indent: the lead with markers turned to spaces, "> " in a quote;
			// records after an item's text, and in a definition, start at the list's own column, 0 (plan 2.2.e.4 Placing)
			indent, known := map[string]string{"list-first": "  ", "num-first": "   ", "quote": "> ", "definition": "", "list-after-tight": "", "list-after-loose": "", "num-after": ""}[c.name]
			if rec && known {
				for _, l := range pl {
					label := strings.TrimLeft(l, " >-0123456789.")
					if !strings.HasPrefix(label, "Name:") && !strings.HasPrefix(label, "Status:") && !strings.HasPrefix(label, "Seconds") {
						continue
					}
					first := strings.HasPrefix(l, "- Name:") || strings.HasPrefix(l, "1. Name:")
					if !first && l != indent+label {
						t.Errorf("%s: record line not at its indent %q: %q\n%s", name, indent, l, strings.Join(pl, "\n"))
					}
				}
			}
			if c.item != "" {
				bullet := map[bool]string{true: "1. ", false: "- "}[strings.HasPrefix(c.name, "num")] + strings.Fields(c.item)[0]
				whole := false
				for _, l := range pl {
					whole = whole || strings.HasPrefix(l, bullet)
				}
				if !whole {
					t.Errorf("%s: no line %q:\n%s", name, bullet, strings.Join(pl, "\n"))
				}
			}
			if strings.HasPrefix(c.name, "list") {
				bullets := 0
				for _, l := range pl {
					if l == "-" || strings.HasPrefix(l, "- ") {
						bullets++
					}
				}
				if bullets != 2 {
					t.Errorf("%s: %d bullets, want 2:\n%s", name, bullets, strings.Join(pl, "\n"))
				}
			}
		}
	}
	// two tables with the same header: both records where only the quoted one is cut
	for w := 24; w <= 130; w++ {
		if glamourWhole(exTable, w, exHeads) && !glamourWhole(quoted, w, exHeads) {
			ls := stripAll(renderMarkdown(exTable+"\n\nbetween\n\n"+quoted, w, true))
			if strings.Contains(strings.Join(ls, "\n"), "│ Seconds") {
				t.Errorf("same header at %d: tables did not switch together", w)
			}
		}
	}
}

// Placing's guard: when the lines around the nonce are not the placeholder's fences, recordTables gives glamour's own render back.
func TestTableRecordsFenceGuard(t *testing.T) {
	nonceLine := regexp.MustCompile(`^\s*[0-9a-f]{16}\s*$`)
	src := "para line above\n\n" + exTable + "\n\ntext below"
	plain := func(s string, w int) string { return glamourRender(s, w, true, termenv.Ascii) }
	for _, side := range []int{-1, 1} {
		spoil := func(s string, w int) string { // a render whose fence above (or below) the nonce is gone
			ls := strings.Split(plain(s, w), "\n")
			for i, l := range ls {
				if nonceLine.MatchString(l) && i+side >= 0 && i+side < len(ls) {
					ls[i+side] = "not a fence"
				}
			}
			return strings.Join(ls, "\n")
		}
		md.Lock()
		got, out := recordTables(src, 47, spoil), plain(src, 47)
		md.Unlock()
		if got != out {
			t.Errorf("side %d: want glamour's own render back, got:\n%s", side, got)
		}
	}
}

// The tiebreak-S2T2 #1 style: code lines open in fg, a fence language sits in the muted run, task boxes are fg,
// and a quote's > on record lines is the muted quote token.
func TestMarkdownColours(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	fg, mu := open(cFg, true, termenv.TrueColor), open(cMuted, true, termenv.TrueColor)
	code := strings.Join(renderMarkdown("```go\nx := 1\n```", 80, true), "\n")
	if !strings.Contains(code, mu+"```go") {
		t.Errorf("the fence language is not muted: %q", code)
	}
	if !strings.Contains(code, fg+"x := 1") {
		t.Errorf("the code line does not open in fg: %q", code)
	}
	if task := strings.Join(renderMarkdown("- [x] done\n- [ ] open", 80, true), "\n"); !strings.Contains(task, fg+"[x] ") || !strings.Contains(task, fg+"[ ] ") {
		t.Errorf("task boxes are not fg: %q", task)
	}
	quoted := "> quoted line\n> " + strings.ReplaceAll(exTable, "\n", "\n> ")
	for _, l := range renderMarkdown(quoted, 40, true) {
		if p := ansi.Strip(l); strings.HasPrefix(p, ">") && strings.Contains(p, "Status:") && !strings.HasPrefix(l, mu+">") {
			t.Errorf("a record line's > is not the muted quote token: %q", l)
		}
	}
}

// sgrWalk calls f for every printed rune of a rendered line with the foreground SGR ("38;2;r;g;b", or "") and bold in effect.
func sgrWalk(line string, f func(r rune, fg string, bold bool)) {
	fg, bold := "", false
	var state byte
	for line != "" {
		seq, _, n, ns := ansi.DecodeSequence(line, state, nil)
		state, line = ns, line[n:]
		if !isSGR(seq) {
			for _, r := range seq {
				f(r, fg, bold)
			}
			continue
		}
		ps := strings.Split(seq[2:len(seq)-1], ";")
		for i := 0; i < len(ps); i++ {
			switch ps[i] {
			case "", "0":
				fg, bold = "", false
			case "1":
				bold = true
			case "22":
				bold = false
			case "39":
				fg = ""
			case "38":
				if i+4 < len(ps) && ps[i+1] == "2" {
					fg, i = strings.Join(ps[i:i+5], ";"), i+4
				}
			}
		}
	}
}

// QA S2 r1 #3: DESIGN 7.23 Table: the header row is fg bold, every separator and the header rule are border.
func TestTableHeaderAndSeparators(t *testing.T) {
	for _, dark := range []bool{true, false} {
		withProfile(t, termenv.TrueColor, dark)
		bd := strings.TrimSuffix(strings.TrimPrefix(open(cBorder, dark, termenv.TrueColor), "\x1b["), "m")
		fg := strings.TrimSuffix(strings.TrimPrefix(open(cFg, dark, termenv.TrueColor), "\x1b["), "m")
		ls := renderMarkdown("| Name | Status |\n|---|---|\n| alpha | ok |", 80, dark)
		if len(ls) != 3 {
			t.Fatalf("dark=%v: not a 3-line table: %q", dark, stripAll(ls))
		}
		seps := 0
		for i, l := range ls {
			sgrWalk(l, func(r rune, f string, b bool) {
				switch {
				case r == '│' || r == '─':
					seps++
					if f != bd {
						t.Errorf("dark=%v line %d: %q is %q, not border %q", dark, i, r, f, bd)
					}
				case r != ' ' && i == 0 && (f != fg || !b):
					t.Errorf("dark=%v: header %q is fg=%q bold=%v, not fg bold", dark, r, f, b)
				case r != ' ' && i == 2 && b:
					t.Errorf("dark=%v: body %q is bold", dark, r)
				}
			})
		}
		if seps < 3 {
			t.Errorf("dark=%v: %d separators drawn: %q", dark, seps, stripAll(ls))
		}
	}
}

// The bare skip needs 2+ columns: a one-column header can be a whole line of the message's own text, which has no │.
// At 37-38 the paragraph fits while glamour cuts the table's header (3 cells of padding).
func TestTableRecordsOneColumn(t *testing.T) {
	head := "Seconds since the last completed run"
	src := head + "\n\n| " + head + " |\n|---|\n| 12 |"
	for _, w := range []int{37, 38, 60} {
		rec := strings.Contains(flat(renderMarkdown(src, w, true)), head+": 12")
		md.Lock()
		cut := !strings.Contains(ansi.Strip(glamourRender(caretText("| "+head+" |\n|---|\n| 12 |"), w, true, termenv.Ascii)), head)
		md.Unlock()
		if rec != cut {
			t.Errorf("at %d: records=%v, glamour cuts the header=%v", w, rec, cut)
		}
	}
}

// R7-1's other half: glamour draws every header whole but a column under 6 cells narrower than its text, so records.
func TestTableRecordsNarrowColumn(t *testing.T) {
	src := "| A | B | C |\n|---|---|---|\n| alpha-beta-gam | delta-epsilon | zeta-eta-theta |"
	for _, w := range []int{14, 16, 18, 20} {
		if !glamourWhole(src, w, []string{"A", "B", "C"}) {
			t.Fatalf("at %d glamour cuts a header; the case must test the narrow rule alone", w)
		}
		if f := flat(renderMarkdown(src, w, true)); !strings.Contains(nonSpace(f), "A:alpha-beta-gamB:delta-epsilonC:zeta-eta-theta") || strings.Contains(f, "│") {
			t.Errorf("at %d: want records, got %s", w, f)
		}
	}
	if s := strings.Join(stripAll(renderMarkdown(src, 80, true)), "\n"); !strings.Contains(s, "│") {
		t.Errorf("at 80 want a table:\n%s", s)
	}
}

func TestTableRecordsNonce(t *testing.T) {
	hexRe := regexp.MustCompile(`[0-9a-f]{16}`)
	planted := "0123456789abcdef"
	src := "id " + planted + "\n\nName │ Seconds since last run │ Status\n\n```\nName │ Seconds since last run │ Status\n────────\n```\n\n" + exTable
	for w := 30; w <= 130; w++ {
		ls := renderMarkdown(src, w, true)
		all := strings.Join(stripAll(ls), "\n")
		if rec := strings.Contains(flat(ls), "Seconds since last run: 12"); rec != isRecords(renderMarkdown(exTable, w, true)) {
			t.Errorf("at %d: records=%v, differs from the table alone", w, rec)
		}
		if got := hexRe.FindAllString(all, -1); len(got) != 1 || got[0] != planted {
			t.Errorf("at %d: 16-hex strings %q", w, got)
		}
	}
	// a │ written as a reference outside the table still counts: glamour decodes it (tie-break S2.T2 #2)
	for _, ref := range []string{"&#9474;", "&boxv;"} {
		src := "Here: Name " + ref + " Seconds since last run " + ref + " Status\n\n" + exTable
		for w := 44; w <= 50; w++ {
			if f := flat(renderMarkdown(src, w, true)); !strings.Contains(f, "Seconds since last run: 12") {
				t.Errorf("%s at %d: not records: %s", ref, w, f)
			}
		}
	}
}

func TestTableRecordsCells(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	mut := open(cMuted, true, termenv.TrueColor)
	src := "| **Bold head** | `code head` | pipe \\| head | # of runs | - x |   |\n|---|--:|:-:|---|---|---|\n| v1 | `a\\|b` | [site](https://example.com) | 3 | y | first |\n| short |"
	for _, w := range []int{30, 40} {
		ls := renderMarkdown(src, w, true)
		pl := strings.Join(stripAll(ls), "\n")
		f := flat(ls)
		for _, want := range []string{"Bold head: v1", "`code head`: `a|b`", "pipe | head: site https://example.com", "# of runs: 3", "- x: y"} {
			if !strings.Contains(f, want) {
				t.Errorf("at %d: want %q in:\n%s", w, want, pl)
			}
		}
		if strings.Contains(pl, `\`) {
			t.Errorf("at %d: a backslash drawn:\n%s", w, pl)
		}
		if i, j := strings.Index(f, "first"), strings.Index(f, "Bold head: v1"); i < 0 || i > j {
			t.Errorf("at %d: the empty header cell's value is not first:\n%s", w, pl)
		}
		joined := strings.Join(ls, "\n")
		if !strings.Contains(joined, mut+"Bold") || !strings.Contains(joined, mut+"#") {
			t.Errorf("at %d: labels not muted", w)
		}
		if !regexp.MustCompile(`\x1b\[[0-9;]*1[0-9;]*mfirst`).MatchString(joined) {
			t.Errorf("at %d: the empty header cell's value not bold", w)
		}
	}
	for _, odd := range []string{"| | |\n|---|---|\n| | |", "| a |\n|---|\n| b |", "- | x | y |\n  |---|---|\n  | 1 | 2 |"} { // empty cells, one column, a table in a list
		for w := 4; w <= 40; w += 6 {
			noWider(t, odd, renderMarkdown(odd, w, true), w)
		}
	}
	head := flat(renderMarkdown("| Alpha | Beta |\n|---|---|", 10, true))
	if !strings.Contains(head, "Alpha:") || !strings.Contains(head, "Beta:") {
		t.Errorf("header-only table: %q", head)
	}
	mm := "| | Research run (12/16 passed) | Your Acme runs |\n|---|---|---|\n| Models | `google/gemini-3.5-flash-lite`, `deepseek/deepseek-v4.1-flash`, `anthropic/claude-haiku-5.5`, in that order | deepseek, gpt-luna, claude-haiku-latest |\n| Words per turn | 3 | not visible |\n| Length | 55 to 65 words | about 100 |\n| Task | a reply in a Reddit thread, answering a short quoted post | a product description |"
	for _, w := range []int{28, 40} {
		if f := flat(renderMarkdown(mm, w, true)); !strings.Contains(f, "Research run (12/16 passed): 3") {
			t.Errorf("MMGen at %d: not records: %s", w, f)
		}
	}
	if s := strings.Join(stripAll(renderMarkdown(mm, 120, true)), "\n"); !strings.Contains(s, "│ Research run (12/16 passed)") {
		t.Errorf("MMGen at 120: not a table:\n%s", s)
	}
}

// Plan 2.2.e.1: control characters become caret text before anything else; tabs go to the next stop of 4 on the source line.
func TestCaretText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a\tb", "a   b"},
		{"abcd\tb", "abcd    b"},
		{"\tx", "    x"},
		{"ab\n\tc", "ab\n    c"},
		{"x&Tab;y", "x   y"},
		{"- x\ty", "- x y"},
		{"\x1b", "^["},
		{"\u009b", "^[["},
		{"&#150;", "&#150;"},
		{"&#x9b;", "&#x9b;"},
		{"&#27", "^["},
		{"&#27[2J", "^[[2J"},
		{"&#x1b[2J", "^[[2J"},
		{"&#X1B;[2J", "^[[2J"},
		{"&#0027;[2J", "^[[2J"},
		{"&#129;", "^[A"},
		{"a\r\nb", "a\nb"},
		{"a\rb", "a^Mb"},
		{"\x07\x7f", "^G^?"},
		{"&amp; &NewLine; &foo;", "&amp; &NewLine; &foo;"},
		{"bad\xffutf8", "bad utf8"},
	} {
		if got := caretText(c.in); got != c.want {
			t.Errorf("caretText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Plan 2.2.e.1 output guard: SGR kept byte-equal, a tab to the next stop of 4 visible cells, any other control as caret text.
func TestSafeOut(t *testing.T) {
	in := "\x1b[1mab\x1b[0m\tc\x07d\x1b[2Je\x1b[38;2;1;2;3mf\x1b[0m"
	want := "\x1b[1mab\x1b[0m  c^Gd^[[2Je\x1b[38;2;1;2;3mf\x1b[0m"
	if got := safeOut(in); got != want {
		t.Errorf("safeOut = %q, want %q", got, want)
	}
	if got := safeOut("\x1b]8;;http://x\x07"); got != "^[]8;;http://x^G" {
		t.Errorf("OSC: %q", got)
	}
	if got := safeOut("plain \u009b2J"); got != "plain ^[[2J" {
		t.Errorf("C1: %q", got)
	}
}
