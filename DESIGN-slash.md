# tec-h / command menu: build spec (R2.SL, design phase 4)

Direction A, "rises over the transcript", approved by the owner at phase 2 ("A: rises over chat (Recommended)") and phase 3 ("Approve (Recommended)"). Drawn states: https://claude.ai/artifact/GRASVA5x55DNYy7huh9XFM (version 1797193638-c025). Plan: `.pipeline/2026-12-11-tec-h/plan-r2sl.md` §SL.D, §SL.DA, §SL.U. This file is folded into DESIGN.md after X.DU merges.

Code names below are at r2 `1acde39`: `box`, `stamp`, `cols`/`cw`/`cs`/`sp`, `inset` (`internal/ui/frame.go`); `msgLines`, `spinnerLine` (`internal/ui/view.go`); `cut`, `cutStart`, `padR`, styles `sFg sFgB sMuted sBorder sPrimary sErr sSel` (`internal/ui/text.go`); `paletteBlock` (`internal/ui/overlays.go`, DESIGN 7.8).

**New tokens: none. New glyphs: none.** Glyphs drawn: `─ │ ╭ ╮ ╰ ╯ …` and the loading spinner's frames (the user's set, DESIGN 7.25), plus the existing panels' set (DESIGN §5).

## 1. Elements

| Element | Reuses | Tokens | New, and why |
|---|---|---|---|
| Menu frame | `box(w, h, "/ commands", label, true, body)`, drawn over the body with `stamp(body, block, x, y)` (as `spinners.go:124` does) | border `primary` (`sPrimary`, focus = true: it belongs to the focused message box); title bold `fg` (`sFgB`); label `muted` | Placement: drawn inside `chatPane(cwid, h)` (`pane.go`), so the pinned tab row stays above it. Bottom border on the row just above the Message panel's top border: y = top − h, top = h − `boxHeight(cwid)` measured inside `chatPane`, so a 2- or 3-line box lifts it too. x = the chat pane's left edge. Width: `cwid` when the transcript has the pane; `tw` (cwid − agent width) when the agent pane sits beside the transcript (`split()`), covering the transcript only so the tree stays in view, as `menuBlock` does for the model picker; `cwid` when the tree has replaced the transcript (`treeOnly()`), covering the tree's last rows. Message panel, chat header, agent pane in the split and sidebar never move. |
| Height | none | none | h = lines + 2, lines = message lines + visible rows. Visible rows = min(rows, 8) when the terminal is under 40 rows tall, else min(rows, 12). Shrinks as the filter narrows. Also capped so the frame's top stays below the chat header rule: h ≤ top − 3. |
| Row | `cols(bw-2, sel, true, sp(1), cw(first, C), …, sp(1))`, the palette row grammar of 7.8 | name `fg` (`sFg`); hint, "skill" and description `muted` (`sMuted`); selected row `sSel` (`primary` background, bold `on-primary`) across the whole inner width, pads included (§5 selected row) | Column rule (new): first column = name + " " + hint, padded to C = min(longest first column among the **visible** rows, ⌊0.45 × cwid⌋), cwid = bw − 4. Then 2 spaces and the description in the rest, cut at the end with `…`; the description is left out when cwid − C < 12. If name + hint is longer than C, the hint is cut first (`cut`), and left out when fewer than 2 of its cells would stay. |
| Name | `cut` (§5 end cut) for plain names | `fg` | **New: plugin-name cut.** A name with `:` (`plugin:name`) longer than its room keeps its end: the lead character (`/` or `$`) + `cutStart(rest, n − 1)`, giving `/…-attack-the-premise`. Reason: plugin names share long starts (26 `pstack:principle-…` rows on this Mac), so an end cut makes rows identical, and Claude's description already begins with the plugin, "(pstack)". This is a third cut mode beside §5's end cut and `…/` path cut. |
| Codex skill row | Row | `muted` "skill" | The name is drawn `$name` (its `Insert`), cut to C − 6 so the word " skill" always fits after it. Only Codex skills (`Command.Skill`) carry it; Claude skills are commands and get no mark. |
| Selection and scroll | none (the menu has no `list.Model`: rows come ranked by `rankCommands`) | `sSel` | First row selected on open and after every change of the box text. `slash.next`/`slash.prev` move it, stopping at the ends. The window's top moves only to keep the selection visible. |
| Bottom label | `box` label slot, same form as 7.8's "N of 33" | `muted` | Strings in §3. Count and source are the monitoring signal (plan SL.D3). |
| Message lines | `msgLines(iw, …)`, the agent pane and model picker pattern (7.7, 7.12) | per line, §3 | Lines go above any rows, inside the same frame. |
| Loading line | `spinnerLine() + " Loading …"`, as `pane.go:409` and `picker.go:486`; the glyph is the user's spinner set (default Line, `spinners.go:21`, so goldens show `/`); never hardcoded | `muted` | **New: fixed built-ins while the first list loads.** On a first open with no kept list, the fixed built-ins (`compact` for Claude and Codex chats, own or T3; none for ACP) are listed under the loading line at once, selectable. Plan §SL.U only keeps an older list while a newer one loads; this adds the first-open case, so `/compact` never vanishes (T3 #50924). With a kept list, the kept rows show and no loading line is drawn. |
| Keys row | `hintBar()` / `keyset()`, `fg` | `fg` | New hint sets in §4. |
| Palette entry | `Actions()` with `Command: true`, listed by `paletteBlock` | as 7.8 | `slash.open`, text "Slash commands". |

Not adopted: the palette's selected-entry-in-full block under the list (`paletteBlock`, 7.22). Phase 3 was approved without it; the menu has no free rows for it.

## 2. Keys (action IDs; SL.U binds them)

| Action | Keys | Scope | Effect |
|---|---|---|---|
| `slash.next` | down | `typing/slash` (the box while the menu is open) | selection down |
| `slash.prev` | up | `typing/slash` (the box while the menu is open) | selection up |
| `slash.pick` | tab, enter | `typing/slash` (the box while the menu is open), ≥ 1 row | box text becomes the row's `Insert` (`/name ` or `$name `); the trailing space closes the menu |
| `slash.close` | esc | `typing/slash` (the box while the menu is open) | closes the menu; the box text stays |
| `slash.open` | palette only ("Slash commands", `Command: true`) | any | focuses the box and types `/` when it is empty |

With zero rows (no match, Light, no session, older remote or serve) enter falls through to `chat.send` (plan RF2), and tab does nothing.

## 3. Copy and tokens, every state

`<S>` is the source word: `Claude`, `Codex`, `T3` (any T3 chat), `ACP`. `<who>` is the name in message lines: `Claude`, `Codex`, `T3`, or the ACP agent's provider id (`hermes`). `<N>` total rows, `<M>` matches, `<K>` selected row number (1-based), `<q>` the box's first word including `/`, `<class>` the probe error class (`CommandList.Err`), `<machine>` the remote's label.

| State | Message lines (style) | Rows | Bottom label | Keys row (§4 hint set) |
|---|---|---|---|---|
| List (own Claude, own Codex, own ACP, T3) | none | the list, in its source order | `<N> from <S>` | §4 with rows |
| Filtered | none | ranked matches | `<M> of <N> from <S>` | §4 with rows |
| Scrolled (window top > 0) | none | window | `row <K> · <N> from <S>`; filtered: `row <K> · <M> of <N> from <S>` | §4 with rows |
| No match | `No command matches "<q>".` (`fg`) / `backspace edits, esc closes and keeps your text.` (`muted`) | none | `0 of <N> from <S>` | §4 no rows |
| Loading, first open | `<spinner> Loading <who>'s commands…` (`muted`; `<spinner>` = `spinnerLine()`, the user's set, default Line; the artifact draws the Points frame `●∙∙`) | fixed built-ins (Claude, Codex, T3: `compact`; ACP: none) | `loading from <S>` | §4 with rows if any built-in is listed, else §4 no rows |
| Probe error, own Claude or Codex | `Command list unavailable.` (`error`) / `<who>'s probe stopped: <class>. /compact is still listed.` (`muted`) | `compact` | `1 from <S>` | §4 with rows |
| Probe error, own ACP | `Command list unavailable.` (`error`) / `<who>'s probe stopped: <class>.` (`muted`) | none (ACP has no fixed built-ins) | `from ACP` | §4 no rows |
| T3 has no list | `Command list unavailable.` (`error`) / `T3 has not listed this provider's commands yet.` (`muted`; plan SL.DA's `Err` text) | `compact` | `1 from T3` | §4 with rows |
| T3 call failed (new, code check R2SL-U r2 #2) | `Command list unavailable.` (`error`) / `The call to T3 on <machine> stopped: <class>. /compact is still listed.` (`muted`; `<machine>` is `this Mac` or the remote label, `<class>` is `timeout` or `failed`) | `compact` | `1 from T3` | §4 with rows |
| Light profile (own chats only) | `Slash commands are not available in Light profile mode.` (`fg`; owner's words) / `esc closes and keeps your text.` (`muted`) | none, no probe | `Light profile` | §4 no rows |
| ACP, no session yet | `<who> lists its commands once the chat has started.` (`fg`) / `Send a first message, then type / again.` (`muted`) | none | `from ACP` | §4 no rows |
| ACP, session, empty list (new, code check R2SL-U r2 #3) | `<who> sent no commands for this chat.` (`fg`) / `esc closes and keeps your text.` (`muted`) | none | `0 from ACP` | §4 no rows |
| Older remote tec-h | `Command list unavailable.` (`error`) / `<machine> answered: unknown verb commands` (`muted`) / `<machine> runs an older tec-h. Install the new one there.` (`fg`; `oldText`, as 7.7 and 7.12) | none | `from <S> on <machine>` | §4 no rows |
| Older tec-h serve (own ACP) | `Command list unavailable.` (`error`) / `tec-h serve answered: unknown request "commands"` (`muted`; the reply of `serve.go:478`) / `This serve started before tec-h was updated. <who>'s commands show once a new serve starts.` (`fg`) | none | `from ACP` | §4 no rows |
| Filled | menu closed | none | none | §4 menu closed |

The older-serve line names no time and no step: with T3 mode on, serve is kept alive (`t3fallback.go:34`, `:153`), and tec-h has no command that restarts serve. A `serve restart` would be new scope.

Message lines wrap at the inner width (`msgLines`); at 80 columns the Light sentence and the older-serve line take two rows each.

## 4. Keys row text

- **With rows** (menu open, ≥ 1 row): ` tab/enter fill  up/down move  esc close  ctrl+p commands`
- **No rows** (menu open, 0 rows): ` enter send  esc close  ctrl+j new line  ctrl+p commands`
- **Menu closed**: unchanged (` enter send  ctrl+j new line  esc leave box  ctrl+p commands  esc ? help`).

Hint words follow `hintKeys` for the keys in effect, so a rebound key shows its new key.

## 5. Sizes and goldens

Drawn and checked at 80 × 24 and 200 × 50 (DESIGN §1), dark and light: every line exactly W cells, the grid check in Chromium and WebKit at 390 px passed for all 42 frames. Suggested goldens for SL.U, each at 80 and 200: `slash-list-claude`, `slash-list-codex`, `slash-list-acp`, `slash-list-t3`, `slash-filter`, `slash-long`, `slash-scroll`, `slash-none`, `slash-loading`, `slash-error`, `slash-error-acp`, `slash-t3-nolist`, `slash-light`, `slash-nosession`, `slash-old-remote`, `slash-old-serve`.

## 6. What is new, in one list

1. The menu frame's place (stamped over the transcript, above the Message panel) and its height rule.
2. The row's first column padded to the visible rows' longest, capped at 45%.
3. The plugin-name cut (`/` or `$` + `cutStart`), reason in §1.
4. The Codex "skill" mark.
5. Fixed built-ins listed while the first list loads, reason in §1.
6. Bottom label forms `from <S>`, `row <K> · …`, `loading from <S>`, `Light profile`.
7. Actions `slash.next`, `slash.prev`, `slash.pick`, `slash.close`, `slash.open`.


New in D5 (code check R2SL-U r2): "T3 call failed" differs from "T3 has no list" because tec-h never reached T3, so the line names the connection, not T3's cache; "ACP, session, empty list" differs from "no session yet" because serve answered and the agent's list was empty, so sending a message would not change it. Same tokens and two-line form as the error and Light frames; no new token or glyph. Not drawn in the Artifact.
