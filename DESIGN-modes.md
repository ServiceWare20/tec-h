# DESIGN-modes: Custom and Auto in the mode picker (R2.TM, TM.D)

Build spec for TM.U. Frames: https://claude.ai/artifact/KGN2nfyFXopB5dBWuH6HRt (canvas, 9 artboards; version 1797201821-7328, round 3 after verdicts/design-check-R2TM-D-r2.md). Drawn against merged r2-tm 1ff7012. Frame generator: designer scratchpad `tm/gen.py` (draws every frame from the rules below; the built goldens are the truth after TM.U).
Tokens: only `DESIGN.md` §2 (`fg`, `muted`, `border`, `primary`, `on-primary`, `success`, `warning`, `error`), §5 (selected row, truncation, glyph list). No new token, no new glyph.
Owner: "… a custom mode that lets the user chose what modes does he want to have the optimal freedom and optimization … telling the agent to optimize itself around what the user needs automatically".

## 1. Elements

| # | Element | Reuses | Tokens | New |
|---|---|---|---|---|
| E1 | Custom row, Auto row | level row in `modesSpec` (`internal/ui/control_modes.go:121-131`): mark 2 + `padR(name, 11)` + `cut(on, cw-33)` + right cell 20 | mark `fg` bold; name `fg`; Turns-on cell `muted`; reduction cell `muted` | two rows appended to `saverLevels` after Aggressive (indexes 0-4 unchanged) |
| E2 | Custom row while Custom is chosen | E1; Turns-on cell computed instead of `saverLevels[5][1]` | same as E1 | cell text from the set (§2) |
| E3 | Technique row (13, only while the level is Custom, straight under the Custom row) | level row layout: `"  "` indent + mark 2 + `padR(Name, 17)` + `cut(Rule, cw-33)` + right cell = From level | mark `fg` bold; Name `fg`; Rule `muted`; level cell `muted` | row kind `rowTech = 100 + i`; at cw 72 the rule gets 39 cells, at cw 92 59 (same width as the levels' Turns-on cell) |
| E4 | Read by symbol row | Aggressive's greyed row (`control_modes.go:127-129`) | Name `muted`; "needs symbol reader" `muted`; no level cell | none |
| E5 | Cursor row | DESIGN.md §5 selected row, as on every picker row today | whole inner width (cw + 2 padding cells) `primary` background, `on-primary` bold | none |
| E6 | Detail lines under the list | `Turns on:` / `Downsides:` lines (`control_modes.go:133-140`), wrapped to cw | `fg`; Read by symbol's line `muted`; the report-length line `muted` | Custom, Auto and technique texts (§2); technique lines read `Turns on (from <Level>): <Rule>`. Every technique detail and the Auto detail is at most 4 lines at cw 72 |
| E7 | Keep line | `keepLine`, unchanged | `muted` | none |
| E8 | Key hint | box `keys` | key `fg` bold, word `muted` | on a technique row the `@open` hint reads `on/off` in place of `set` |
| E9 | Status flash | `m.flash` / `ctlSaveMsg` ok; colour from `overlays.go:297-305` `statusStyle` (unchanged) | every non-error flash `warning` | toggle ok text naming the scope; Read by symbol text |
| E9a | Save failed | `onCtlSave` + `boxBody` (`control_box.go:75-89, 264-271`), unchanged: `b.err` drawn under the body, then the modes retry line, scrolled in with `b.top = len(body)-room`; no flash, the status bar keeps its fields | error line `error`; retry line `fg` | none |
| E10 | Scroll and switch view | the box's scroll and `N/M` counter (k-picker-agg-80); `control_box.go:143-151, 194-224` (`rowsShown`, `boxMove`) unchanged | `primary` border | **Switch view, in `control_modes.go` `modesSpec` (TM.U):** when the level is Custom, the cursor is on a technique row **or on the Auto row**, and the full body is taller than the box room (`m.bodyH()-2`, the room `boxGeom` uses; measure with `m.boxBody(full, cw)`), `modesSpec` returns only: the Custom row, the 13 technique rows, the Auto row, a blank line, the detail lines (≤ 4). That is at most 20 lines, so it fits 80 × 24 (room 20) with no scroll, and every row in it is reachable by `j`/`k`: `j` from Read by symbol lands on Auto, `k` from the first technique lands on Custom (in both bodies) and the full list returns. At 120 × 40 the full body (36) fits and the switch view never applies. The "Applies to" line is hidden in this view, so the toggle flash names the scope (§2). No `control_box.go` change |
| E11 | Status-bar meter | `bfield{pr: 27}` (`control.go:425-429`), `saverLevel()` | `muted` level, `fg` counts | `saverLevel()` returns `Custom` for any `custom:` value and `Auto` for `auto` (cut at `:`); no new copy. At 80 the give-way rule cuts `new:` (pr 30, flex) first, unchanged |
| E12 | Modes-not-active badge and notice | `control.go:642-650` | `warning` badge and first line, `fg` second line | none; reads "Context saver Custom …" / "Context saver Auto …" through `saverLevel()` |
| E13 | Kit Context saver rows | Kit table and detail (`kit.go:296-370`), `saverReduction` reads `saverLevels[i][2]` | as today | rows `Custom`, `Auto`; order by level id (`usage.go:597`: auto, custom, medium, off); narrow table below 60 inner columns, wide table with `runs` from 60 (the 120-column frame); detail lines per §2 after the kit.go:368 change below |

### TM.U changes outside its listed files (granted by the manager, round 3)
- `internal/ui/kit.go:368`, one line only: `if r := saverReduction(lv); s.Level != "off" && r != "" {` becomes `if r := saverReduction(lv); s.Level != "off" && strings.HasSuffix(r, " estimate") {`. Lite, Medium and Harsh still print "… is still an estimate."; Custom and Auto ("varies") print no third line. Covered by a Kit golden or test case with a Custom row and no third detail line.

### Tests TM.U adds for this design
- `control_test.go`, switch view: at 80 × 24 with Custom chosen, from the Custom row press `j` 14 times and land on Auto with the Auto row shown; then press `k` 14 times and land on Custom with the Custom row shown.
- Kit: the Custom-row case above.

## 2. Exact copy

| Where | Text |
|---|---|
| `saverLevels[5]` Custom | name `Custom`; Turns on `depends on what you turn on`; reduction `varies`; downsides `each technique's own; move onto one to read it.` |
| `saverLevels[6]` Auto | name `Auto`; Turns on `picked per task, named in one line`; reduction `varies`; downsides `picks change per task; say "full detail" to stop a cut.` |
| Custom row, chosen, ≥1 on | `<n> on: <Name>, <Name>, …` (table order, `, `-joined, cut to width with `…`); reduction `varies` |
| Custom row, chosen, none on | `nothing on, same as Off`; reduction cell empty |
| Technique rows | Name and Rule verbatim from the plan's technique table; right cell = its `Level` (`Lite`, `Medium`, `Harsh`, `Aggressive`) |
| Read by symbol row | `needs symbol reader` |
| Detail, cursor on Custom | `Turns on: only the techniques you switch on in the list Custom opens under it; enter on a technique turns it on or off and saves at once. With nothing on, no Context saver text is sent, same as Off.` then `Downsides: each technique's own; move onto one to read it.` |
| Detail, cursor on Auto | `Turns on: the agent picks per task from 12 techniques (all but Read by symbol) and starts its first reply with Context saver picks: <names, or none>. What you say you need wins; when unsure, it picks less.` then `Downsides: picks change per task; say "full detail" to stop a cut.` (3 + 1 lines at cw 72) |
| Detail, cursor on a technique | `Turns on (from <Level>): <Rule>` / `Downsides: <downside>` (only when it has one, below) |
| Detail, report-length techniques (terse, short-reports, one-line-reports) | extra line `When more than one report length is on, the shortest applies.` (`muted`) |
| Detail, Read by symbol | `Not available until a symbol reader passes its trial and licence check. Turns on (from Aggressive): Code read by symbol (serena or token-savior)` (`muted`, 2 lines), `Downsides: GPL-3.0 (serena) or MCP tool-list cost; harder debugging; can cost more than it saves on short tasks` (2 lines) |
| Key hint on a technique row | `enter on/off` (other rows keep `enter set`) |
| Flash, toggle saved | `<Name> on, <scope>` / `<Name> off, <scope>`, scope = `this chat`, `from this message` or `this project` (`warning`, statusStyle); choosing Custom or Auto keeps today's `Context saver: Custom` / `Context saver: Auto` |
| Flash, enter on Read by symbol | `Read by symbol needs a symbol reader; it is not available yet.` (`warning`; nothing saved; as Aggressive) |
| Save failed (in the box, E9a) | `Couldn't save: modes.json: <error>` (`error`), then `Nothing changed. enter tries again.` (`fg`); the switch keeps its old mark |
| Kit detail, Custom or Auto row (kit.go:353-369 with the kit.go:368 change) | `<Level> · <role>: <tokens> a run, <n>% under Off` (n = 100 − 100·tokens/Off tokens, integer: 233k against 412k gives 44) / `<runs> runs, <rounds> check rounds, <must-fix> must-fix findings.` (or the "rose" line when flagged). No third line |

Technique downsides (split word for word from the level Downsides cells; none means no Downsides line): terse "A terse reply can drop a reason the owner wanted"; scoped-reads "Builder misses cross-section context, may add a check round"; output-by-path "A kept-out line may be needed (re-read the evidence file)"; restart-half "Restart rebuilds the prompt cache (one expensive turn); nuance lost across restarts"; head-tail "Cut output can hide a failure's cause"; diff-hunks "More misses and fix rounds"; symbol-reads as above; core-first, plan-history, core-budget, short-reports, trim-modes, one-line-reports: none.

## 3. Behaviour the frames fix
- Order: Off, Lite, Medium, Harsh, Aggressive, Custom, [13 technique rows while Custom is chosen], Auto.
- Technique mark is the levels' `✓` (on) or two blanks (off); no new glyph.
- Turning Custom on from a level starts from `LevelTechniques(current)` (S2 frame: from Lite). Turning a technique on or off saves at once and flashes with the scope.
- Save failure leaves the mark unchanged and shows the in-box error lines (S8).
- At 80 × 24 with Custom chosen and the cursor on a switch or on Auto, the switch view (E10) applies (S2, S3, S4, S5 lower pair, S8).

## 4. Frames (artboards)
S1 rows not chosen (Lite, cursor Custom) · S2 Custom with 5 on, long chat title, toggle flash · S3 nothing on (cursor on Terse replies) · S4 cursor on Short reports (report-length line) · S5 Auto chosen; Custom chosen with the cursor on Auto · S6 meter and badge, Custom and Auto · S7 Kit rows · S8 save failed (in-box lines) and Read by symbol flash. Each at 80 × 24 and 120 × 40 (S6, S7: the chat or Kit pane at those widths), dark and light.

## 5. Not checked
- Built rendering: frames come from the generator, not from `go test`; TM.U's goldens decide. Scroll follows `boxMove` (cursor on the last shown line after moving down).
- At 80 × 24, with Custom chosen and the cursor on the Custom row, the Custom row's own detail sits below the fold; its Turns-on cell carries the count and names.
- A stale `b.top` after an in-box save error with 9 or more kept skills (design-check r2 note); not drawn.
- 44 px tap targets: not applicable (terminal UI; one cell rows, as every picker row today).
- Kit numbers for Custom and Auto rows are sample data in the k-saver fixture's shape.
