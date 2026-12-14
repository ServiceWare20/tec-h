# tec-h design tokens

tec-h is a terminal client for T3 Code, so it takes T3's own colours, words and names. Every value below names where it came from. Phase 1.1 of `plan.md` (S1, brand inventory), 2026-12-09.

Sources used:
- **CSS** = the web bundle inside `/Applications/T3 Code (Beta).app/Contents/Resources/app.asar` (T3 Code v0.1.11). Numbers are byte offsets in that file (`LC_ALL=C grep -a -b -o -F -- '<text>' app.asar`).
- **settings** = `~/.t3/userdata/settings.json`.
- **landscape** = `.pipeline/2026-12-09-t3c-terminal-ux/research/landscape.md`.
- **screenshot** = the owner's fzf screenshot, `~/.t3/userdata/attachments/70000000-…-0846a.png`, pixel-sampled.
- OKLCH values were converted to sRGB hex with the OKLab matrices; the 256-colour fallback is the nearest xterm-256 entry (16-255) by RGB distance. Script: `scratchpad/ok.py` of the S1 designer run.

`t3 theme show` reports "not set" and `client-settings.json` has no colour overrides, so T3's default theme is the brand.

## 1. Ground: the owner's terminal

tec-h never paints the whole screen. It draws on the terminal's own background and paints only the focused selected row and the cursor.

| Token | Value | 256 | Source |
|---|---|---|---|
| `ground.dark` | `#282c34` | 236 | Ghostty 1.4 default background. Config file `~/Library/Application Support/com.mitchellh.ghostty/config.ghostty` has no settings; screenshot samples `rgb(41,44,51)`. |
| `ground.light` | `#fcfcfc` | 231 | CSS `--background: var(--color-zinc-25)` @195258408; `--color-zinc-25: oklch(99.2% 0 0)` @194778845. Used only to preview light terminals. |
| `font` | JetBrains Mono (Ghostty's default), else the user's terminal font | - | Ghostty default; T3's own mono stack is `--font-mono: ui-monospace, "SF Mono", …, Menlo` @194773640. tec-h sets no font. |

## 2. Colour tokens

Dark is what the owner runs. Light is for a light terminal (tec-h picks with lipgloss `AdaptiveColor`, which reads the terminal background).

| Token | Role in tec-h | Dark (truecolor / 256) | Light (truecolor / 256) | Source |
|---|---|---|---|---|
| `fg` | titles, message text | `#f5f5f5` / 255 | `#18181b` / 234 | dark `--foreground: var(--color-neutral-100)` @195261833 block; `--color-neutral-100: oklch(97% 0 none)` @194776927. light `--foreground: var(--color-zinc-900)` @195258408 block; `--color-zinc-900` @194776886 |
| `muted` | paths, ages, counts, labels, assistant name | `#a1a1a1` / 247 | `#71717b` / 242 | dark `--muted-foreground: var(--color-neutral-400)` @195261833 block, `--color-neutral-400` @194776965. light `--muted-foreground: var(--color-zinc-500)`, `--color-zinc-500` @194776800 |
| `border` | panel lines, separators | `#75787d` / 243 | `#71717b` / 243 | Changed in phase 1.3 for WCAG 3:1 non-text contrast (design check r1). dark: T3's `--border` is `color-mix(in oklab, white 8%, transparent)` @195261833 block (#393d44, 1.28:1); tec-h uses the same white mix at 36% over `ground.dark` (3.16:1). light: T3's zinc-200 #e4e4e7 (1.24:1) → `--color-zinc-500` @194776800 (4.71:1), the `muted` value. |
| `raised` | not used by tec-h since phase 1.3 (1.28:1 dark, 1.07:1 light against the ground, and text on it fell under 4.5:1). Kept for the record: dark #393d44 / 237, light #f4f4f5 / 255 | | | dark: white mix as T3's raised surfaces. light `--accent: var(--color-zinc-100)` @194776631 |
| `primary` | focused panel border, focused selected row background, cursor | `#346bf1` / 63 | `#1b4ed8` / 26 | dark `--primary: oklch(57.1% .21 264)` @195261833 block. light `--primary: oklch(48.8% .217 264)` @195258408 block |
| `on-primary` | text on a `primary` row | `#ffffff` / 231 | `#ffffff` / 231 | `--primary-foreground: var(--color-white)` @195258408 block; `--color-white:#fff` @194777064 |
| `info` | running | `#51a2ff` / 75 | `#1447e6` / 26 | dark `--info-foreground: var(--color-blue-400)` @195264100 block, `--color-blue-400` @194775371. light `--info-foreground: var(--color-blue-700)` @195258408 block, `--color-blue-700` @194775500 |
| `warning` | waiting for you, queued | `#ffb900` / 214 | `#bb4d00` / 130 | dark `--warning-foreground: var(--color-amber-400)` @195264100 block, `--color-amber-400` @194774119. light `--warning-foreground: var(--color-amber-700)` @195260700 block, `--color-amber-700` @194774247 |
| `success` | completed, reachable | `#00d492` / 42 | `#007a55` / 29 | dark `--success-foreground: var(--color-emerald-400)` @195264100 block, `--color-emerald-400` @194774725. light `--success-foreground: var(--color-emerald-700)` @195260700 block, `--color-emerald-700` @194774861 |
| `error` | failed, unreachable, send errors | `#ff6467` / 203 | `#c10007` / 124 | dark `--error-foreground: var(--color-red-400)` @195261833 block, `--color-red-400` @194773782. light `--error-foreground: var(--color-red-700)` @195258408 block, `--color-red-700` @194773905 |

Contrast, computed (WCAG), every pair tec-h draws (the design page measures them from its frames): on `ground.dark` #282c34 fg 12.84, muted 5.42, info 5.31, warning 8.13, success 7.22, error 4.85, border 3.16, primary 3.01 (border and cursor only); `on-primary` on `primary` 4.65. On `ground.light` #fcfcfc: fg 17.27, muted 4.71, info 6.66, warning 4.90, success 5.23, error 6.26, border 4.71, primary 6.54; `on-primary` on `primary` 6.71. The 256-colour fallback for light `muted` is 242 (#6c6c6c, 5.12:1); the nearest entry, 243, measures 4.43:1 (tie-break 1). No text is drawn on `raised` or in a provider colour. `primary` is never used for text. Speaker labels take the speaker tokens below.

### Speaker tokens (chat readability S3; product-wide; approved by the owner at S3.DC: "Approve (Recommended)")

Each keeps a T3 colour's hue and chroma and moves only its OKLCH lightness until text reaches 4.5:1 on that ground (D0 set A, `research/design/sp.py`). Contrast computed on the design page.

| Token | Used for | From | Dark (truecolor / 256) | Light (truecolor / 256) | Contrast dark / light | Nearest status dark / light (OKLab) |
|---|---|---|---|---|---|---|
| `speaker.you` | you, you · phone, you · command, you · shell (rows 3, 4, 5a, 5b, 6, 14a) | `primary` hue (owner Q8 A) | `#5c8efe` / 105 | `#346bf1` / 27 | 4.50 / 4.53 | info 0.051 / info 0.089 |
| `speaker.claude` | every Claude instance (claudeAgent, claudeMax, claudeThird) | T3 provider table #d97757 | `#da7858` / 173 | `#b8593a` / 130 | 4.54 / 4.52 | error 0.079 / warning 0.036 |
| `speaker.codex` | codex, and any provider T3 gives no colour (hermes, adastrion) | T3: Codex = foreground | `#f5f5f5` / 255 (= fg) | `#18181b` / 234 (= fg) | 12.84 / 17.27 | same as fg |
| `speaker.antigravity` | antigravity | T3 provider table #8c7bd1 | `#9786dd` / 140 | `#7a68bd` / 97 | 4.51 / 4.51 | info 0.103 / muted 0.115 |
| `speaker.pi` | pi | T3 provider table #4d9f8a | `#4fa18c` / 72 | `#2d826e` / 23 | 4.54 / 4.52 | muted 0.104 / success 0.047 |
| `speaker.parent` | another agent: rows 7a, 8, 10, 11, 12, and the ▸ of an agent marker | T3 palette fuchsia-400 #eb6efe | `#eb6efe` / 207 | `#bb36cf` / 128 | 5.46 / 4.51 | error 0.216 / muted 0.229 |
| `speaker.other` | via T3 CLI, unknown sender (rows 14, 15), tec-h Fallback (row 16) | T3 palette cyan-400 #0dd1ec | `#0dd1ec` / 45 | `#0a8091` / 24 | 7.57 / 4.54 | success 0.132 / muted 0.091 |

Close pairs, designer's pick (owner decides at S3.DC): you/info dark 0.051, keep (owner's Q8 words; no lightness that passes 4.5:1 gets further than 0.051; info is only ever a ● and "running", never on a rule). claude/warning light 0.036, keep (light is a preview ground; 0.060 would need #a14526, 6.03:1, no longer T3's Claude). pi/success light 0.047, keep (pi: 0 runs on this Mac; dark 0.104). pi/other light 0.058 (the only speaker pair under 0.06; dark 0.162), keep (pi: 0 runs; the labels differ; light is a preview ground). 256 on light: pi, other and muted were all 242, so unknown sender looked like a T3 notice; changed to pi 23 (#005f5f, 7.30:1) and other 24 (#005f87, 6.85:1), 0.068 apart and 0.118 / 0.122 from 242 (xterm 30 and 31 fail 4.5:1; 29 is success). Muted speakers (tool output, T3 notice, scheduled task, T3) use `muted`, name `muted` bold. Message bodies stay `fg` for every speaker.

### Provider colours (not used by tec-h)

| Provider label | Colour | Source |
|---|---|---|
| Claude Code (and Claude (Max), same driver) | `#d97757` / 173 | CSS provider table `claude:{label:"Claude Code",color:"#d97757"}` @122491070 |
| Codex | `fg` | same table, `color: var(--contrast-foreground)` @122490985 |
| Antigravity | `#8c7bd1` / 104 | same table @122491426 |
| Pi | `#4d9f8a` / 72 | same table @122491500 |

Not used since phase 1.3: tec-h shows the raw provider id (manager decision on design check r1 #3), and #d97757 measures 4.48 on `ground.dark` and 3.04 on `ground.light`, under 4.5:1. The table stays as a record of T3's own colours.

Graph lanes (7.15) use six line colours, lane `n % 6`: `info`, `warning`, `success`, then #8c7bd1, #d97757, #4d9f8a (T3's provider colours, one value on both grounds). Lines are non-text, so 3:1 applies; the lowest measured is #d97757 on `ground.light` 3.04:1. `error` is left out so no lane reads as failed. No text is drawn in a lane colour.

## 3. Status words

What `t3 thread list --json` returns (landscape §4, plan 1.1.b), the word tec-h shows, its glyph and colour. Glyphs are single-width in JetBrains Mono and SF Mono.

| CLI `status` / flag | tec-h shows | Glyph | Token | Source of the word |
|---|---|---|---|---|
| `running` | running | `●` | `info` | CLI status |
| waiting (`IsWaiting`, pending request) | waiting for you | `◆` | `warning` | owner's wording, questions.md Q6; T3 app copy "Waiting for you" @166693996 |
| local queued entry (plan 3.4) | queued | `◌` | `warning` | plan 3.4 rule 5 |
| local sending entry | sending… | `◌` | `muted` | plan 3.4 rule 1 |
| `completed` | done | `✓` | `success` | plan "What the owner gets" uses "done" for the run state |
| `idle` | idle | `○` | `muted` | CLI status |
| `interrupted` | interrupted | `∥` | `warning` | CLI status |
| `failed` | failed | `✕` | `error` | CLI status |
| `cancelled` (agent rows only) | cancelled | `∥` | `muted` | `Agent.Status` (2b.1). New in round 2: an agent stopped on purpose is not a failure, so not `error` |
| `waiting` in an agent row | waiting | `◆` | `warning` | the agent waits; "for you" belongs to the chat (round 2) |
| any other word (`pending`, `rolled_back`) | the raw word | `○` | `muted` | 2b.2: unknown words pass through raw |
| `settled: true` | settled (hidden until the toggle key) | the row keeps its status glyph and colour | title `muted` | CLI flag; questions.md Q2-B |

PR states (7.15): open `success`, draft `muted`, merged `info`, closed `muted` (closed is not a failure). Checks: `✓` pass `success`, `✕` fail `error`, `◌` pending `warning`, blank none. Apps states (7.18): `✓` connected / signed in `success`, `◆` needs login `warning`, `✕` failed `error`, `○` not installed / not signed in `muted`.

Machine states come from `Machine` (`internal/data/backend.go`): `Reachable` true → `●` `success`; false → `✕` `error` with "unreachable"; `Note` ("T3 link expired", "invalid label", "label 'local' is reserved", ssh stderr, "other machines unavailable: …") is shown as text, `warning` when reachable, `error` when not. A link expiry date is not available: `Machine` carries no `expiresAt`.

Choice made here, not taken from T3: the glyph per status. T3's sidebar uses icons, which a terminal does not have.

## 4. Provider and model names

tec-h shows `Thread.Provider` and `ModelChoice.Provider` as the raw instance id (`claudeMax · claude-opus-5-5`), because no Backend field returns a display name; an id not listed below is shown the same way. The table records T3's display names only.

From settings `providerInstances` (`displayName` where set) and the CSS provider table @122490985 where not.

| Instance id | Shown as | Source |
|---|---|---|
| `claudeAgent` | Claude Code | no `displayName`; driver label "Claude Code" @122491070 |
| `claudeMax` | Claude (Max) | settings `displayName` |
| `codex` | Codex | driver label @122490985 |
| `antigravity` | Antigravity | driver label @122491426 |
| `pi` | Pi | driver label @122491500 |
| `hermes` | Hermes | settings `displayName` |

Model ids are shown as the CLI returns them minus a leading `claude-` (`opus-5-5`), everywhere tec-h shows one outside the model picker: chat header, chat rows, both status bars and the new-chat text. One rule, no width threshold (tie-break 1). Default for new chats: settings `fallbackModelSelection` = `claudeAgent`, `claude-opus-5-5`.

**Inside the model picker only (all-machines task, 7.12):** display names, as T3's own picker shows them: the provider's cache `displayName` (Codex, Claude, Claude (Max), Claude (Third Subscription), Antigravity, Adastrion, Hermes, Pi on this Mac; Codex, Claude, Claude (Team), Hermes on devbox) and the model's cache `name` (Claude Opus 5.5, GPT-6.2-Sol). Two listed providers with the same display name add " · <instance id>" (`muted`) in a picker box 96 columns or wider, and show the instance id alone below that (7.12). The picker lists each machine's own providers, models and `favorites` (11 on this Mac, 5 on devbox).

## 5. Layout and drawing

| Token | Value | Source / reason |
|---|---|---|
| Box lines | `─ │ ├ ┤` and `╭ ╮ ╰ ╯` for rounded panel corners; `└` for the last branch of the agent tree. Only the glyphs in the list below are drawn | T3 uses `--radius: .5rem` @195258408 (rounded); the rounded corner glyph is the terminal's nearest match. lipgloss `RoundedBorder`. |
| Cell padding | 1 column inside a panel border, 0 rows | lazygit / gh-dash convention; a terminal has no smaller unit |
| Minimum size | 80 × 24 | plan S3 check "80×24 render has no line wider than 80" |
| Selected row | full-width `primary` background, bold `on-primary` text when its panel has focus; when not, a bold `fg` `›` in the row's gutter column and no background (changed in phase 1.3: `raised` was 1.28:1) | T3 sidebar marks the selected row with a surface (`--sidebar-row-selected`), and focus with `--ring: var(--primary)` |
| Truncation | titles cut at the end with `…`; paths cut at the start with `…/` so the last folder stays | the two GAMMA projects differ only in the path's start, so `~/GAMMA` and `…/GitHub_Repo/GAMMA` must both stay readable |

### Glyph list (round 2)

Every non-ASCII glyph tec-h itself draws, once. Chat, agent and project text is data, not part of this list: it can hold any character (a real title has `’`, U+2019) and is measured with `lipgloss.Width`, so plan 3.12's glyph rule covers tec-h's own drawing, not data. This list is the design page's second font request (`css2?family=JetBrains+Mono:wght@400;700&text=<this list>`) and the argument of its grid check; the code test of plan 3.12 draws only these. Measured 2026-12-09 on the page: each is exactly as wide as `M` at 400 and 700 (±0.1 px), and `document.fonts.check` is true at both weights. A glyph that fails is replaced, not kept.

| Glyph | Code point | East Asian width | Used for |
|---|---|---|---|
| `─` | U+2500 | A | borders, rules, tree branches, leaf mark |
| `│` | U+2502 | A | borders, tree continuation |
| `╭` `╮` `╰` `╯` | U+256D-2570 | A | rounded panel corners |
| `├` `┤` | U+251C, U+2524 | A | rule joins inside a panel; tree branch |
| `└` | U+2514 | A | last tree branch |
| `●` | U+25CF | A | running, reachable; spinner dot |
| `◆` | U+25C6 | A | waiting |
| `◌` | U+25CC | N | queued, sending, sent; machine connecting |
| `○` | U+25CB | A | idle, unknown status |
| `✓` | U+2713 | N | done |
| `✕` | U+2715 | N | failed, unreachable, stale mark |
| `∥` | U+2225 | A | interrupted, cancelled (was U+2016 ‖: not in JetBrains Mono) |
| `›` | U+203A | N | prompt, unfocused selected row, palette filter |
| `…` | U+2026 | A | truncation |
| `·` | U+00B7 | A | provider · model |
| `∙` | U+2219 | N | `spinner.Points` frames `∙∙∙ ●∙∙ ∙●∙ ∙∙●` |
| `▸` `▾` | U+25B8, U+25BE | N | agent node folded / open |
| `→` | U+2192 | A | usage rows (drawn since 7.13, missing from this table); PR rows "head → base" |
| `←` | U+2190 | A | PR detail "base ← head" |
| `◉` | U+25C9 | A | merge commit in the graph |
| `┼` | U+253C | A | graph line crossing another lane |
| `↑` `↓` | U+2191, U+2193 | A | ahead / behind upstream on Branches |

Text as `text=`: `─│╭╮╰╯├┤└●◆◌○✓✕∥›…·∙▸▾→◉┼↑↓←≤` (29; `≤` is the Context saver levels' "reports ≤150 words", R2.D). The graph package draws `│ ─ ╭ ╮ ╰ ╯ ├ ┤ ┼ ● ◉` (plan 3.1) and `…` where lanes fold; it also draws `┬` and `┴` today (an octopus merge, two lines joining one commit), which are not measured here: the S2 glyph question to the designer is still open. `*` (current branch) is ASCII.

- **East Asian width A** (ambiguous) glyphs are one cell in Ghostty and in lipgloss, because go-runewidth counts them as wide only under a CJK locale (`LANG`/`LC_ALL` `ja`, `ko`, `zh`). Every box-drawing glyph is A, so no lipgloss border survives a CJK locale; tec-h does not support one. New glyphs in round 2 are all N.
- **Removed in round 2:** `┌ ┐ ┘ ┬ ┴` (nothing draws them) and the braille spinner `spinner.MiniDot` (`⠋⠙⠹…`): Google lists braille in the subset's `unicode-range`, but JetBrains Mono on Google has no braille, so the page drew it 1 px wider than `M` at 12 px. `spinner.Points` replaces it.
- **Page rendering:** each frame is a `<pre>` of exactly W×H cells, one `<span class="ln">` per line, colour spans that never add width, `font-variant-ligatures: none`, `letter-spacing: 0`, `line-height: 1.25` (the box glyphs' ink is 1.32 em tall, so rows overlap by 0.07 em and vertical borders draw without seams; Ghostty draws box glyphs as cell-filling sprites).

## 6. Tone of copy

T3's interface copy is short and plain, sentence case, says what happened and what to do: "This computer is off", "Turn it back on, or connect a different computer.", "Waiting for your computer" (CSS @166693996 area). tec-h follows it: "devbox is unreachable. Check it is on, then press r.", never "Error: ECONNREFUSED".

## 7. Build spec: A. Panels (phase 1.3 and 1.4, fix round 1, tie-break 1, design round 2)

The owner picked direction A. Every state is drawn at its real size on the full-design Artifact (direction A panels), source `.pipeline/2026-12-09-t3c-terminal-ux/research/design/t3c-panels-design.html`. Bubble Tea v1.3.11, bubbles v1.0.1, lipgloss v1.1.1. Only the tokens in sections 1-6 are used.

Widths: **W** = terminal columns, **SW** = sidebar width, **CW** = chat pane width, **cw** = a panel's content width (panel width − 4).

### 7.1 Layout

```
╭─ [1] Machine ──────╮╭─ [4] <chat title> ───────────────────╮
│›● this Mac         ││ ● running  claudeMax · opus-5-5 1s ago│
│ ● devbox           │├───────────────────────────────────────┤
╰────────────────────╯│ you / claudeMax    message text…      │
╭─ [2] Projects  7 ──╮│ ◌ queued  sends when this run ends    │
│›GAMMA  ~/W/G/GAMMA ││                                       │
╰──────────── 6 of 7─╯╰───────────────────────────────────────╯
╭─ [3] Chats  GAMMA ─╮╭─ [5] Message ─────────────────────────╮
│ ● Deploy to …  now ││ › draft                               │
╰─ 2 settled, s shows╯╰───────────────────────────────────────╯
 this Mac │ ~/W/G/GAMMA │ new: claudeAgent · opus-5-5 │ ● running   <- status bar, no background
 enter open  tab pane  …  ? help  q quit                         <- key row
```

- Body = W × (H − 2).
- SW = 32 when W < 120, else `min(64, floor(W × 0.32))`. CW = W − SW, or W when collapsed.
- Machine panel = machines + 2 rows, plus up to 3 note lines (7.3); with 2+ machines one more row for "All machines" (7.12). Projects = `min(items, max(3, (body − machine)/2 − 2)) + 2`. Chats take the rest. Message box = wrapped draft lines (1-3) + 2; the transcript gives up the rows.
- Wide rows (chat model, open PRs, project last active, "reachable") when SW ≥ 60: W ≥ 188, or the swapped sidebar at W ≥ 62.
- Model ids: §4, `claude-` dropped everywhere. Bars have no other width thresholds; the give-way rule below decides.
- Panel frames: `lipgloss.RoundedBorder()`. lipgloss v1 has no border titles: the top line `╭─ [2] Projects  7 ─…╮` and the bottom label are built as strings.
- The status bar has no background; it is the row under the panels, 1 column in from each edge. A field with no value is never added, so no field is empty.

**Give-way rule, every one-line bar** (chat header, status bar, status message, picker row, Chats bottom label). Each bar lists its fields with a fixed priority (1 = highest). A field is *kept* (never dropped or cut), *flex* (one per bar) or plain. When the bar is too wide, walk the fields from the lowest priority up and stop as soon as it fits:
1. the field takes its short form, if it has one;
2. then a kept field stays as it is; the flex field is cut at the end with `…` to the room left (a path: at the start), or dropped if under 8 cells would be left; a plain field is dropped with its separator.

Separators (` │ ` in the status bar, two spaces elsewhere) are never cut, so two fields always keep their gap. The run state is kept in every bar. If the kept fields alone still overflow, cut the kept text fields (project title, then machine) from the right with `…` down to 6 characters each; the run state is never cut. Width = the bar's inner width: W − 2 for the status bar, panel width − 4 inside a panel.

| Bar | Fields: priority, role, short form |
|---|---|
| Chat header | run state (1, kept) · provider · model (3, flex) · right-aligned: age "checked Ns ago" (4, plain, short "Ns ago") or, after a failed `Show`, stale mark "✕ not updated for Ns" (4, kept, short "✕ Ns"). New chat: "+ new chat" (1, kept), provider · model (3, flex), "M changes model" (4, plain) |
| Status bar, expanded | machine (1, kept; "All machines" with no project and no chat in All) │ project path (6, plain, short fish-style) │ "new: " provider · model [· level id] [· fast] [· ultracode] (3, flex; left out in All with no project and no chat) │ run state (2, kept, "◌ N queued" short `◌ N`) |
| Status bar, collapsed | machine (1, kept) │ project title (3, kept) │ project path (6, plain, short fish-style) │ chat title (4, flex) │ model (5, plain) │ run state (2, kept, short `◌ N`) |
| Status message | machine (1, kept) │ message (2, flex) |
| Picker row | replaced by the three-column picker (7.12): Favorites row = number 2 · model name (flex) · provider 12 · ✓ 2; provider row = model name (flex) · " *" 2 · ✓ 2; 1 cell padding each side |
| Picker bottom row (7.12) | "F Standard / Fast" (2, plain; models with Fast: a boolean `fastMode`, passed as `fastMode=true`, or a `serviceTier` option with id `fast` or label `Fast`, passed as `serviceTier=<its id>`, today `serviceTier=priority` on every Codex model) · "U Ultracode on/off" (3, plain) · "Access: set by T3" (4, plain, right). Machine without `Options`: "needs a newer T3 on <machine>" (1, kept) · "T send agent to update" (2, kept) · Access (3) · greyed F (4) and U (5). Confirm: the one field (1, kept) with its short form. Separators three spaces |
| Chats and agent pane bottom label | "M of T" (1, kept) when Show or a text filter is on, else "N of M" when rows are hidden · summary (2, flex, short form: the Show word alone, or the direction alone) · Chats only: "N settled, s shows" (3, plain, short "N settled") |

Drawn results (frames `c80h`, `c60h`, `waiting`, measured in Node): 80 collapsed `this Mac │ GAMMA │ Compare dedupe strategies for parc… │ ● running  ◌ 1 queued`; 60 collapsed `this Mac │ GAMMA │ ◆ waiting for you  ◌ 1 queued` under the header `◆ waiting for you  hermes · openrouter:deepseek/…  ✕ 24s`; 80 expanded (CW 48) `◆ waiting for you  claudeAgent · opus-5-5`.

### 7.2 Collapsible sidebar (owner, 2026-12-09: "I am going to have multiple tabs like this one, so the side bar should be collapseable")

| Rule | Value |
|---|---|
| Key | `z` in browse mode. From the box: `esc`, then `z` (the box key row shows `esc z sidebar` when collapsed). `1`-`3` also show the sidebar and focus that panel |
| State | `collapsed`, `swapped`, `userCollapsed` (the last `z` choice) |
| W ≥ 80 | start expanded; `z` toggles |
| W < 80 | collapsed by force (SW 32 would leave CW under 48). `z` swaps the sidebar in at full width; `enter` on a chat, `z`, `esc`, `4` or `5` swap back |
| Resize | crossing below 80 collapses; back to 80 or more restores `userCollapsed` |
| Opened by id | `tec-h <threadId> --machine <label> [--project <path>]` starts collapsed, box focused. `v`/`t` pass `--project` when a project is known (manager decision on r1 #2) and leave it out when not (a chat opened by hand without it). Project title = the `Project` whose `Path` equals `--project` once `Projects()` returns, the path's last folder until then. No `--project`: no project field |
| Collapsed status bar | machine │ project title │ path │ chat title │ model │ run state, by the give-way rule (7.1) |

### 7.3 Elements

| Element | Component | Data | Tokens | Keys |
|---|---|---|---|---|
| Machine panel [1] | plain lipgloss, one row per machine, cursor index in the model; with 2+ machines row 0 is "All machines" (7.12) | `Machine.Label` ("this Mac" when `!Remote`, `backend.go:17`), `Reachable`, `Note` | `border` / `primary` focused; `●` `success`, `✕` `error`, `◌` `muted` while connecting | `1`, `j/k`, `enter` switches, `m` cycles (All → this Mac → devbox) |
| Machine row | - | name takes `min(len, SW − 10)` cells; the right text takes the rest, right-aligned, cut with `…`. Right text = `Note` if set (`warning` when reachable, `error` when not); else "unreachable" (`error`) when not reachable; else "reachable" (`muted`, SW ≥ 60) | as listed | - |
| Full note | plain lipgloss lines, wrapped | Machine panel focused and the selected machine reachable with a `Note`: the full `Note` under the rows, up to 3 lines (last cut with `…`). Selected machine unreachable: the Projects panel body shows "<label> is unreachable." (`error`), the full `Note` wrapped (`muted`), "Check it is on, then press r." (`fg`) | as listed | - |
| Projects panel [2] | `list.Model`, custom `ItemDelegate` (height 1, spacing 0); `SetShowTitle`, `SetShowFilter`, `SetShowStatusBar`, `SetShowPagination`, `SetShowHelp` all false; `SetFilteringEnabled(true)`; `DisableQuitKeybindings()`; `KeyMap.ShowFullHelp` and `CloseFullHelp` disabled; other list defaults kept (`j k ↑ ↓ g G`, paging `h l b u f d pgup pgdn`) | `Project.Title`, `Path` (fish-short), `ThreadCount`, `LastActive` (SW ≥ 60); `Pinned` first | `fg` title; `muted` path, count, age | `2`, `j/k`, `enter`, `/`. In All machines: machine tag column and the line under the list (unreachable, loading), 7.12 |
| Filter line | `FilterInput.Prompt = ""` (the list sets "Filter: ", `list.go:215`); while `FilterState() != Unfiltered` the panel draws `"/ " + list.FilterInput.View()` as its first body row and calls `SetHeight(rows − 1)`; panel title shows "N of M" | `FilterValue()` = Title + " " + Path | "/" `fg` bold; text `fg`; cursor `primary` | printable keys type; `enter`, `tab` keep the filter; `esc` clears it |
| More rows | when rows are hidden, the bottom border label shows "N of M" | `len(items)`, list height | `muted` | - |
| Chats panel [3] | `list.Model`, same setup, filtering on since the all-machines task (text filter, order and Show: 7.12) | `Thread.Status` (§3 glyph), `Title`, `OpenPRs` and `Model` (SW ≥ 60), `UpdatedAt`; order: waiting, running, then `UpdatedAt`; `Settled` hidden until `s`, then sorted last. `ThreadCount` includes settled chats | §3 tokens; settled rows keep their glyph, title `muted`; bottom label by the give-way rule: "N of M", "N settled, s shows" (short "N settled") / "s hides settled" | `3`, `j/k`, `enter`, `s` |
| Selected row | delegate render | - | focused panel: `primary` background, bold `on-primary` text; unfocused: bold `fg` `›` in the gutter column, no background | - |
| Panel title | string (7.1) | counts | focused: `fg` bold, border `primary`; else `muted`, border `border` | `tab`, `shift+tab`, `1`-`5` |
| Chat header | plain lipgloss line + `├─┤` rule (the rule's joins take the frame colour: `primary` when focused); fields by the give-way rule (7.1) | `Thread.Status`, `Provider` (raw id), `Model`; age = time since the last good `Show`; after a failed `Show` the stale mark replaces the age and the last window stays on screen | status token; provider `fg` bold; " · model" `muted`; age `muted`; stale mark `error` | - |
| Transcript [4] | `viewport.Model`, default KeyMap kept (`j k ↑ ↓ f b u d space pgup pgdn`); content re-rendered from the 50-message window each poll (plan 3.4); wrap with lipgloss `Width`, hard break for longer words; stays at bottom unless scrolled up | `Message.Role` (`user` → "you", `assistant` → `Thread.Provider`), `Text`; local pending list `{text, runID, delivery}`. No timestamps: `Message` has none | "you" `fg` bold ("parent" on an agent thread: that message is the brief from the agent above); provider id `muted` bold; text `fg`; `◌ sending…` and `◌ sent` `muted`, `◌ queued` `warning` + "sends when this run ends" `muted`; pending text `muted` | `4`, `j/k`, `g/G` (the viewport KeyMap has none: the app binds `g`/`G` on the transcript to `GotoTop`/`GotoBottom`), `i` |
| Run notice | plain lipgloss lines after the last message | `IsWaiting` → "◆ Waiting for your answer. Press w to answer in the web app or on your phone." (`warning`); `failed` → "✕ This run failed. Press w to see why in the web app, or send a message to try again." (`error`); `interrupted` → "∥ This run was stopped before it finished. Send a message to continue." (`warning`). tec-h's own chats (R3.U, no `w`): `failed` with the run's error text (`End.LastStderr`) → "✕ This run failed." (`error`), the text cleaned to one line and cut to the pane (`muted`), "Send a message to try again." (`fg`); `failed` without it → "✕ This run failed. Send a message to try again." (`error`) | as listed | `w` |
| Message box [5] | `textarea.Model`: `Prompt "› "` (textarea draws it on every row), `ShowLineNumbers=false`; `MaxHeight` left at its default 99, because it also caps the number of lines (`textarea.go:1028`); after every change `SetHeight(min(3, rows))`, rows = the value's wrapped rows at `Width()` (a count one row short only makes the text scroll a row early); past 3 rows the text scrolls inside the box; `KeyMap.InsertNewline` = `ctrl+j`, `alt+enter`; `Placeholder "Type a message"` | `Send(id, text)`; new chat `Start(path, text, model)`. On an agent thread the box shows "read-only: agent thread" (`muted`) instead of the prompt, and `chat.send` calls no `Send` | `border` / `primary` focused; cursor `primary` (a character under it in `on-primary`); placeholder `muted` | `5`, `i`, `enter`, `ctrl+j`, `esc` |
| New chat | chat pane in "new" mode | selected `Project.Path`, status-bar `ModelChoice` | header "+ new chat" `fg`, "M changes model" `muted` (give-way, 7.1) | `n`, `M` |
| Status bar | plain lipgloss, no background | fields and give-way in 7.1. Machine = the open chat's machine. No project and no chat: machine │ new: provider · model | machine `fg` bold; `│` `muted`; values `fg`; run state token | - |
| Status message | replaces every status field after the machine, for 4 s or until the next key (`tea.Tick`); the message is the flex field (7.1), so a long stderr is cut with `…` | `Send` error "Couldn't send: <stderr>" (plan 3.4 rule 2; the text goes back into the box), "Still sending. Press enter once it is sent." (43 cells, fits 60 columns), "no web link", Ghostty errors (4.1.c) | `warning`; `error` for failures | - |
| Key row | `help.Model.ShortHelpView` over a binding list chosen per mode and width: priority-1 keys always, then priority 2 and 3 in order while they fit. `?` help is priority 1 in every mode (`esc ?` while typing) | - | key `fg` bold, label `muted` | - |
| Spinner | `spinner.Model`, `spinner.Points` (frames `∙∙∙ ●∙∙ ∙●∙ ∙∙●`, 3 cells; replaces MiniDot, §5) | `Projects()` ("Loading projects…"), machine switch ("Loading devbox projects…"), `Agents()` ("Loading agents…"). A machine row that is connecting shows a static `◌` in its 1-cell glyph slot | `muted` | - |
| Panel messages | plain lipgloss lines, wrapped to the panel | sqlite error: "Can't read T3's project list." (`error`), error text (`muted`), "Press r to try again." (`fg`); empty project: "No chats in <title> yet." / "Press n to start one."; no chat open: "No chat open." / "Pick a chat on the left with enter, or press n for a new chat." | as listed | - |
| Model picker | replaced in the all-machines task: three columns in a centred box, see 7.12 | `Catalog()` of the project's or chat's machine | see 7.12 | `model.pick`, `picker.*`, `open`, `overlay.close` |
| Order and filter menu | the picker overlay, see 7.12 | chats / agents `{order, dir, show, text}` | see 7.12 | `order.menu`, `picker.column`, `open`, `overlay.close` |
| Help | see 7.9 | `Actions()` with keys in effect, `Reserved()`, keys-file problems | border `primary`; headings and keys `fg` bold; text `fg`; where `muted`; problems heading `warning` | `help`, `overlay.close`; viewport keys built in |
| Agent pane [a] | see 7.7; order, Show, `/` text filter and the flat list: 7.12 | `AgentTree` (2b.1) | see 7.7 | `agents.toggle`, `agents.expand`, `agents.collapse`, `agents.open`, `order.menu`, `/` |
| Views (Git, Stats, Apps) | draw in the chat pane's place, as the agent pane does below 120 (7.7); sidebar, status bar, key row stay; see 7.14 | per view, 7.15-7.18 | 7.14 | `@` `#` `$` `!`, `[` / `]` (view), `{` / `}` (sub-view) |
| Tab row | one plain lipgloss line on top of the chat pane, built as a string like the panel titles; see 7.14 | `view`, `views.tabBar` | 7.14 | `T` |
| Token column | one more column on Chats rows and agent pane rows; see 7.17 | `ChatStats` tokens | `fg`, `muted` | `S` |
| Side detail | a `box` right of the view's list; see 7.20 | the selected row | 7.20 | `e`, `<` `>` |
| Command palette | see 7.8 | `Actions()` with `Command: true` | see 7.8 | `palette`, `palette.run`, `palette.up`, `palette.down`, `overlay.close` |
| Keys-file notice | the status message (7.1), once at start | "keys file: N problems, ? to see" | `warning` | `help` |

Key rows drawn, by mode (priority 1 always shown). Keys come from the actions in effect after the keys file (`@id` = that action's first key); plain keys are reserved component keys.

| Mode | Bindings, priority in brackets |
|---|---|
| Chats | `@open` open (1), `@focus.next` pane (1), `@order.menu` order (2), `/` filter (3), `@agents.toggle` agents (2), `@view.git` git (3), `@view.bar` pin tabs / unpin tabs while pinned (3), `@palette` commands (1), `@machine.next` machine (2), `@model.pick` model (3), `@chat.new` new chat (2), `@chats.settled` settled (3), `@refresh` refresh (3), `@sidebar.toggle` hide sidebar / show sidebar / back to chat (1), `@ghostty.split` split (3), `@ghostty.tab` tab (3), `@web.open` web (3), `@help` help (1), `@quit` quit (1) |
| Projects | `@open` open (1), `@focus.next` pane (1), `/` filter (2), `@machine.next` machine (2), `@chat.new` new chat (2), `@refresh` refresh (3), `@sidebar.toggle` (1), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Machine | `@open` switch (1), `@focus.next` pane (1), `@machine.next` next (2), `@refresh` refresh (2), `@sidebar.toggle` (1), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Transcript | `j/k` scroll (1), `@transcript.bottom` end (2), `@box.focus` type (1), `@focus.next` pane (2), `@sidebar.toggle` (1), `@agents.toggle` agents (2), `@stats.rows` token column / hide tokens while on (3), `@palette` commands (2), `@ghostty.split` split (3), `@web.open` web (3), `@help` help (1) |
| Chats and Transcript, tec-h's own chat (R3.U) | as above without `@web.open` web (own chats have no web app); while the highlighted or open chat's run is open on this Mac's own runner (running, or waiting for an answer), `@run.stop` stop (1) right after the first binding. An own chat on another machine never shows `@run.stop` (x cannot stop a run there) |
| Transcript, agent thread | `@back` "back to agents" when the thread replaced the tree (W < 120), "back to chat" in the split (1), `j/k` scroll (1), `@focus.next` pane (2), `@agents.toggle` agents (2), `@palette` commands (2), `@help` help (1) |
| Agents | `j/k` move (1), `@agents.open` read (1), `@order.menu` order (2), `/` filter (3), `@agents.expand` expand (2), `@agents.collapse` collapse (2), `@agents.toggle` close (1), `@stats.rows` hide tokens (2, while the token column is on), `@agents.narrower`/`@agents.wider` width (3, printed "< >"), `@focus.next` pane (3), `@palette` commands (2), `@help` help (1) |
| Box | `@chat.send` send (1), `ctrl+j` new line (2), `@box.leave` leave box (1), `@focus.next` pane (3), `esc z` sidebar (1, collapsed only), `@palette` commands (2), `esc ?` help (1), `@quit.force` quit (2) |
| Filter | `enter` keep (1), `esc` clear filter (1), `esc ?` help (1), `ctrl+c` quit (1) |
| Picker | `j/k` move (1), `@picker.column` column (1), `@open` choose (1), `/` search (2), `@picker.star` star (2), `1-9` favorite (3) ("1-9 pick" when the first rail entry is "All models"), `@picker.fast` fast (3), `@picker.ultracode` ultracode (3), `@overlay.close` close (1), `@help` help (1). tec-h's own entry: `j/k` move (1), `@picker.column` column (1), `@open` choose (1), `/` search (2), `1-9` pick (3), `@overlay.close` close (1), `@help` help (1) (no star, update or F/U). F and U follow the bottom row's rule (7.12): each shows only while the model under the cursor has Fast or Ultracode, so no hint names a key that does nothing there. Machine without `Options`: F and U left out, `@picker.update` update T3 (1). Confirm: `@picker.update` start the update (1), `@overlay.close` cancel (1), `@help` help (1) |
| Order menu | `j/k` move (1), `@picker.column` next group (1), `@open` choose (1), `@overlay.close` close (1), `@help` help (1) |
| Palette | `@palette.run` run (1), `@palette.up`/`@palette.down` move (1), `type` to filter (2), `@overlay.close` close (1) |
| Help | `j/k` scroll (1), `pgdown` page (2), `@help`/`@overlay.close` close (1) |
| Git › Graph | `@open` diff (1), `@git.chat` chat (1), `@detail.side` detail (2), `@git.copy` copy hash (2), `@web.open` web (2), `@subview.prev`/`@subview.next` views (1), `@refresh` refresh (3), `@view.chats` chats (2), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Git › Graph of one branch | `@open` diff (1), `@back` all branches (1), `@git.chat` chat (2), `@detail.side` detail (2), `@git.copy` copy hash (2), `@web.open` web (3), `@palette` commands (2), `@help` help (1) |
| Git › Diff | `j/k` scroll (1), `@back` back (1), `@git.copy` copy hash (2), `@web.open` web (2), `@git.chat` chat (2), `G` end (3), `@palette` commands (2), `@help` help (1) |
| Git › Branches | `@open` graph of branch (1), `@detail.side` detail (2), `@subview.prev`/`@subview.next` views (1), `@web.open` web (2), `@refresh` refresh (3), `@view.chats` chats (2), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Git › PRs | `@open` details (1), `@git.chat` chat (1), `@web.open` web (1), `@detail.side` detail (2), `@subview.prev`/`@subview.next` views (1), `@refresh` refresh (3), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Stats › Chats | `@open` open (1), `@order.menu` sort (1), `@stats.agents` sub-agents (1), `@detail.side` detail (2), `@subview.prev`/`@subview.next` views (2), `@stats.rows` token column (3), `@refresh` refresh (3), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Stats › Sub-agents | `@open` read (1), `@order.menu` sort (2), `@stats.agents` close (1), `@detail.side` detail (2), `@subview.prev`/`@subview.next` views (2), `@refresh` refresh (3), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| Apps | `@refresh` check MCP (1), `j/k` move (2), `@detail.side` detail (2), `@view.chats` chats (2), `@palette` commands (1), `@help` help (1), `@quit` quit (1). While MCP servers are checked the first binding is left out |
| Side detail open, W ≥ 120 | `@detail.side` close detail (1), `j/k` move (1), `@open` open (2), `@agents.narrower`/`@agents.wider` width (2), `@subview.prev`/`@subview.next` views (3), `@palette` commands (2), `@help` help (1), `@quit` quit (1) |
| Side detail shown, W < 120 | `@detail.side` `@back` back to list (1, one hint "e esc"), `j/k` move (1), `@open` open (2), `@palette` commands (2), `@help` help (1), `@quit` quit (1) |
| A view showing an error | `@refresh` try again (1), `@view.chats` chats (1), `@subview.prev`/`@subview.next` views (2), `@palette` commands (1), `@help` help (1), `@quit` quit (1) |
| The c list | `j/k` move (1), `@open` open chat (1), `@overlay.close` close (1), `@help` help (1) |
| Order menu (Stats) | unchanged from "Order menu" |

`@subview.prev`/`@subview.next` print as one hint "{ }"; in Apps, which has no sub-views, the side detail and error rows show `@view.prev`/`@view.next` as "[ ]" instead; `@agents.narrower`/`@agents.wider` as "< >", the way "j/k" prints today.

### 7.4 Focus modes and keys (round 2: plan 3.8, `verdicts/tie-breaker-2.md`, binding)

Three modes:
- **Browse**: a list, the transcript or the agent pane has focus; single keys act.
- **Typing**: the message box, a list filter or the palette filter has focus. Every printable key types. Only the actions in a `typing/…` or `any/any` scope and the reserved keys act.
- **Overlay**: picker or help.

Two kinds of keys. **Actions** are tec-h's own: registered, rebindable in the keys file (7.10), listed in help, the palette and `tec-h keys`. **Reserved keys** are the components' built-in keys: they stay in the components' KeyMaps, are listed read-only as "built in", and cannot be rebound. When a key matches an action in the current (mode, panel), the action runs and the component never sees the key. `esc` never quits; `quit` is `q` in browse lists only; `ctrl+c` quits anywhere.

The designer confirms the plan 3.8 defaults unchanged (round 2). These tables equal plan 3.8 key for key and scope for scope (checked by script on 2026-12-09 in the Panels round, against that round's 39 actions, 7 reserved rows, 0 differences; `research/keys-check.py`: 0 invalid, 0 conflicts). The all-machines task adds `order.menu` and the seven `picker.*` actions and widens `back` and `list.Filter` (plan r8 Appendix K): 47 actions. Group and text are this design's: help groups actions by Group in the order Move, Chat, Agents, Machines and view, Open elsewhere, App; the palette shows the text and matches on text, ID and group.

**Actions**

| Action | Keys | Scopes | Group | Text (help, palette) | Palette |
|---|---|---|---|---|---|
| `focus.next` | `tab` | browse/any, typing/box | Move | Next panel | yes |
| `focus.prev` | `shift+tab` | browse/any, typing/box | Move | Previous panel | yes |
| `focus.1` | `1` | browse/any | Move | Machine panel | yes |
| `focus.2` | `2` | browse/any | Move | Projects panel | yes |
| `focus.3` | `3` | browse/any | Move | Chats panel | yes |
| `focus.4` | `4` | browse/any | Move | Transcript | yes |
| `focus.5` | `5` | browse/any | Move | Message box | yes |
| `focus.alt.1` | `alt+1` | any/any | Move | Machine panel, from anywhere | no |
| `focus.alt.2` | `alt+2` | any/any | Move | Projects panel, from anywhere | no |
| `focus.alt.3` | `alt+3` | any/any | Move | Chats panel, from anywhere | no |
| `focus.alt.4` | `alt+4` | any/any | Move | Transcript, from anywhere | no |
| `focus.alt.5` | `alt+5` | any/any | Move | Message box, from anywhere | no |
| `open` | `enter` | browse/machine, browse/projects, browse/chats, overlay/picker, browse/git, browse/stats, browse/apps | Move | Open the selected row | yes |
| `back` | `esc` | browse/machine, browse/projects, browse/chats, browse/agents, browse/transcript, browse/git, browse/stats, browse/apps | Move | Clear filter, or go back | yes |
| `machine.up` | `k`, `up` | browse/machine | Move | Machine cursor up | no |
| `machine.down` | `j`, `down` | browse/machine | Move | Machine cursor down | no |
| `transcript.top` | `g`, `home` | browse/transcript | Move | Transcript top | no |
| `transcript.bottom` | `G`, `end` | browse/transcript | Move | Transcript bottom | no |
| `box.leave` | `esc` | typing/box, typing/branch | Move | Leave the message box | yes |
| `chat.send` | `enter` | typing/box | Chat | Send the message | yes |
| `box.focus` | `i` | browse/transcript | Chat | Type a message | yes |
| `marker.next` | `)` | browse/transcript | Chat | Select the next agent or run marker | yes |
| `marker.prev` | `(` | browse/transcript | Chat | Select the previous marker | yes |
| `marker.open` | `enter` | browse/transcript | Chat | Open the selected agent marker's chat | yes |
| `chat.new` | `n` | browse/any | Chat | New chat in this project | yes |
| `worktree.new` | `B` | browse/any | Chat | New chat in a worktree | yes |
| `branch.next` | `enter` | typing/branch | Chat | Use this branch, then write the message | no |
| `model.pick` | `M` | browse/any | Chat | Model for new chats | yes |
| `chats.settled` | `s` | browse/any | Chat | Show or hide settled chats | yes |
| `order.menu` | `o` | browse/chats, browse/agents, browse/stats | Chat | Order and filter this list | yes |
| `picker.column` | `tab` | overlay/picker | Chat | Next picker column or menu group | no |
| `picker.column.prev` | `shift+tab` | overlay/picker | Chat | Previous picker column or menu group | no |
| `picker.favorite` | `1`-`9` | overlay/picker | Chat | Choose a model by its number (1-9) | no |
| `picker.star` | `*` | overlay/picker | Chat | Add or remove a favorite | no |
| `picker.fast` | `F` | overlay/picker | Chat | Standard or Fast | no |
| `picker.ultracode` | `U` | overlay/picker | Chat | Ultracode on or off | no |
| `picker.update` | `T` | overlay/picker | Chat | Update T3 on this machine | no |
| `request.answer` | `R` | browse/any | Chat | Answer the waiting question | yes |
| `request.toggle` | `space` | overlay/picker | Chat | Pick or unpick an option | no |
| `guard.stop` | `K` | browse/chats, browse/agents, browse/transcript | Chat | Stop a chat's runaway process | yes |
| `control.fallback` | - | browse/any | Chat | Fallback | yes |
| `control.rules` | - | browse/any | Chat | Confirm rules.json | yes |
| `control.modes` | - | browse/any | Chat | Modes for this chat | yes |
| `run.stop` | `x` | browse/transcript, browse/chats | Chat | Stop this run | yes |
| `slash.next` | `down` | typing/slash | Chat | Next / command | no |
| `slash.prev` | `up` | typing/slash | Chat | Previous / command | no |
| `slash.pick` | `tab` `enter` | typing/slash | Chat | Put the / command in the box | no |
| `slash.close` | `esc` | typing/slash | Chat | Close the / menu, keep the text | no |
| `slash.open` | - | browse/any, typing/box | Chat | Slash commands | yes |
| `agents.toggle` | `a` | browse/any | Agents | Show or hide agents | yes |
| `agents.expand` | `l`, `right` | browse/agents | Agents | Expand agent | yes |
| `agents.collapse` | `h`, `left` | browse/agents | Agents | Collapse agent | yes |
| `agents.open` | `enter` | browse/agents | Agents | Read an agent's thread | yes |
| `agents.wider` | `>` | browse/any | Agents | Agent pane or side detail wider | yes |
| `agents.narrower` | `<` | browse/any | Agents | Agent pane or side detail narrower | yes |
| `machine.next` | `m` | browse/any | Machines and view | Next machine | yes |
| `refresh` | `r` | browse/any | Machines and view | Refresh | yes |
| `sidebar.toggle` | `z` | browse/any | Machines and view | Hide or show the sidebar | yes |
| `view.live` | `L` | browse/any | Machines and view | Live info on or off | yes |
| `view.waiting` | `W` | browse/any | Machines and view | Waiting details on or off | yes |
| `view.motion` | `N` | browse/any | Machines and view | Animation on or off | yes |
| `view.spinner` | - | browse/any | Machines and view | Pick the loading animation | yes |
| `view.full` | `E` | browse/machine, browse/projects, browse/chats, browse/agents, browse/transcript | Machines and view | Show the selected item's full text under its list; closes on move | yes |
| `usage.open` | `ctrl+u` | browse/machine, browse/projects, browse/chats, browse/agents, browse/transcript | Machines and view | Usage of each subscription | yes |
| `view.chats` | `!` | browse/any | Views | Chats view | yes |
| `view.git` | `@` | browse/any | Views | Git: commits, branches and PRs | yes |
| `view.stats` | `#` | browse/any | Views | Stats: tokens and cost~ | yes |
| `view.apps` | `$` | browse/any | Views | Apps: what is connected | yes |
| `view.kit` | `%` | browse/any | Views | Kit: what is loaded, Context saver, History | yes |
| `view.next` | `]` | browse/any | Views | Next view | yes |
| `view.prev` | `[` | browse/any | Views | Previous view | yes |
| `view.bar` | `T` | browse/any | Views | Pin or unpin the tab bar | yes |
| `subview.next` | `}` | browse/git, browse/stats, browse/kit | Views | Next sub-view | yes |
| `subview.prev` | `{` | browse/git, browse/stats, browse/kit | Views | Previous sub-view | yes |
| `kit.fallback` | `f` | browse/kit | Views | Fallback settings, from Kit | no |
| `kit.modes` | `m` | browse/kit | Views | Mode picker, from Kit | no |
| `kit.account` | `a` | browse/kit | Views | Next account in Kit | no |
| `detail.side` | `e` | browse/git, browse/stats, browse/apps | Views | Side detail on or off | yes |
| `stats.rows` | `S` | browse/any | Views | Token column on or off | yes |
| `stats.agents` | `A` | browse/stats | Views | Sub-agents on or off | yes |
| `git.chat` | `c` | browse/git | Git | Open the chat that made it | yes |
| `git.copy` | `y` | browse/git | Git | Copy the full commit hash | yes |
| `worktree.remove` | `D` | browse/git | Git | Remove the selected branch's worktree | no |
| `ghostty.split` | `v` | browse/any | Open elsewhere | Open chat in a right split | yes |
| `ghostty.tab` | `t` | browse/any | Open elsewhere | Open chat in a new tab | yes |
| `ghostty.down` | `V` | browse/any | Open elsewhere | Open chat in a split below | yes |
| `ghostty.place` | `P` | browse/any | Open elsewhere | Choose where to open the chat | yes |
| `web.open` | `w` | browse/any, overlay/picker | Open elsewhere | Open in the web app | yes |
| `palette` | `ctrl+p` | any/any | App | Open or close commands | yes |
| `palette.run` | `enter` | typing/palette | App | Run the selected command | yes |
| `palette.up` | `up` | typing/palette | App | Command cursor up | no |
| `palette.down` | `down` | typing/palette | App | Command cursor down | no |
| `help` | `?` | browse/any, overlay/any | App | Keys and help | yes |
| `overlay.close` | `esc` | overlay/picker, overlay/help, typing/palette | App | Clear filter, or close | yes |
| `quit` | `q` | browse/machine, browse/projects, browse/chats, browse/git, browse/stats, browse/apps | App | Quit | yes |
| `quit.force` | `ctrl+c` | any/any | App | Quit now | yes |
| `keys.edit` | `enter` | overlay/help | App | Change the selected key | yes |
| `keys.reset` | `backspace` | overlay/help | App | Put back the default key | yes |

**Reserved keys**, one line per `keys.Reserved` entry (4.3), grouped under the plan 3.8 reserved-table rows (58 entries). Help shows them after the actions under "Lists", "Scroll" and "Editing", each heading marked "built in, cannot be rebound".



**list browse (projects, chats, picker, the views' lists)** (browse/projects, browse/chats, overlay/picker, browse/git, browse/stats, browse/apps)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `list.CursorUp` | `up`, `k` | Lists, built in | Up |
| `list.CursorDown` | `down`, `j` | Lists, built in | Down |
| `list.PrevPage` | `left`, `h`, `pgup`, `b`, `u` | Lists, built in | Previous page |
| `list.NextPage` | `right`, `l`, `pgdown`, `f`, `d` | Lists, built in | Next page |
| `list.GoToStart` | `home`, `g` | Lists, built in | Go to start |
| `list.GoToEnd` | `end`, `G` | Lists, built in | Go to end |

**list Filter** (browse/projects, browse/chats, browse/agents, overlay/picker, browse/git, browse/stats, browse/apps; chats and agents added in the all-machines task, the views in git-stats)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `list.Filter` | `/` | Lists, built in | Filter |

**list browse (agents pane)** (browse/agents)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `list.CursorUp` | `up`, `k` | Lists, built in | Up |
| `list.CursorDown` | `down`, `j` | Lists, built in | Down |
| `list.PrevPage` | `pgup`, `b`, `u` | Lists, built in | Previous page |
| `list.NextPage` | `pgdown`, `f`, `d` | Lists, built in | Next page |
| `list.GoToStart` | `home`, `g` | Lists, built in | Go to start |
| `list.GoToEnd` | `end`, `G` | Lists, built in | Go to end |

**list filtering** (typing/filter)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `list.CancelWhileFiltering` | `esc` | Lists, built in | Clear the filter |
| `list.AcceptWhileFiltering` | `enter`, `tab`, `shift+tab`, `ctrl+k`, `up`, `ctrl+j`, `down` | Lists, built in | Keep the filter |

**viewport (transcript, help, the Diff)** (browse/transcript, overlay/help, browse/git)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `viewport.PageDown` | `pgdown`, `space`, `f` | Scroll, built in | Page down |
| `viewport.PageUp` | `pgup`, `b` | Scroll, built in | Page up |
| `viewport.HalfPageUp` | `u` | Scroll, built in | Half page up |
| `viewport.HalfPageDown` | `d`, `ctrl+d` | Scroll, built in | Half page down |
| `viewport.Up` | `up`, `k` | Scroll, built in | Up |
| `viewport.Down` | `down`, `j` | Scroll, built in | Down |
| `viewport.Left` | `left`, `h` | Scroll, built in | Scroll left |
| `viewport.Right` | `right`, `l` | Scroll, built in | Scroll right |

**textinput** (typing/filter, typing/palette, typing/branch)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `textinput.CharacterForward` | `right`, `ctrl+f` | Editing, built in | Character forward |
| `textinput.CharacterBackward` | `left`, `ctrl+b` | Editing, built in | Character back |
| `textinput.WordForward` | `alt+right`, `ctrl+right`, `alt+f` | Editing, built in | Word forward |
| `textinput.WordBackward` | `alt+left`, `ctrl+left`, `alt+b` | Editing, built in | Word back |
| `textinput.DeleteWordBackward` | `alt+backspace`, `ctrl+w` | Editing, built in | Delete word back |
| `textinput.DeleteWordForward` | `alt+delete`, `alt+d` | Editing, built in | Delete word forward |
| `textinput.DeleteAfterCursor` | `ctrl+k` | Editing, built in | Delete after cursor |
| `textinput.DeleteBeforeCursor` | `ctrl+u` | Editing, built in | Delete before cursor |
| `textinput.DeleteCharacterBackward` | `backspace`, `ctrl+h` | Editing, built in | Delete character back |
| `textinput.DeleteCharacterForward` | `delete`, `ctrl+d` | Editing, built in | Delete character |
| `textinput.LineStart` | `home`, `ctrl+a` | Editing, built in | Line start |
| `textinput.LineEnd` | `end`, `ctrl+e` | Editing, built in | Line end |
| `textinput.Paste` | `ctrl+v` | Editing, built in | Paste |

**textarea** (typing/box)

| Name | Keys | Help group | Text |
|---|---|---|---|
| `textarea.CharacterForward` | `right`, `ctrl+f` | Editing, built in | Character forward |
| `textarea.CharacterBackward` | `left`, `ctrl+b` | Editing, built in | Character back |
| `textarea.WordForward` | `alt+right`, `alt+f` | Editing, built in | Word forward |
| `textarea.WordBackward` | `alt+left`, `alt+b` | Editing, built in | Word back |
| `textarea.LineNext` | `down`, `ctrl+n` | Editing, built in | Next line |
| `textarea.LinePrevious` | `up` | Editing, built in | Previous line |
| `textarea.DeleteWordBackward` | `alt+backspace`, `ctrl+w` | Editing, built in | Delete word back |
| `textarea.DeleteWordForward` | `alt+delete`, `alt+d` | Editing, built in | Delete word forward |
| `textarea.DeleteAfterCursor` | `ctrl+k` | Editing, built in | Delete after cursor |
| `textarea.DeleteBeforeCursor` | `ctrl+u` | Editing, built in | Delete before cursor |
| `textarea.InsertNewline` | `ctrl+j`, `alt+enter` | Editing, built in | New line |
| `textarea.DeleteCharacterBackward` | `backspace`, `ctrl+h` | Editing, built in | Delete character back |
| `textarea.DeleteCharacterForward` | `delete`, `ctrl+d` | Editing, built in | Delete character |
| `textarea.LineStart` | `home`, `ctrl+a` | Editing, built in | Line start |
| `textarea.LineEnd` | `end`, `ctrl+e` | Editing, built in | Line end |
| `textarea.Paste` | `ctrl+v` | Editing, built in | Paste |
| `textarea.InputBegin` | `alt+<`, `ctrl+home` | Editing, built in | Start of message |
| `textarea.InputEnd` | `alt+>`, `ctrl+end` | Editing, built in | End of message |
| `textarea.CapitalizeWordForward` | `alt+c` | Editing, built in | Capitalize word |
| `textarea.LowercaseWordForward` | `alt+l` | Editing, built in | Lowercase word |
| `textarea.UppercaseWordForward` | `alt+u` | Editing, built in | Uppercase word |
| `textarea.TransposeCharacterBackward` | `ctrl+t` | Editing, built in | Swap characters |


**Component KeyMap edits** (plan 3.8, in `componentKeyMaps()`; every removal is `Unbind()`): textarea `LinePrevious` = `up`, `InsertNewline` = `ctrl+j`, `alt+enter`; textinput suggestion bindings removed; every list loses `Quit`, `ForceQuit`, `ShowFullHelp`, `CloseFullHelp`; projects and picker lists lose `ClearFilter`; the agents list pages with `pgup b u` / `pgdown f d` only; the palette list loses `AcceptWhileFiltering` and `CancelWhileFiltering`.

**Where, in help:** a scope is shown by its panel name (unique per mode): `browse/any` "browsing", `overlay/any` "overlays", `any/any` "anywhere", machine + projects + chats together "lists"; the views' panels print as "git", "stats", "apps", so `open` reads "lists, picker, git, stats, apps". Keys are shown by their Bubble Tea name; `" "` is shown as "space". Help groups the git-stats actions under "Views" and "Git", after "Machines and view".

Focus order:
- Expanded: `tab` cycles 1 → 2 → 3 → 4 → 5.
- Collapsed: `tab` cycles 4 ↔ 5.
- Swapped: `tab` cycles 1 → 2 → 3.
- Start: the Chats panel, first chat selected. Opened by id: the box.
- With the agent pane shown: Machine → Projects → Chats → Transcript → agents → Box (`focus.prev` the reverse); hidden panels and a replaced transcript are skipped. The pane has no number key.
- With a view shown (Git, Stats, Apps, 7.14): Machine → Projects → Chats → the view; the view stands where the transcript stands, so `4` focuses it, and `5` returns to the Chats view with the box focused.

### 7.5 Behaviour the screens fix

- Switching machine keeps the open chat in the chat pane, and the status bar keeps describing it, until a chat on the new machine is opened. An unreachable machine stays listed with `✕`. Rejected labels stay listed (manager decision, `channels/t3c-build.md`).
- A failed `Show` on the open chat keeps the last window, marks the header stale and keeps polling at that machine's interval.
- Paths: fish-style shortening (middle folders to their first letter, dot folders to two characters), then cut at the start with `…`. This refines §5 truncation: a start-cut leaves both GAMMA rows as `…/GAMMA` at 80 columns; fish-style gives `~/W/G/GAMMA` and `~/GAMMA`.
- An unknown `Thread.Status` shows `○` `muted` with the raw word.
- All machines (7.12): an unreachable machine's projects leave the list and the line under the list says so; the other machine keeps working. New chat, the picker, Ghostty, web and the agent pane use the selected project's or open chat's machine; the choice of model, level, Fast and Ultracode is kept per machine.
- Order, Show and the text filter apply at once and are kept in `~/.config/tec-h/state.json` with `agentPanePct` (one atomic write of the whole file); a filtered list always says so in its bottom label.
- Plan 3.2's chat row (status, title, model, open PRs, last active): model and PRs show only on wide rows (SW ≥ 60); at SW 32 the row is status, title, last active.

### 7.6 New in phase 1.3 (round 1)

- Glyphs: `›` (prompt; unfocused selected row), `+` (new chat header), `spinner.MiniDot` frames (`⠋⠙⠹…`), `◌ sent` (plan 3.4 rule 5, `muted`).
- Token changes: `border` values (§2) for 3:1; `raised` and the provider colours are no longer used.
- Rules: `z` and the 80-column threshold; fish-style paths; the three focus modes.
- The review pages' own chrome (Inter, `#000`/`#fcfcfc` page grounds, `#111`/`#fff` cards, `#2a2a2a`/`#e4e4e7` hairlines) styles the Artifact around the terminals and is outside the tec-h token set. Every colour inside a terminal frame is a token from §1-2.

### 7.7 Agent pane (round 2, plan 3.11; owner: "the model tree on a task, with their roles, work time, ETA, task and yerarchi")

| Rule | Value |
|---|---|
| Open | `agents.toggle` (`a`): from another panel opens the pane and focuses it (or only focuses it); from inside it closes it, focus to the transcript |
| Split, W ≥ 120 | the pane sits right of the transcript, width `clamp(floor(CW × pct / 100), 44, CW − 36)` (see Width); the message box stays full CW under both (`lipgloss.JoinHorizontal`, then `JoinVertical` with the box) |
| Narrow, W < 120 | the pane takes the transcript's place, full CW |
| Width (owner: "Make that width variable and changeable by the user") | `pct` is the user's: default 40, range 25-70, step 5. `agents.wider` (`>`) and `agents.narrower` (`<`), browse/any, rebindable like every action; while the pane is closed they show "agent pane is closed". Each change shows the status message "agents 45%" (`fg`); at a limit "agent pane at 70%" (or 25%) and nothing changes. **Minimums win over pct:** the pane never goes under 44 columns (plan 3.11) and the transcript never under 36 (new: the chat header's kept run state plus an 8-cell model needs 32 content cells); when a minimum holds the width, the message says "agents 25%, held at 44 columns (minimum)" and pct is kept for a wider window. The narrow layout ignores pct. Saved in `~/.config/tec-h/state.json` as `{"agentPanePct": 40}` (plan 3.11: atomic write, 0600; bad or missing file = 40), never in the keys file. Frames: `ag-w55`, `ag-w25` at 200 × 50 |
| Frame | `RoundedBorder`, `border` / `primary` focused; title "[a] Agents  N, M running" (", M running" only when M > 0); bottom label "R of N" when rows are hidden |
| Header row | `muted`, aligned to the columns: "status" (cw ≥ 72), "task, role", "model" (cw ≥ 48), "work", "ETA" |
| Rows | a `list.Model` set up as the Chats list (filtering off, delegate height 1, spacing 0), agents KeyMap edit; rows = pane height − 6; scrolls to keep the selection in view |
| Row columns | gutter 1 (`›` when unfocused) · status glyph + space 2 · status word 12 (cw ≥ 72) · tree lines, 3 cells per level below the first (`│  ` or 3 spaces, then `├─` or `└─`) · node mark 1 (`▾` open, `▸` folded, `─` leaf) · space · task and role (flex) · model 11 (cw ≥ 48) · work 5 right · ETA 11 right · space 1. The status glyph sits left of the tree so it stays in one column at every depth |
| Task and role | `BoardID` (`fg`) + " " + `Role` (`muted`); no BoardID: `Title` (`fg`) + " " + (`Role` or "agent") (`muted`); cut at the end with `…` |
| Model | `Agent.Model` minus `claude-` (§4), `muted` |
| Work | `WorkTime`: `48s`, `12m`, `1h05`; 10 h and over whole hours `10h` (fits 4 cells; `~late 10h` fits the ETA column); `muted`; running agents tick every second between polls |
| ETA | board `15:30` (`fg`); history `~15:30` (`muted`); a running agent past it `late 12m` / `~late 12m` (`warning`, ticks every second); completed, or no ETA: blank |
| Tree lines | `border` token (3.16:1 / 4.71:1); node marks `fg` (`border` for a leaf) |
| Detail area | fixed 3 rows at the pane bottom: a `├─┤` rule in the frame colour, then line 1: `BoardID` bold + " " + `Role` (`muted`, in full, since narrow rows cut it) + "  " + `Goal` (no BoardID: `Title` bold, then `Goal` if any), `fg`; line 2: status glyph and word (status token), "  " + `Provider · Model` (`muted`), then "  " + `Progress` while running (`fg`). Each line cut at the end with `…`. Line 2 carries the status word and model that the narrow rows leave out, and the provider, shown nowhere else |
| Open an agent | `agents.open` (`enter`). Split: the agent's thread fills the transcript, the pane stays with `›` on the row, focus to the transcript; `back` returns to the chat. Narrow: the thread takes the tree's place, focused; `back` returns to the tree on the same row |
| Agent thread | read-only: user messages are labelled "parent"; the box shows "read-only: agent thread"; `chat.send` shows "agent threads are read-only" (`warning`) in the status bar |
| Messages | error or no `AgentReader`: "Agent tree unavailable." (`error`) / the reason, e.g. "devbox answered: unknown verb agents" (`muted`) / "devbox runs an older tec-h. Install the new one there; this pane tries again every 10 s." (`fg`); the machine stays reachable. Empty: "No agents in this chat yet." (`fg`) / "Agents it starts show here as a tree." (`muted`). Loading: "●∙∙ Loading agents…" (`muted`). Both drawn at 80 × 24 and 200 × 50 |

Drawn (design page): 200 × 50 split with this chat's 24 real agents (hero), 80 × 24 narrow before and after `agents.open`, 200 × 50 split with an agent thread open, depth 3 with every status and ETA kind (sample tree), a folded node in the 44-cell pane, a real tree with no pipeline briefs, and the unavailable state.

### 7.8 Command palette (round 2, plan 3.10)

| Rule | Value |
|---|---|
| Open | `palette` (`ctrl+p`) from any mode, typing included; it never sends the box text |
| Box | `lipgloss.Place` centred over a blank body (status bar and key row stay); width `min(72, W − 4)`, height `min(body − 2, 35)`, fixed while filtering; `border` `primary`; title "Commands"; bottom label "33 commands", "17 of 33 commands" when rows are hidden, or "N of 33" with a filter |
| Filter line | first row: `› ` + the `FilterInput` view, cursor `primary` |
| Entries | `Actions()` with `Command: true` (34 since `order.menu`), in help order; a `list.Model` kept in the filtering state, palette KeyMap edit |
| Row | 1 space · text (flex, `fg`) · " " + ID (17, `muted`) · " " + keys in effect joined by `/` (11, right, `fg` bold) · 1 space; first match selected (`primary`, `on-primary`) |
| Matching | bubbles list's fuzzy filter (letters in order, any case) on `text + " " + ID + " " + group`. "ghost" gives exactly `ghostty.split` and `ghostty.tab` (checked on the page with the same rule) |
| No match | in the list area: `No command matches "zzz".` (`fg`) / "backspace edits the filter, esc closes." (`muted`) |
| Run | `palette.run` (`enter`) runs the action as its key would; not valid here: "not available here" in the status bar |

### 7.9 Help (round 2, plan 3.9)

| Rule | Value |
|---|---|
| Box | `viewport.Model` in a `RoundedBorder` box, width `min(W − 4, 100)`, full body height, `lipgloss.Place` centred over a blank body; title "Keys and help"; bottom label "last line shown/total" (`20/120`) |
| Content | keys-file problems first (if any): "Keys file: N problems" (`warning`) + "  ~/.config/tec-h/keys" (`muted`), then one item per problem: "line N" (8 cells, `muted`) and the text (`fg`), wrapped with a hanging indent. Then the action groups (Move, Chat, Agents, Machines and view, Open elsewhere, App), then "Lists", "Scroll", "Editing", each with "  built in, cannot be rebound" (`muted`). A blank line between groups |
| Row | keys 18 (`fg` bold; joined with ", ", wrapped at ", " onto extra rows when longer) · space · text (flex, `fg`) · space · where (`min(23, cw − 30)`, right, `muted`; 7.4) |
| Size | 47 actions + 58 reserved entries + headings: 133 lines at 80 columns with no keys file (was 122 with 39 actions before the all-machines task; three action texts now wrap under themselves instead of being cut), 137 with the 3-problem keys file of the `keys-help-80` frame (problem lines wrap, so the count depends on width) |
| Keys | the viewport's own keys (reserved in overlay/help); `help` and `overlay.close` close it |

### 7.10 Keys file (round 2, plan 4.3)

- `~/.config/tec-h/keys` (or `$XDG_CONFIG_HOME/tec-h/keys`). Good lines apply; each bad line is listed and ignored.
- At start, a file with problems shows the status message "keys file: N problems, ? to see" (`warning`) once; help lists them on top (7.9). `tec-h keys` prints them after the bindings.
- Every key shown anywhere (key row, help, palette) is the key in effect after the file.
- Problem texts (4.3 wording): "`k` in <mode/panel> now runs <action>; <reserved name> no longer gets it"; "<Name>: built-in key, cannot be rebound"; "ctrl+i is not a key name: a terminal sends it as tab"; "<word>: unknown action"; "`k` moved from <a> to <b>".
- Drawn with this sample file: `agents.toggle = ctrl+t`, `sidebar.toggle = space`, `textarea.DeleteAfterCursor = ctrl+y`, `web.open = ctrl+i`, `agent.toggle = A` (lines 2-6): 4 problems, `ctrl+t` and `space` in effect.

### 7.11 New in design round 2, with reasons

- Font request 2 and the page's grid check (§5): the owner's screenshot showed glyph fallback, not a layout bug.
- Glyphs `▸ ▾ └ ∙`; `spinner.Points` replaces `spinner.MiniDot`; `┌ ┐ ┘ ┬ ┴` dropped (§5).
- Status `cancelled` and the agent-row word "waiting" (§3).
- Agent rows carry the Board ID (plan 3.11 names role but not board ID: six plan-checker rows differ only by it) and put the status glyph left of the tree (7.7).
- Detail line 2 always shows status word, provider · model and, while running, the progress (plan 3.11 shows only the progress) (7.7).
- "parent" as the user label in an agent thread (7.3).
- A header row in the agent pane: bare `12m` and `~18:05` need a label once (7.7).
- `├─┤` rules take the frame colour (7.3).
- Key rows add `ctrl+p commands` (priority 2; 1 in the Chats, Projects and Machine rows) and `a agents`; all keys come from the actions in effect (7.3).
- Help groups and texts for all 39 actions and 58 reserved entries (7.4).
- All-machines task (round 3), every item with its reason: see 7.12, last list.

### 7.12 All machines, order and filter, model picker (all-machines task, plan r8 S1)

Owner: "I want to select both, to have all the chats"; "have an option to select one, both are selected by default"; "filter and reorder chats/agents to have the running ones first, then the rest of them, or last, or see only the running ones"; "press o and then having options to order and how to order them"; "more like the t3 one, where I can chose from the providers I have whatever model and whatever reasoning … with a way of having saved/favorites". Every state is drawn at 80 × 24 and 200 × 50 on the all-machines design Artifact, source `.pipeline/2026-12-09-t3c-all-machines/research/design/t3c-all-machines-design.html` (40 states, 81 frames, grid check passing). No colour, font or glyph is added.

**All machines (D1-D5)**

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| All row | Machine panel row (7.3) | row 0 with 2+ machines, "All machines"; selected at start unless opened by id; glyph `●` while any machine is reachable, else `✕`; right text "N machines" only when SW ≥ 60 (like "reachable") | as machine rows |
| Full note in All | note lines (7.3) | Machine focused, All selected, cursor on an unreachable machine: its `Note` under the rows, wrapped to cw − 1, up to 3 lines | `muted` |
| Project row in All | `projRow` | machine label in its own column, width min(8, longest label), cut with `…`. SW ≥ 60: title 21 · path (flex) · tag · count 4 · age 5. SW < 60: title 10 · path (flex, ≥ 8) · tag; the count gives way | tag `muted` |
| Line under the list | `msgLines` | unreachable: "devbox is unreachable." (`error`) + " Press r to try again." (`fg`), one line when it fits, else two; loading: "●∙∙ Loading devbox projects…" (`muted`). The list takes `SetHeight(rows − lines)`; Projects panel cap = max(3 + lines, (body − machine)/2 − 2) | as listed |
| Status bar | 7.1 | machine = open chat's, else loaded project's; no project and no chat in All: "All machines" and no new: field | `fg` bold |

**Order and filter (OF.1-OF.5)**

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| Menu | picker overlay (`ovPicker`), three `list.Model` groups | title "Order and filter chats" / "… agents"; groups Order by, Direction, Show, a blank row between; box min(36, area − 4) wide, centred in the chat pane area (Chats; agent pane below 120 columns) or the transcript area (agent pane, split, so the tree stays in view); area cleared. Direction per order: Running first / last, Newest / Oldest first, Longest / Shortest first, A to Z / Z to A; Tree shows "Tree has no direction" and `picker.column` skips it. Show rows carry the count that choice leaves (settled rule and text applied) | border `primary`; cursor group heading `fg` bold, others `muted`; choice `fg`; count `muted`; `✓` `fg` bold on the current choice; cursor row `primary` + `on-primary` |
| Text filter line | the Projects filter line (7.3) | first body row "/ " + `FilterInput.View()`; chats match the title; agents match title + role + board ID; keeps the order; `back` clears a kept filter | as 7.3 |
| Bottom label | give-way (7.1) | count, summary ("running only, title, A to Z"; "work time, longest first"), settled | `muted` |
| Agent pane, flat | 7.7 rows | order ≠ Tree, Show ≠ All or a text filter: no tree lines, no node mark; columns otherwise as 7.7; title keeps the totals | as 7.7 |
| Empty result | `msgLines` | "No chats match Running only." / "No chats match "zzz"." / "No agents match Waiting for me and "lint"."; then "Press o to change Show.", "Press esc to clear the text." or "Press esc to clear the text, or o to change Show." | `fg`, then `muted` |
| state.json notice | status message, once at start | "state.json unreadable, using default order and pane width" | `warning` |

**Model picker (S2-MP)**

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| Box | placed like the palette (7.8): `lipgloss.Place` over a blank body | width min(W − 4, 100), height min(body − 2, 20); title "Model for new chats on <machine>"; bottom label "11 favorites", "8 models", "15 of 16 models" (rows hidden), "M of T" (searching) | border `primary` |
| Row 0 | plain lipgloss | "Providers" over the rail; search line over the models ("/ Search models" `muted`, or "/ " + `FilterInput.View()`); "Reasoning" + the cursor model's name minus "Claude " (right, `muted`) | focused column heading `fg` bold, others `muted` |
| Rail | `list.Model`, width 16 (box < 96) or 26 | "Favorites", then providers in rail order ("All models" in place of "Favorites" when the catalog has providers and no favorites, as on tec-h's own entry: it lists every model, `1`-`9` pick its rows 1-9, and the label under the list reads "N models"); names per §4; equal display names: "name · instance id" in a box 96 columns or wider, the instance id alone below 96 (so `TestPickerSameNameProviders` asserts the long form at 200 × 50 and the id form at 80 × 24); cache status error or warning adds " ✕" at the right | name `fg`; `✕` `error` / `warning` |
| Models | `list.Model` with its own filter | Favorites: `1`-`9` on rows 1-9, model name, provider (12), `✓` on the current choice; a provider: model name, " *" on a favorite, `✓` | name `fg`, provider `muted`, number / `*` / `✓` `fg` bold |
| Reasoning | `list.Model`, width 19 (box < 96) or 22 | levels of the cursor model, " default" after the default (the descriptor's `currentValue` when it is an option, else `isDefault`, else none: Hermes DeepSeek medium, Antigravity gemini-3.8-flash High, Adastrion SmartModel default), `✓` on the level that will be used; none: "No reasoning levels for this model."; machine without `Options`: all `muted`, no `✓`, no cursor, skipped by `picker.column` | level `fg`, default `muted` |
| Bottom row | give-way under a `├─┤` rule (7.1 table) | F only for models with Fast (boolean `fastMode`, or a `serviceTier` option with id `fast` or label `Fast`; every Codex model today), U only for models with a boolean `ultracode`; "Access: set by T3" (MP1 A); devbox: "needs a newer T3 on devbox" + "T send agent to update" (MP2); confirm "Start an agent on devbox that updates T3 to v0.1.11? T again to start, esc to cancel", short "Update T3 on devbox to v0.1.11 with an agent? T starts, esc cancels". tec-h's own entry has nothing for this row: the row and its rule are left out and the model list takes both rows; the cursor model's row above it names the provider once when the provider's name is its id ("Default model  claude  default"; T3 keeps "Claude · claudeAgent") | as 7.1 |
| Messages | box body lines | "●∙∙ Loading models on devbox…" (`muted`); "Model list unavailable." (`error`) / "devbox answered: unknown verb catalog" (`muted`) / "devbox runs an older tec-h. Install the new one there." (`fg`); "No model matches "zzz"." (`fg`) / "backspace edits the search, esc clears it." (`muted`) | as listed |
| Star messages | status message | "Claude Opus 5 added to favorites" / "… removed from favorites" (`fg`); "Couldn't star: settings.json kept changing; try again" (`error`) | as listed |
| new: field, new-chat header | 7.1 | "claudeAgent · opus-5-5 · high · fast · ultracode": level id only when the model has a reasoning column and the machine has `Options` | as 7.1 |

**New in this task, with reasons**
- All row: D1. Its right text only on wide rows, like "reachable", so the narrow row stays readable.
- Machine tag column: D2 ("each row shows its machine"). At SW 32 the count gives way, because the tag is what tells devbox's GAMMA from this Mac's; the path still separates the two Mac GAMMAs.
- Note of an unreachable machine under the rows in All: the Projects body no longer carries it there.
- Order menu in the picker overlay (no new scope), `✓` for the current choice as T3's pickers do, and Show counts, which QA A27 compares with `t3 thread list`.
- Bottom-label summary: a filtered list must never look like the whole list. The settled field becomes plain so the bar keeps one flex field.
- Picker moved to a centred box: three columns need about 74 columns; the chat pane is 48 at 80 × 24.
- Display names inside the picker (§4): the owner's reference is T3's picker, and Claude (Max) and Claude (Third Subscription) are told apart by name.
- `*` marks a favorite in a provider's list (the key that toggles it); `✓` the current choice; " default" the default level, since the choice can differ from it. The Panels picker's "default" model mark is dropped: `✓` shows what new chats use.
- `✕` after a provider whose cache status is error or warning (Antigravity and Pi on this Mac).
- Level, fast and ultracode in the new: field and the new-chat header, so the start options stay visible after the picker closes.

### 7.13 Answer panel, waiting details, live info, motion, placement, usage (new)

Owner: "The input section on T3, where the user should answer should be a mechanism for tec-h also"; "to know when the agent is waiting, on what is it waiting, be able to throw subagents into another ghosttly window"; "animations, loading for waiting parts/working parts"; "see the usage screen for each subscription if I do ctrl+u"; "all menues should be toggled in order to not make it clutter". Every view below is off until its key turns it on (owner: "Off until I open them"), and is remembered in `state.json` `views {live, waiting, motion}`.

| Element | Reuses | Rule | Tokens | Keys |
|---|---|---|---|---|
| Answer panel | the picker overlay (`ovPicker`, overlay/picker), placed like the model picker (`lipgloss.Place` over a blank body); one `list.Model` per question, filtering off; a `textinput` for Other | box min(W − 4, 88) wide, height min(body − 2, rows of the tallest question + 2), fixed while the request is open. Title "Question from <chat title>" (+ " on <machine>" off this Mac), "Approval for …", "Secret for …". Row 0: header; right "N of M  one choice" / "choose any" (no "N of M" for one question). Question text wrapped, up to 3 lines, cut with `…`. Option row: gutter, `✓ ` (2) on a pick, label (flex); description row under it, indented 5, cut with `…`. "Other: type an answer" / "Other: <text>". After the last question: blank row, "Send answers"; right "N question(s) left" or "●∙∙ Sending…". Send error: "Couldn't send: <reason>" wrapped, then "Your picks are kept. enter tries again." Scrolls to keep the cursor row in view | border `primary`; title, header `fg` bold; question, labels `fg`; descriptions, counts `muted`; `✓` `fg` bold; cursor row `primary` + `on-primary`; Send answers `fg` bold when every question has an answer, else `muted`; error `error` | `request.answer` opens; `j/k` (built in); `open` picks (single: and moves on), focuses Other, or sends (on Send with a question left: jumps to it); `request.toggle` (multi); `picker.column` / `.prev` next / previous question; `overlay.close` closes, picks kept. Other focused: `scope()` = typing/filter; `enter` sets, `esc` drops |
| Answer panel, read-only | the same box | approval: tool bold + "read-only" (right), its input wrapped, blank, "tec-h answers questions only." (`muted`), "answer this in T3 (w)". secret: label bold + "read-only", reason wrapped, "tec-h never asks for a secret.", the same last line. Token path not approved (S0.U.F): the Send row reads "answer this in T3 (w)", at the Send row's inset, and `w` works there | as above; `w` `fg` bold | `web.open`, `overlay.close` |
| Waiting text, chat rows | Chats rowDelegate | `view.waiting`, chat waiting. Wide rows (SW ≥ 60): "asks: <header>" / "approval: <tool>" / "secret: <label>" in the PR + model columns (19 cells). Narrow: the short form (header alone, "approval", "secret") before the age, at most 11 cells, cut with `…`; the title gives way | `warning` | `view.waiting` |
| Waiting text, agent rows | agent pane rows (7.7) | the short form in the ETA column (11, left); detail line 2 adds the long form after the status word | `warning` | `view.waiting` |
| Pinned question | plain lipgloss lines under a `├─┤` rule at the bottom of [4]; the viewport loses the rows | "◆ asks: <header>" (+ "  1 of N"), the question in up to 2 lines, one line per option "  <label>  <description>", then "Press R to answer here, w in T3."; at most half the transcript height, else "  N more lines; R shows them all"; replaces the run notice while shown | header `warning`; question, labels `fg`; descriptions, note `muted`; `R`, `w` `fg` bold | `view.waiting` |
| Live columns, agent rows | agent pane rows (7.7) | `view.live`: "  <tool>" after the label in the flex column when 8 or more cells are left for it; new columns "last" 5 and "ctx" 5 (right) before work; below 72 content columns the model column gives way; header row adds "last", "ctx"; detail line 2 shows the tool in place of the progress text | `muted`; detail tool `fg` | `view.live` |
| Read-only pane | `tec-h <id> --machine <label> --project <path> --read-only` | starts collapsed, transcript focused; header "read-only"; box "read-only: agent thread"; key row: j/k scroll, G end, tab pane, ctrl+p commands, ? help, ctrl+c quit | as 7.3 | - |
| Motion | the existing spinner (`m.spin`, `spinner.Points`, FPS time.Second / 7 = 143 ms) | `view.motion`, one tick for the screen. Working rows: `●` on ticks 0-2, `∙` on tick 3 of every 4. Waiting rows: `◆` `warning` 4 ticks, `muted` 4 ticks. Header and status bar run state: the 3-cell Points frame in place of `●`. Rows change one cell; columns never move. The tick runs only while a load is in progress, or `view.motion` is on and a visible row works or waits. The loading line ("●∙∙ Loading agents…") runs the Points frames on the same tick, with motion on or off (as today). Idle (motion on, nothing visible works, waits or loads): no tick is scheduled and every glyph is static. Off: static glyphs, as today. Drawn: strip of 8 ticks + off + idle, and full frames for loading and idle | status tokens | `view.motion` |
| Placement picker | the picker overlay, box like the order menu | min(46, W − 4) wide, centred; title "Open in " + Opener.Name ("Open in Ghostty", "Open in tmux", "Open in Terminal"); row 1: target title bold (+ "  read-only" for an agent); blank; six places (Right of tec-h, Below tec-h, Below the last pane tec-h opened, Right of the last pane tec-h opened, New tab, New window), each with its direct key right (`v`, `V`, `t`). No pane opened yet (non-window opener): places 3 and 4 `muted`, note "No pane opened yet, so these two open below tec-h." Cannot places (tmux: "New window"): row and key `muted`, note "<place>: <reason>." ("New window: tmux cannot open a window."), enter keeps picker open and flashes reason. Window opener: note "This terminal cannot split, so every place opens a new Terminal window.", every place flashes "Opened in a new Terminal window: <title>" and never sets `lastPane`. Where nothing can open (`Opener.Why`, W3/W4): `v`, `V`, `t`, `P` open the tmux offer in the same box titled "Open in tmux" (Why, hint + `tmux new -A -s tec-h tec-h`, question naming the open chat or plain tec-h, draft warning in `warning` with cursor on No when the box holds text, Yes/No rows, or install / TERM refused / hint-only with no rows) | border `primary`; places `fg`; muted places, notes `muted`; keys `fg` bold; cursor `primary` | `ghostty.place`, `j/k`, `open`, `overlay.close` |
| Usage screen | the picker overlay placed like the model picker; rows are a `list.Model`, filtering off (list keys scroll) | box min(W − 4, 100), height min(body − 2, rows + 2); title "Usage"; bottom label "✓ this chat's subscription" when a row is marked. Per machine (this Mac, then devbox, blank row between): heading row = machine (`fg` bold) + column labels "5 hours", "week", "as of". One row per enabled subscription in the model picker's rail order: name (flex, display name) · `✓` (2) on the open chat's `Thread.Provider` on its machine · per window: bar (5 cells; 11 when the box is 96 or wider) · used % (5, right) · reset (12: "04:40" within 24 h, else "Mon 05:00") · gap 2 · as of (5, right; only when older than 10 min) | name `fg` (bold when marked); bar: used part `info` under 80%, `warning` 80-99%, `error` at 100%, the rest `border`; % `fg`; reset, as of `muted`; labels `muted` | `usage.open` (not in typing scopes); `overlay.close` |
| Usage row states | usage row | no numbers yet: "no numbers yet: send one message with it"; no data: "no data"; a window reset since the numbers were taken: "reset at <time>" in place of bar, % and reset; 100%: "limited until <time>" (plan copy) in place of bar, % and reset | `muted`; limit `error` | - |
| Usage machine states | msgLines under the heading | loading: "●∙∙ Loading usage on devbox…"; unreachable: "devbox is unreachable." + " esc, then ctrl+u tries again." and the ssh error; older tec-h: "Usage unavailable." / "devbox answered: unknown verb usage" / "devbox runs an older tec-h. Install the new one there." | `muted`; `error`, `fg`, `muted` | - |
| Key rows | key row (7.3) | Chats and transcript: "R answer" (2) while the chat in question waits. Chats: "V below", "P place", "ctrl+u usage" (3). Agents: "v split" (3). Answer: j/k move, enter pick (send on the Send row), space toggle (multi), tab next question (2+), w answer in T3 (3; 1 in the S0.U.F fallback), esc close, ? help. Other: enter set, esc cancel, ctrl+p commands, ctrl+c quit. Read-only request: w answer in T3, esc close, ? help. Usage: j/k scroll (2), esc close, ? help. Place: j/k move, enter open here, esc close, ? help. Offer: j/k move (1), enter choose (1), esc close (1), ? help (1); without rows: enter/esc close (1), ? help (1). Help: j/k scroll, pgdown page, ?/esc close. Palette: enter run, up/down move, type to filter, esc close | key `fg` bold, label `muted` | - |

**New in this task, with reasons**
- Answer panel in the picker overlay, Send as the last list row: a terminal has no buttons, and the picker already has the keys and scope.
- `✓` marks a pick and the open chat's subscription, as it marks the current choice in the model picker; no new mark.
- "◆ N waiting" is kept in the status bar: the count is what tells you to look.
- Waiting and live text replace the model / PR / ETA columns on the rows that have them, so other rows keep their columns.
- Live info is a second header line: the first already holds run state, model and age.
- Motion stays in one cell on rows, because `spinner.Points` is 3 cells and a row's glyph slot is 1; the 3-cell spinner runs only in the header and status bar. Dip 1.75 times a second, pulse 0.9: both under 3 flashes a second.
- Usage bar drawn with `─` in two tokens, so no block glyph is added. Warning from 80%: the `Limit` struct carries no provider status, so tec-h sets the threshold.
- "reset at <time>" when a window reset after the numbers were taken: an old % would warn about a limit no longer near.
- Status message for every Ghostty open, because a pane can open out of sight.
- Usage machine errors say "esc, then ctrl+u tries again": `refresh` (`r`) does not fire in an overlay.
- `→` in the glyph list (drawn today, missing).
- `web.open` in overlay/picker, every answer panel state.

### 7.13a Sign in to answer (plan 1.0.i, r21/r22/r25 Full access; S1.A rounds 2-3, 2026-12-10)

Owner: "Spike browser sign-in (OAuth)"; "Browser once, kept 30 days"; "approve usage plan" (r21). Drawn on the sign-in design Artifact (version 6, r25), section "Sign in to answer (1.0.i)": 26 states, each at 80 × 24 and 200 × 50. No colour, font or glyph is added. Everything reuses the answer panel (7.13): the Send answers row, the Other line's textinput, the send-error lines and the status message. This replaces the r11 7.13a (the devbox read-only frame is gone, as r17 says).

| Element | Reuses | Rule | Tokens | Keys |
|---|---|---|---|---|
| Sign-in rows | the Send answers row (same list rows, inset, cursor) | in place of Send answers when `Answer` returned `ErrSignIn`: "Sign in to T3 with a code" (right "code from the T3 app") on every `SignInner`; "Sign in to T3 in this Mac's browser" (right "opens the browser") only on a `BrowserSignInner` (this Mac's chats). Under them "Your picks are kept. One sign-in lasts 30 days." The picks stay above | labels `fg` bold; right text, note `muted`; cursor row `primary` + `on-primary` | `j`/`k` choose; `open` takes the row; `picker.column` (2+ questions); `web.open`; `overlay.close` |
| Code entry | the Other line's `textinput`; `scope()` = typing/filter | "Make a Full access code in the T3 app (phone or Mac) and type it here" (devbox: "Make a Full access code for devbox in the T3 app and type it here"); "Code: " + one `∙` per character (`EchoMode = EchoPassword`, `EchoCharacter = '∙'`; 17 for `FULL-` + 12); blank; "or in a terminal:" (devbox: "or on devbox:"); the 140-cell command on three lines at every width, indented 2: `t3 auth pairing create --scope orchestration:read \`, `  --scope orchestration:operate --scope settings:write \`, `  --scope source-control:write --ttl 5m` (widest 56 cells; fits the 72-cell box at 80 columns, so 80 × 24 and 200 × 50 show the same wrap); "Option-drag over the three lines copies one command." The input is cleared after every attempt | text `fg`; dots `fg` bold; "or …" and the copy hint `muted`; command `fg` | `enter` runs `SignIn(ctx, code)`; `esc` back to the rows; every other key types |
| Signing in | the code row; `m.spin` | "<Points frame> Signing in…", right "esc cancels". `enter`, `j`, `k` do nothing; only `esc`, `w`, `?` act | cursor row | `overlay.close` cancels the context; `web.open`; `help` |
| Browser wait (Mac) | the browser row; `m.spin` | "<Points frame> Waiting for the browser", right "esc cancels"; "Approve tec-h in the browser and choose Full access." (`fg`), "If T3 asks for a code, make one in the T3 app." (`muted`). `enter`, `j`, `k` do nothing; only `esc`, `w`, `?` act; `esc` gives back the rows | cursor row; `fg`; `muted` | as above |
| Sign-in errors | the send-error lines (`answer.go` "Couldn't send" block) | the rows come back; under them the error wrapped, then "Your picks are kept. enter tries again." Copy word for word from 0.1.c2: "That is not a T3 code."; "This is a Read-only code. Make a Full access code." / "This is a Supervised code. Make a Full access code." / "This is an Auto-accept edits code. Make a Full access code." / "This is an Auto code. Make a Full access code."; "T3 did not take that code (wrong, used or expired). Make a new Full access code."; "T3 sign-in answer did not match; try again"; "T3 sign-in was declined"; "T3 sign-in failed (<error>)"; "T3 sign-in failed (no code)"; "T3 sign-in timed out after 15 minutes"; "T3 gave tec-h the wrong access. Make a Full access code and sign in again." (browser: "… Sign in again and choose Full access."), + " Revoke <label> in T3 Settings → Connections." when that revoke failed, the label `fg` bold; "T3 is not running on this Mac"; "tec-h cannot find your home folder; the T3 sign-in needs it"; "devbox did not finish signing in within 30 s" | `error`; label `fg` bold; note `muted` | `open` tries again |
| devbox esc note | the note line under the rows | after `esc` during a devbox sign-in: "Stopped waiting. devbox may still finish signing in; the next answer will use it." | `muted` | - |
| Older tec-h on devbox | a text row + the S0.U.F row | `errors.Is(err, data.ErrOldRemote)`: no sign-in rows; "devbox runs an older tec-h. Install the new one there." (`fg`), then "answer this in T3 (w)" at the Send row inset | `fg`; `w` `fg` bold | `web.open`, `overlay.close` |
| Sign-in scroll | `answerBlock` scroll | in the sign-in states the panel scrolls to its last row, so code entry, waiting text and errors stay in view; at 80 × 24 the question header may scroll off | - | - |
| Sign-in flashes | status message (7.1), 4 s, give-way | success "Signed in to T3 for 30 days" and, Warning set, "Signed in. " + Warning, both in `warning`, the status message colour (`flash(text, false)`, overlays.go:217-221; r22). The Warning flash has a short form, the Warning without "Signed in. ", which the give-way rule uses before cutting: it keeps "T3 Settings → Connections" whole (cut at 67 cells the line would end "Connec…"); the label is whole either way. `flash` gains this short text (a code change: the status message field has no short form today). Warning = "Revoke old <first label>[ (+N more)] in T3 Settings → Connections". At 80 columns 67 cells are free after "this Mac │ ": one label, 61 cells, shows whole; "(+2 more)" is 71, so the short form shows (60) | `warning` | - |
| `tec-h signout` | `parseArgs` word, like `keys` and `data`; plain text, no colour | the machine it runs on: stdout "Signed out of T3 (<label>)" or "tec-h is not signed in to T3", exit 0; stderr "tec-h: <error>", exit 1; "tec-h signout <word>" prints "tec-h: signout takes no arguments", exit 2. devbox: `ssh devbox .local/bin/tec-h signout` | none | - |
| Key rows | the answer panel key row | rows: j/k move, enter sign in, tab next question (2+), w answer in T3 (3), esc close, ? help. Code entry: enter sign in, esc cancel, ctrl+p commands, ctrl+c quit (the Other line's row). Signing in and browser wait: esc cancel, w answer in T3, ? help. Older devbox: j/k move, tab next question (2+), w answer in T3 (1), esc close, ? help | key `fg` bold, label `muted` | - |

**For the manager (found while drawing r21)**
1. Code-entry key row: 0.A.U lists "enter sign in  esc cancel  w answer in T3", but the input takes every key (typing/filter, like Other), so `w` types a w and cannot open T3 there. Drawn with the Other line's row; `w` works again after `esc`. The plan text should drop "w answer in T3" from that row.
2. "(+N more)" at 80 columns: "Signed in. " + Warning does not fit (71 > 67), so the flash uses the give-way short form, Warning alone. 0.A.U should say so, with a golden at 80 × 24.
3. Echo character: bubbles' default is `*`; drawn with `∙` (in the §5 list, no font change) to read as dots, as the plan says.

**design-check-r3 should-fixes:** #1 numbers are now from the real string (89 old, 61 / 71 / 60 new, 67 free; see Sign-in flashes); #2 "tab next question" is in the rows' key row and both devbox lists agree; #3 Signing in and Browser wait say `enter`, `j`, `k` do nothing; #4 the panel itself says "Option-drag over the three lines copies one command." (r25); #5 captions render every `--flag` in no-wrap code (checked at 390 px in Mobile Safari). The r2 caption now starts "Pressing a on a chat…".

**New, with reasons**
- Sign-in rows in place of Send answers, code entry in the Other line's input, errors in the send-error lines: the panel already has each part.
- One three-line wrap at every width with shell backslashes and an in-panel copy hint: the 140-cell command never fits one line, three lines fit even at 80 columns, and option-drag keeps the borders out.
- `∙` as the echo character: reads as dots, already in the glyph list.
- The Warning flash has a short form (the Warning without "Signed in. "): at 80 columns it keeps the place to revoke, "T3 Settings → Connections", whole.

**Design page (iPhone, D016):** unchanged rules (text-size-adjust 100%, 12 px scaled with transform, every run boxed at its width). Grid check (a)(b)(c) and contrast pass in Chromium 1440, Playwright WebKit 390 and Mobile Safari (iOS 26.5 Simulator): 136/136 frames, 81/81 shown; the 84 frames outside this section are unchanged. (d) glyph width stays reported only. Evidence: `research/design/evidence/s1a-r21-*`.

**r25 (Full access), round 3:** every "Supervised" in the frames is now "Full access"; the level errors are the four r25 strings (`SUPERVISED-` is now a refused prefix; si-level-a draws "This is a Supervised code. Make a Full access code."); both wrong-access forms say Full access; the hidden code shows 17 `∙`; the fallback has four `--scope` flags on three lines (si-code, si-code-fed). Grid check: Chromium 1440 and WebKit 390 pass (136/136 frames, 81/81 shown); Mobile Safari on the iOS 26.5 Simulator passes at 80 × 24 and 200 × 50 (136/136, 81/81, text-size-adjust 100%). Evidence: `research/design/evidence/s1a-r25-*`.
### 7.13b Sign in on this machine (auto sign-in, plan S1, 2026-12-11)

Owner: "tec-h makes the code, you confirm"; Q1 "Enter on a new top row (Recommended)", Q2 "Always, under it (Recommended)", Q3 "Keep it (Recommended)". Drawn on the Artifact named in the S1 report, 17 states at 80 × 24 and 200 × 50 (source: `research/design/t3c-auto-signin.html`). No colour, font, glyph, key or component is added; everything reuses 7.13a.

| Element | Reuses | Rule | Tokens | Keys |
|---|---|---|---|---|
| New top row | signInRows row helper (the "with a code" row) | First sign-in row on both backends: "Sign in to T3 on this Mac" / "Sign in to T3 on <label>", right "tec-h makes a one-use code". Takes the Send row index, so it is selected after ErrSignIn with no new cursor rule | label fg bold; right muted; cursor primary + on-primary | enter runs the auto sign-in; j/k |
| Code row, browser row | unchanged rows | now Send row + 1 and + 2 (browser: Mac only); ansMove reaches one row further | unchanged | unchanged |
| Working | siSigning row + m.spin | unchanged "<Points> Signing in…", right "esc cancels", at a.cur as on master (answer.go:245, 259): the cursor cannot move while busy, so the busy row is the row that started it, selected on every path | fg, muted | esc cancels |
| Error from the new row | siErr lines | rows back, error in err, cursor set to the code row; footer chosen by siFoot, fixed when the error arrives, not by the cursor: from the new row "Your picks are kept. enter types a code instead." when a typed code could fix it; under errors a typed code cannot fix (T3 not running on the machine, no home folder, and devbox not finishing within 30 s) only "Your picks are kept." (owner, design gate: "Approve, drop the hint (Recommended)"), cursor still on the code row; from the code or browser row "enter tries again." | err; footer muted | enter types a code |
| Error texts | plan 2.2 + 7.13a | "t3 did not give tec-h a code"; "tec-h could not make a code on <machine>: <trimmed stderr>"; t3 missing: "tec-h could not make a code on this Mac: t3 is not installed (not in PATH or ~/.local/bin)." (needs a not-found branch in 2.2); "T3 is not running on this Mac"; "devbox did not finish signing in within 30 s"; wrong access: "T3 gave tec-h the wrong access. Sign in again." plus " Revoke <label> in T3 Settings → Connections." (label fg bold) when that revoke failed; the create error carries "t3 auth pairing: " + stderr cut at 300 characters, wrapped, 7.13a scroll rule | err | - |
| Older tec-h on devbox | the error line slot in fg (7.7 style) | ErrOldRemote from SignInAuto keeps the rows; "devbox's tec-h is too old to make a code. Install the new one there." then the footer above; cursor on the code row | fg; muted | enter types a code |
| devbox esc note | siNote | unchanged text; cursor stays on the new row | muted | - |
| Success | status flash | unchanged "Signed in to T3 for 30 days" / Warning form, warning colour; picks go at once | warning | - |
| Key rows | answer panel key row | unchanged | unchanged | - |
| siFoot (new string), siOld (new bool) | answer panel state | siFoot is the footer's tail after "Your picks are kept.": " enter types a code instead." from the new row when a typed code could fix it, " enter tries again." from the code or browser row, empty otherwise; siOld: the error line is the older-tec-h line, drawn in fg | - | - |

### 7.24 Transcript: speakers, boundaries, markers, older messages (chat readability S3; owner Q8 A, Q9 A, Q11 A, Q4 A; direction B: "B (Recommended)")

| Element | Reuses | Rule and copy | Tokens | Keys |
|---|---|---|---|---|
| Boundary rule | 7.3 chat header rule, inside the transcript, no joins | One line opens every message: "── " + name (bold) in the speaker token, " · " + time in `muted`, then ─ to the transcript width in `border` (direction B). Time `15:04` today, `Jan 2 15:04` on any other day, local. A label that does not fit wraps under itself at indent 3; the time and at least 2 ─ always end the last line (frame 3.1.c-2, -3 at 80 columns). No blank line between messages. | speaker.* or muted; time muted; fill border | - |
| Message body | §7.23 (S2) | indented 2 under its rule, width − 2, `fg` for every speaker | as §7.23 | - |
| Speaker name | new `internal/ui/speakers.go`, sender table | label and token per row (below); "you" for rows 3, 6 and 14a, "you · phone" (4), "you · command" (5a), "you · shell" (5b), never for any other row; a pipeline agent chat names its assistant by `parseBrief` role + Board ID ("qa-tester 3.Q"); provider ids raw (§4) | as the row | - |
| Agent marker | 7.7 agent glyphs and words (AST) | "▸ <role Board ID, else title> started · <provider id> · <model> · <glyph> <word>", wrapped with hang 2, placed at `started_at`; live state; words running, waiting, done, failed, cancelled, interrupted | ▸ speaker.parent; name fg bold; details muted; state its §3 token | marker.next `)`, marker.prev `(`, marker.open `enter` |
| Run marker | same shape | "▸ run ended after <dur> · <glyph> <word>"; failed adds " · <error title>: <failure.message>" in `fg` (R3-1). Failed, interrupted, cancelled always; completed only when ≥ 1 min (R3-2). Duration as 7.7 | ▸ and text muted; state token; reason fg | marker.next, marker.prev |
| Selected marker | 7.3 focused selected row | `)`/`(` select and scroll into view; every line of the marker painted `primary`, bold `on-primary` while the transcript has focus; cleared by j/k, g/G or a focus change; `enter` on an agent marker = agents.open on its chat (read only); on a run marker nothing | primary, on-primary | as above |
| Loading earlier | 7.3 spinner (Points) | scrolling above the first line or `g` loads the 50 before (`older`); top line "∙●∙ Loading earlier messages…"; the line under it stays in place when they arrive | muted | g, k, up |
| Start of chat | panel message | "Start of chat" when nothing is left | muted | - |
| Older failed | 7.3 panel messages | "Could not load earlier messages." / "<machine> answered: <stderr>" / "Scroll up or press g to try again."; loaded messages stay | error / muted / fg | g |
| Older devbox tec-h | 7.7 install copy | "devbox runs an older tec-h, so senders, times and earlier messages are not shown. Install the new one there."; rules without time; assistant = provider id; every user-role message "unknown sender" | fg; speaker.other | - |
| Key row, transcript | 7.3 | ")/( markers" (priority 2) after the first key; while an agent marker is selected "enter open agent" (priority 1) first | key fg bold, label muted | - |

Sender table as drawn (plan r14): rows 1, 2 assistant → provider id or role + Board ID, `speaker.<driver>`; 3, 6, 14a you; 4 you · phone; 5a you · command (body: the command and its args, e.g. "/clear", tags removed); 5b you · shell (body: the shell line, tags removed) (`speaker.you`); 5c interrupted by you (no body line), 5 tool output, 7 T3 notice, 9 scheduled task, 13 T3 (`muted`); 7a result from <child label>, 8 result from <label>, 10 workflow · <label>, 11 <sender label>, 12 <parent label> (`speaker.parent`); 14 via T3 CLI, 15 unknown sender, 16 tec-h Fallback (a user-role message whose run id is in fallback.log for the chat: tec-h sent it after a usage limit, never "you" or "via T3 CLI") (`speaker.other`). In tec-h's own chats the assistant label is the account id (`claude:work`), so a Fallback move shows on the next reply (R2.U). tec-h sends made before the sent list exists read "via T3 CLI" (frame 3.1.c-9).

**R2 known limits (R2.X item 2, owner "Go for all of them": every kept state is drawn from serve's health and the logs; the cut rows below keep their reasons, plan-r2x.md §Item 2, rec Q4).** Goldens `internal/ui/testdata/golden/{f,g,b,a,k}-*-80` (boxes also `-120`) are the drawn states. Health, fallback.log or fallback.json from before R2.X lack the new fields; each state then keeps its R2 wording ("the last turns", "N min ago" from the last fallback.log try, the file's mtime, the text hashes alone).
- f-accounts: cut. The move re-checks the account when it runs (own/control.go), and watching accounts.json would reverse DECISION "accounts.json is not watched".
- g-confirm "confirmed on" is the rules-seen copy's mtime: cut as a stored time. That copy is written at the confirm, so its mtime is the confirm time; storing one would change rules-confirmed.json, the file the hook trusts, for no new fact.
- g-binary: the box opens with no row chosen (the frame has the cursor on "Yes, I updated or rebuilt it"), and the first j/k lands on "No: keep the alarm", the safe answer (code check R2-U r2 #1, r3 #1).
- Rules box, broken file (approved state, no frame): "<path> does not read cleanly: <why>." in error, then muted "tec-h confirms only rules it can read. Fix the file; until then shell commands and edits stay blocked here.", one row "Close: fix rules.json first"; the title stays "Confirm rules for <project>". No confirm is offered until the file parses (qa-R2-K-r1 #2).
- Rules box, untracked (approved state, no frame): muted "<path> changed since tec-h last trusted it on <date>. tec-h did not keep that copy, so the whole file shows below.", count "(earlier copy not kept)"; a hash is on record but its copy is gone, so nothing is diffed (qa-R2-K-r1 #3).
- k-picker-m "measured <date>": cut. The reduction cell is always "<range> estimate"; no measurement exists until the context-saver S3 trial.
- k-saver-err per-row "not measured": cut. The line names the first read error ("permission denied"); an unreadable transcript has no level to put in a row.
- guard-rules.log `reason` is read when present (R2.G adds it); until then pack and built-in blocks show no reason line.
- setup --check "○ Token meter …": cut. It only restates that Codex has no usage source, which the status bar shows per chat.

### 7.14 Views and the tab bar (git-stats, plan 4.1; owner: "Be able to see PRs … the project commits … the branches …")

| Element | Reuses | Rule | Tokens | Keys |
|---|---|---|---|---|
| View | the chat pane's place, as the agent pane takes it below 120 (7.7, `pane.go` `agentsPane`); `box` (`frame.go:108`) | `view` = chats \| git \| stats \| apps (harness reserved). Git, Stats and Apps draw in place of the chat pane, transcript and message box together; sidebar, status bar and key row stay. Opening one moves focus to it (panels browse/git, browse/stats, browse/apps); `tab`, `shift+tab` and `1`-`5` still move between the sidebar and the view, the view standing where the transcript stands in the cycle | frame `primary` focused, else `border` | `view.*` |
| Tab row | panel-title strings (7.1: lipgloss v1 has no border titles) | row 0 of the chat pane, shown while `view` ≠ chats or `views.tabBar` is on; the view (or the chat pane) starts one row lower. Fields by the give-way rule: the four tabs (1, kept), "pinned" (2, plain, only while pinned), "<project> on <machine>" (3, plain, CW ≥ 100, not on Apps), the last two right-aligned 1 cell from the edge. Tab = 1 space + key + space + name + 1 space; the active tab draws that run on `primary` with bold `on-primary` (the selected-row chip), an inactive one draws the key `fg` bold and the name `muted`; tabs start 1 cell in, 1 space apart. The four tabs take 38 cells and fit CW 48 (80 × 24). Short form, under 38 cells only: inactive tabs show only their key | as listed; right fields `muted` | `T` |
| View frame | `box` | title " <View>  <sub-views> ": view name `fg` bold, each sub-view name, separated by " · " (`muted`), the active one `fg` bold, the rest `muted`. Diff: "Git  Graph › diff <hash7>" ("Graph ›" `muted`). Graph of one branch: "Git  Graph · <branch> · Branches · PRs" with "Graph · <branch>" bold. Apps: "Apps". Bottom label right, `muted`, by view (7.15-7.18) | as listed | `{` `}` |
| Detail area | 7.7 detail area (`agentDetail1/2`, `pane.go:359`) | fixed 3 rows under the list after a `├─┤` rule in the frame colour, each line cut with `…`, in Graph, Graph of one branch, PRs, Stats › Chats and Stats › Sub-agents. Hidden while the side detail is shown (7.20) and while the view shows a message | per view | - |
| Messages | `msgLines` (`view.go:221`), the agent pane's wording (7.7) | in the view's list area: first line `fg` (`error` for a failure), the reason `muted`, then what to do `fg`. Loading: "●∙∙ Loading GAMMA commits…" (`spinner.Points`, `muted`, the existing spinner tick). devbox down: "devbox is unreachable." (`error`) / the ssh error (`muted`) / "Check it is on, then press r." (`fg`). Older devbox binary: "Git unavailable on devbox." (`error`) / "devbox answered: unknown verb gitlog" (`muted`) / "devbox runs an older tec-h. Install the new one there." (`fg`); Stats and Apps use their own name and verb | as listed | `r` |
| Status messages | `flash` (`update.go:134`) | "Tab bar pinned" / "Tab bar unpinned", "Token column on" / "Token column off", "copied a1b2c3d" (`fg`); "no chat linked to this commit", "no chat linked to this PR", "no web link" (`fg`) | `fg` | - |

Two levels (owner, S4.F1: "Two levels (Recommended)"; macOS takes `ctrl+left` and `ctrl+right` before Ghostty): `view.next` (`]`) steps Chats → Git → Stats → Apps → Chats, `view.prev` (`[`) the reverse; `subview.next` (`}`) and `subview.prev` (`{`) step the sub-views inside Git (Graph, Branches, PRs) and Stats (Chats, Sub-agents). `]`, `[`, `!` `@` `#` `$` open a view on its last sub-view (`git.sub`; Stats remembers Chats or Sub-agents through `views.statsAgents`).

### 7.15 Git: Graph, Diff, Branches, PRs (plan 4.2)

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| Graph rows | `list.Model` set up as the Chats list (delegate height 1, filtering on), `cols` (`frame.go:31`) | gutter 1 (`›` unfocused) · graph cells (`internal/graph` `Rows`; at most 4 lanes below cw 100, 9 from 100, more fold into `…`) · space · hash 9 (cw ≥ 100, `muted`) · refs (2 at most, each cut to 22, `fg` bold, then 2 spaces) + subject (flex, `fg`) · made in chat 24 (cw ≥ 100, `muted`): `Commit.ChatLinks()[0]`'s title, then " +N" when N = `OtherChats` ≥ 1 (S2.X, plan 1.5.a), "+N" kept whole and the title cut with `…` first ("Kelera Batemujab S… +1") · author 20 (cw ≥ 100, `muted`) · age 5 right (`muted`) | lanes: `lane n % 6` (§2); `●` commit and `◉` merge in their lane's colour |
| Graph bottom label | panel label (7.3 "More rows") | "chat links: N of M  ·  checked Ns ago"; graph of one branch: "<branch>: N commits shown, base <base>  ·  esc shows all" (`Branch.Base`, " (guess)" after it when `BaseGuess`; no base clause when `Base` is ""; S1.7, strips n). It gives way by whole fields, never inside the base clause (S1.7.F1): 1) "  ·  esc shows all" drops (the key row still has esc); 2) "commits shown" becomes "commits"; 3) the branch name is cut with `…` while it keeps 8 cells; 4) the base clause drops whole (the side panel still has it); 5) the name is cut further. At 42 cells: "zar/col: 300 commits, base dev (guess)" | `muted` |
| Cap note | `msgLines` | after the 300th commit: "Newest 300 commits shown. Older history: git log in a terminal." | `muted` |
| Graph detail area | 7.14 detail area | line 1: hash `fg` bold + 2 spaces + subject `fg`; line 2: author, "  <Wed 9 Dec 14:02>, <3h> ago" (`muted`), then "  " + refs (`fg`); line 3: the chat row below | as listed |
| Chat row (Graph line 3, Diff header) | give-way rule (7.1, `giveWay` `text.go:293`), tie-breaker-1, S2.X (plan 1.5.b) | read from `Commit.ChatLinks()[0]` and N = `OtherChats(links)`. Fields by priority: "run N" (1, kept, `muted`; left out when the link's run is 0), guess mark (2, kept, `muted`; full " (guess: chats shared this checkout)", short " (guess)"; the first link's `Guess` only), "made in: <chat> +N" (3, flex: "made in: " `muted`, title and " +N" `fg`; " +N" only when N ≥ 1 and never cut), "  c opens it" when N = 0, "  c lists them" when N ≥ 1 (4, plain; `c` `fg` bold, text `muted`). Strings, N = 1: "made in: Kelera Batemujab Sasilu Leporo +1  run 2 (guess: chats shared this checkout)  c lists them" (133 cells); "made in: Kelera Batemujab Sasilu… +1  run 2 (guess: chats shared this checkout)" (79); "made in: Kelera Batemujab … +1  run 2 (guess)" (45); Diff header 78: "made in: Kelera Batemujab Sasil… +1  run 2 (guess: chats shared this checkout)", 44: "made in: Kelera Batemujab… +1  run 2 (guess)". Too wide: drop the key hint; cut the title with `…` while 8 cells stay (" +N" stays whole after it), mark in full; then the mark takes its short form and the title takes the rest. Unlinked: "no chat linked to this commit" (`muted`). Width = the row's own inner width, so the Diff header (viewport width) can cut one cell sooner than the Graph row (frames b1, c3) | as listed |
| Diff | the transcript `viewport.Model` and its reserved keys (browse/git) | one scrolling page, the way `git show` reads: hash `fg` bold + subject `fg`; author, date, age `muted`; the chat row; blank; "<N> file" / "<N> files" `fg` bold + "  +A" `success` " -D" `error` (+ "  ·  N binary" `muted`); one line per file: "+A" 6 right `success`, "-D" 5 right `error`, 2 spaces, path `fg` cut at the start with `…/`; a binary file: "  binary   " `muted` + path. Then each file's patch: blank, path `fg` bold + "  +A -D" (or "  binary file, not shown") `muted`; `index`, `---`, `+++`, mode and "Binary files" lines are left out; hunk heads `info`, `+` lines `success`, `-` lines `error`, context `fg`; long lines cut at the edge with `…`. Over 2,000 lines or 256 KiB (the cut patch): the file list shows 6 files and "  … N more files" (`muted`, "file" when N is 1), and the page ends "Cut at 2,000 patch lines (F files)." (`fg`; the data layer does not give the full count) / "w opens the whole commit on GitHub." (`w` `fg` bold, text `muted`). Bottom label "lines A-B of N  ·  F files" (singular "1 file") | as listed |
| Branches | Graph rows' list setup | heading rows "Local  N" / "Remote  N" (`fg` bold + `muted` count), a blank row between; header row (cw ≥ 100, `muted`): branch, upstream, base (cw ≥ 120), worktree, last commit, age. Row: gutter 1 · `*` current (2, `fg` bold) · name (33 from cw 100, else flex; current `fg` bold, remote `muted`, else `fg`) · space · upstream 12 (10 under 100): "↑A ↓B" `fg`, "gone" `warning` · base 16 (cw ≥ 120, `muted`; S1.7, owner: show each branch's base): `Branch.Base`, "main (guess)" when `BaseGuess`, blank when `Base` is "" (main, master, dev, remote branches, or nothing says). From cw 120, not 100: at cw 100 the fixed columns take 90 cells and 16 more push the age off the row; below 120 the base shows in the side panel and the one-branch label (frames n1-n4) · worktree 36 (cw ≥ 100, fish-short, `muted`) · last commit subject (flex, cw ≥ 100, `muted`) · age 5 right. The linked-chat column shows only when some chat names a branch (none in GAMMA today). Bottom label "N branches  ·  checked Ns ago" | as listed |
| PR rows | Graph rows' list setup; layout idea from gh-dash | header row (cw ≥ 100): #, state, checks, title, branch, made in chat, age. Row: gutter 1 · "#N" 5 `fg` bold · state 8 (§3 PR states) · checks 2 (8 from cw 100 with the count: "✕ 42") · title flex `fg` · " head → base" 34 (cw ≥ 100, head cut to 18, `muted`) · " <chat>" 26 (cw ≥ 100, `fg`): `PR.ChatLinks()[0]`'s title then " +N" as the Graph column ("Compact Row Totals a… +1") · age 5 right `muted`. Open PRs first. Bottom label "N PRs from gh  ·  checked Ns ago" | as listed |
| PR detail area | 7.14 detail area, shown by default, `enter` hides and shows it (plan 4.2.c) | line 1: "#N" `fg` bold + 2 spaces + title `fg`; line 2: state word, "  checks " `muted` + "✕ failing, 42 checks" (check token), "  review none  " `muted`, "base ← head" `fg`, "  +A" `success` " -D" `error`, "  author" `muted`; line 3: made-in row by priority "made in: <chat> +N" (flex, " +N" kept as the chat row) > "  c opens it" ("  c lists them" when N ≥ 1) > "  w opens the PR"; whole hints drop first, w before c, a hint is never cut; then the title is cut with `…`. No chat: "no chat linked to this PR" (`muted`) + "  w opens the PR", the hint dropping whole, then the text cut with `…` | as listed |
| The c list (S2.X, plan 1.5.d, 4.11.c) | the order menu's picker overlay (7.12 `ovPicker`: centred in the view area, area cleared, border `primary`, cursor row `primary` + `on-primary`), at the palette's width `min(72, area − 4)` (7.8) because a row holds title, run, action and age; height = rows + 2 | `c` (`git.chat`) in Graph, Diff and PRs: no link → the flash; one top-level chat, however many entries → opens it at once; two or more → the list. Title "Chats that made <hash8>" / "Chats on PR #N"; bottom label "N chats". One row per top-level chat in `Links` order, from that chat's first entry: 1 space · title (flex, `fg`, cut with `…`) · "  run N" (width of the longest, `muted`; the column is left out when no row has a run) · "  <action words>" (width of the longest, `muted`; dropped when the title would keep under 16 cells) · age 5 right (`muted`) · 1 space. Cursor on row 1; `j`/`k` move, `enter` (`open`) opens that chat on its machine (view → chats), `esc` closes and leaves the list as it was. No new key or scope: it is `overlay/picker`, and the picker keys that mean nothing here (`tab`, `1-9`, `*`, `F`, `U`, `T`, space) do nothing. Key row "j/k move  enter open chat  esc close  ? help" | as listed |
| gh missing or signed out | PR rows | T3's own PR records for the project, without checks and age (header row without those columns); bottom label "N PRs from chats  ·  gh is not signed in on this Mac" | `muted` label |
| Empty and errors | 7.14 Messages | "No commits yet." / "Commits show here once this folder has its first one."; "<project> is not a git repository." / "Git shows commits, branches and pull requests for projects kept in git."; "No PRs." / "<project> has no pull requests yet." | `fg`, `muted` |

### 7.16 Stats › Chats (plan 4.3)

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| Rows | Graph rows' list setup | header row (`muted`): chat, model, tokens, cost~, work, turns, agents, age. Row: gutter 1 · status glyph 2 (§3) · title flex `fg` · model 11 (cw ≥ 100, `muted`, §4) · tokens 8 right · cost~ 9 right · work 6 right (cw ≥ 60) · turns 6 right (cw ≥ 100) · agents 7 right (cw ≥ 60, blank for 0) · age 5 right (cw ≥ 100); numbers `fg`, the rest `muted` | as listed |
| Numbers | plan global rules | tokens `950`, `12.3k`, `4.1M`, `1.2B`, own + agents; a trailing `+` marks a floor (some turn reported no usage); cost `~$0.42`, `~$12`, `~$1.2k`, unpriced `~?`, upper bound `≤~$…`; work `48s`, `12m`, `1h05`; no data: "-" in tokens and cost~, never 0 | `fg`; "-" `muted` |
| Total row | 7.7 detail rule | pinned under a `─` rule (`border`) at the list bottom: "Total  N chats" `fg` bold in the title column, then the column totals `fg` bold; devbox down in All machines: label "Total, devbox not counted" and the D4 line above the rule ("devbox is unreachable." `error` + " Press r to try again." `fg`) | as listed |
| Bottom label | panel label | "<sort>  ·  <scope>": "Running first  ·  this project" | `muted` |
| Detail area | 7.14 | line 1: title `fg` bold, "  ● running" (status token), "  N turns  1h05 work  <provider> · <model>" `muted`; line 2: "own " `muted` + "<tokens> <cost~>" `fg` + "  <cr> cache read, <cw> cache write, <out> out" `muted` (+ "; some turns report no usage, so + marks a floor" when partial); line 3: "agents " `muted` + "<tokens> <cost~>" `fg` + "  from N, M in parent  ·  provider counted <t> inside agents (not added)" `muted` (the last clause only when AgentsNoData > 0); no agents: "no agents". No data: "No token data for this chat." `fg` / "T3 records tokens per turn; this chat has no finished turn yet." `muted` | as listed |
| Order menu | 7.12 order menu box (`ovPicker`) | title "Order and scope stats"; groups Sort (Running first, Most tokens, Highest cost~, Newest) and Scope (This project, All projects, All machines); `✓` on the current choice; box min(36, area − 4), centred over the view area, area cleared; default Running first, This project | 7.12 |

### 7.17 Stats › Sub-agents and the token column (plan 4.3, 4.4)

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| Sub-agent rows | Graph rows' list setup; 7.7 row texts | header row: status, task, role, model, chat, start, work, tokens, cost~. Row: gutter 1 · glyph 2 · status word 11 (cw ≥ 100) · BoardID or title `fg` + " " + role `muted` (flex) · model 11 (cw ≥ 60) · " <chat>" 24 (cw ≥ 100, cut to 22) · start 6 right "15:30" (cw ≥ 100) · work 6 right · tokens 10 right · cost~ 8 right (cw ≥ 60). Source "parent": tokens "in parent" and cost "~?", both `muted`, never 0 | §3, `fg`, `muted` |
| Total row | 7.16 total row | "Total  N agents, R running, P in parent", tokens and cost~ `fg` bold | as listed |
| Detail area | 7.14 | line 1: BoardID `fg` bold + role `muted` + goal `fg`; line 2: status glyph and word, "  <provider> · <model>  in " `muted` + chat `fg`; line 3: "<tokens> <cost~>" `fg` + "  <cr> cache read; from its Claude Code transcript" `muted` | as listed |
| Bottom label | panel label | "N agents  ·  <sort>" | `muted` |
| Token column, Chats rows | `chatRow` (`rows.go:122`) | `S` on: tokens right before the age, 7 cells at SW 32 (glyph, title flex, tokens 7, age 5), 8 cells from SW 60 (after model 12); the title gives the room. Chats panel title adds "  <project total>+" when it fits ("[3] Chats  scratch  41.2M+"), else "[3] Chats  41.2M+" | `fg`; title `fg` bold |
| Token column, agent rows | `agentRow` (`rows.go:288`), after usage-ghostty's columns | 7 cells right, after ETA; header "tokens"; no data: "parent" `muted`; the task column gives the room | `fg`, `muted` |

### 7.18 Apps (plan 4.5)

| Element | Reuses | Rule | Tokens |
|---|---|---|---|
| Machine block | `list.Model` rows; headings as Branches' | per machine (this Mac, then devbox): "this Mac" `fg` bold + "  checked Ns ago" `muted`, a blank row; then groups in plan 2.7 order: Machines (this Mac's block only), T3 Connect devices, Providers, MCP servers and connectors, CLI logins. Group heading: name `fg` bold + "  N" `muted`. A blank row after each group | as listed |
| Row | `cols` | gutter 1 · 2 spaces · state glyph 2 · name 30 (16 below cw 100) `fg` · space · state text flex (`error` failed, `warning` needs login, else `muted`) · right text 24 right (cw ≥ 100, e.g. "approved 9 Dec", "on"); below cw 100 the right text replaces the state text when there is one | §3 Apps states |
| MCP group | `msgLines`, spinner | before `r`: "press r to check MCP servers (takes ~10 s, starts each server once)" (`muted`); checking: "●∙∙ Checking MCP servers on this Mac…  6s" (`muted`, seconds so far); done: heading "N connected, N need login, N failed  ·  checked 3m ago", failed rows first, then needs login, then connected. The check runs beside the machine's other calls, so the open chat's poll does not wait ~10 s for it | as listed |
| Link expiry | Machines row right text | devbox link within 7 days: "link expires in 5 days" | `warning` |
| Bottom label | panel label | "MCP not checked" / "MCP checked 3m ago" | `muted` |
| devbox | 7.14 Messages | loading "devbox  ●∙∙ Loading devbox…"; a group devbox cannot read: one `muted` line, e.g. "t3 on devbox could not list devices." | `muted` |

Read only: tec-h never signs in or out here; `w` on a connector is cut (plan 4.5).

### 7.19 Toggles and state.json (plan 4.7, R-toggle)

| Setting | Key | Default | Saved as | Bad or missing |
|---|---|---|---|---|
| View | `!` `@` `#` `$`, `[` `]` | chats | `views.tab` (chats\|git\|stats\|apps) | chats |
| Tab bar pinned | `T` | off | `views.tabBar` | off |
| Token column | `S` | off | `views.statsRows` | off |
| Sub-agents view | `A`, `{` `}` | off (Stats opens on Chats) | `views.statsAgents` | off |
| Side detail | `e` (W ≥ 120 only, 7.20) | off | `views.detail` | off |
| Side detail width | `<` `>` in a view | 40 | `views.detailPct` (25-70, step 5; `agentPanePct`'s check) | 40, closed |
| Git sub-view | `{` `}` | Graph | `git.sub` (graph\|branches\|prs) | graph |
| Stats order | `o` | Running first, This project | `stats.sort`, `stats.scope` | defaults |

Reuses `saveState` / `loadState` (`order.go:367`, `state.go:60`): one atomic write of the whole file, under 4 KiB; the new keys go in usage-ghostty's `views` object (`state.go:30`), so no second writer. A field that fails its check falls back alone, as today.

### 7.20 Side detail (owner S1.X: "the possibility of extending the pane to view it in detail on the side (add animation to it)"; plan 4.9)

| Rule | Value |
|---|---|
| Where | `detail.side` (`e`) in Graph, Graph of one branch, Branches, PRs, Stats › Chats, Stats › Sub-agents and Apps. Nothing in Diff and in the Chats view. One setting for every view (`views.detail`): it stays open across `[` `]` and tab switches. `back` (`esc`) closes it before anything else it does in these views |
| Split, W ≥ 120 | the panel sits right of the view's list inside the chat pane, width `agentWidth(CW, detailPct)` (`view.go:43`: at least 44, the list at least 36); tab row, sidebar and status bar stay; the 3-row detail area is hidden and the list gains its rows. `e` flips `views.detail` and saves it; `esc` closes and saves off |
| Narrow, W < 120 | a peek, not the setting: a view or sub-view always opens on the list; `e` draws the panel full CW in the list's place for the selected row; `j/k` and the other list keys still move the cursor under it and the panel follows; `e` or `esc` return to the list on that row. Nothing here writes `views.detail`. Widening to 120 or more shows the panel only if `views.detail` is on |
| Frame | `box`, `RoundedBorder`, never focused (`border`); content 2 cells in; title per view: "Commit <hash7>", "Branch", "Pull request #N", the chat title, "Sub-agent", the row's name in Apps ("Machine link") |
| Content | as direction B drew it (directions page `frameB`), from the 2.1 structs. Graph: subject `fg` bold wrapped; "author  date, age" `muted` (two lines when it does not fit); refs `fg`; blank; the chat log (below), or "No chat linked to this commit." `muted`; blank; message body `fg`; "Files  N changed  +A -D" then one line per file as the Diff. Branches: name `fg` bold; "upstream" (the upstream `fg`, "gone" `warning`, "none" `muted`), "ahead ↑A", "behind ↓B", "base" (`Branch.Base` `fg`, then " (guess)" `muted` when `BaseGuess`; the row is left out when `Base` is ""), "worktree" (labels 10 wide `muted`, values `fg`); "Last commit" bold, subject, "hash  age ago"; "Chat" bold and the chat or "No chat names this branch."; "enter shows its graph". PRs: title bold; state, checks, review, into "base ← head", changes, author, updated; the chat log of `PR.ChatLinks()` with the hint "c opens it  w opens the PR" ("c lists them  w opens the PR" when N ≥ 1). Stats › Chats: status and "N turns, 1h05 work"; provider · model; own / cache read / cache write / new input / output / agents / total in two right-aligned 8-cell columns (total bold); "provider counted N inside agents, not added"; "Agents  N, M in parent" and one row per agent (glyph, task cut, work 6, tokens 9 or "in parent"). Sub-agents: BoardID bold + role; goal up to 5 lines; status, model, chat, started, ended, work; tokens and cache read, source "its Claude Code transcript", or "in parent" with "No transcript of its own, so its tokens are inside its parent chat's numbers; cost ~?."; "enter reads it". Apps: the row's full detail and its "checked" time |
| Chat log (S2.X, plan 1.5.c, 4.11.b) | heading `fg` bold "Made in chat" for one top-level chat, "Made in N chats" for more, then "  M entries" `muted` when the log holds more than one entry (M counts `LinksMore` too). One entry per `ChatLink` in order: the chat title `fg` (cut with `…`), shown once over a run of entries of the same chat; when `Agent` is set, "  ─ " `border` + the sub-agent's title `fg`; then, indented 2 and `muted`, the fields "run N" (left out at run 0), the action words, "<d> <Mon> <HH:MM>" (local time) and "in <checkout>" (left out for `pr-merged`), 2 spaces apart and wrapped by whole fields; "  (guess: chats shared this checkout)" `muted` under a guessed entry. Action words: made it, amended it, merged it, cherry-picked it, rebased it, "merged its PR #N on GitHub" (`pr-merged`), works on the branch; on PRs opened it, its agent opened it. Order is `Links` order; at equal time the chat's own entry comes before its sub-agents' (owner, S1.5 gate: "Approve, main chat first (Recommended)"). Last line: the hint, `c` `fg` bold + " opens it" or " lists them" `muted` (PRs add "  w opens the PR"). Fold: when the log does not fit, entries are shown while each still fits with the rows the panel needs after it ("+N more entries" when any is left, the hint, and on a commit "enter shows the full diff"); the rest and `LinksMore` read "+N more entries" ("+1 more entry") `muted`. A commit panel keeps 2 rows free for the line overflow below; a PR panel has nothing after the log |
| Overflow | text that does not fit ends with "+N more lines" (`muted`, N = hidden lines), then the view's next step on the last line: "enter shows the full diff" (Graph), "A lists every agent" (Stats › Chats); no scrolling inside the panel |
| Loading and errors | inside the panel, the list stays usable: Graph asks `CommitDetail` once the cursor rests 150 ms (one `o.Tick`), cached per (machine, project, hash) until project switch or `r`; until then "●∙∙ Loading message and files…" (`muted`, spinner tick). Older devbox binary: the 7.14 older-binary lines; devbox down: the D4 lines. Stats › Chats loads the project's `AgentStats` once when the panel opens |
| Width | `agents.wider` / `agents.narrower` (`>` / `<`) act on the side detail whenever `view` ≠ chats, wherever focus is, and never touch `agentPanePct`; with the Chats view they act on the agent pane as today. `detailPct` ± 5 within 25-70, status message "detail 45%" (`fg`); at a limit "detail at 70%" / "detail at 25%" and nothing changes; panel not shown: "side detail is closed". W ≥ 120 and a minimum holds: "detail 25%, held at 44 columns (panel minimum)" or "detail 70%, held at <w> columns (list minimum)", w the panel's real width (at W 120, CW 82: 46). Below 120 pct is saved but the panel stays full CW, so no hold message |
| Slide | only while `m.views.Motion` is on (the `N` read as it stands on the build base; git-stats adds no field). Opening: the panel's left edge at 1/4 of its width on the key press, then 2/4, 3/4, 4/4 on three `o.Tick(30 ms)` frames (last at 90 ms). The content is drawn at its final width and revealed from the right, so no line re-wraps; the list keeps its layout under the panel and reflows once when the slide ends. Closing: the same four frames backwards, the list reflowing once at the start. `e` or `esc` mid-slide reverses from the current frame. One `slideMsg` in flight, with a generation number; a stale one is dropped (the spinner's ID pattern, `update.go:56`). It never touches `m.spin` or `motionDue`. Motion off: the final layout on the key press and no timer. 30 ms, not 7.13's 143 ms tick: at 143 ms four frames would take 0.43 s |
| Key row | 7.3 rows "Side detail open, W ≥ 120" and "Side detail shown, W < 120"; closed: `e detail` (2) in each view's row |

**Motion default.** On `master` 8831b76 `views.Motion` is off until `N` (7.13; no `motionSet` field), so the slide is off by default on this base. Plan 4.9.c and `TestSideDetailSlide` expect it on by default through chat-readability's `views.motionSet` (owner M1); that holds only once chat-readability S4 is on the base. Nothing in this spec changes with it: the slide reads `m.views.Motion` either way.

**New in this task, with reasons**

- Tab row: the views replace the chat pane, whose title named where you are, so the row carries the view and "<project> on <machine>"; "pinned" explains the extra row when Chats is active.
- Six lane colours from existing tokens and T3's provider colours (§2); `◉ ┼ ↑ ↓ ←` and the missing `→` in §5. No new text colour.
- PR state words: closed is `muted`, not `error`.
- `+` after a token number (floor), "-" for no data, "in parent" for an agent without its own numbers: a missing number never reads as 0.
- Groups "Views" and "Git" in help: 12 new actions would crowd "Machines and view".
- Diff reuses the transcript viewport and its reserved keys: no new focus or key.
- Side detail: `agentWidth` and the agent pane's narrow rule; a 30 ms slide tick that runs only during a slide (the 143 ms tick is for pulses).
- Chat row give-way and the PR made-in row (tie-breaker-1, design-check r5-r7): one field reads the same in Graph, Diff and PRs.
- Branch base (S1.7, owner: show each branch's base; data S2.Y): a base column from cw 120, a "base" row in the side panel and a base clause in the one-branch label. " (guess)" is the chat row's short guess mark, so one mark means one thing: read from the upstream or the history, not from a record. No token, glyph or key.
- Several chats (S2.X, owner: "Add all the chats that made that commit, having a full log"): " +N" after the first chat, the side panel's chat log and the c list. No token, glyph or key; the c list is the 7.12 picker overlay at the 7.8 palette width, because its rows need about 60 cells and the order menu's 36 would cut every title.
- Two key levels (owner, S4.F1): `[` `]` switch view, `{` `}` switch sub-view; macOS takes the draft's `ctrl+left` / `ctrl+right`.
