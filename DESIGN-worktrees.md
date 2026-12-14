# tec-h / worktrees: build spec (R2.WT, WT.D)

Compressed design (gate-delegate: reuse the existing look, no directions phase). Drawn states: the Artifact named in `research/r2wt-design.md`. Plan: `plan-r2wt.md` §WT.D, §WT.U; answers `questions.md` ## R2.WT (Q1-Q8). WT.U adds this file to the repo beside `DESIGN-slash.md`. Round 2 closes `verdicts/design-check-R2WT-D-r1.md` (#1-#21).

Code names are at r2 `a987f5b`: `box`, `cols`/`cw`/`cs`/`ce`/`sp`, `inset`, `overlay` (`frame.go`); `cut`, `cutStart`, `fish`, `homePath`, `giveWay`, `wrap`, styles `sFg sFgB sMuted sBorder sPrimary sErr sWarn sSel` (`text.go`); `headerLine`, `transcriptBox` (`pane.go`); `chatRow` (`rows.go`); `branchRow`, `upstreamCell` (`gitview.go`); the Branches header (`viewpane.go:258`); `flash`, `statusStyle` (`update.go:189`, `overlays.go:297`); box key row (`overlays.go:407`); `machineName` (`model.go:404`); the Guard stop box (`guard.go:900-1036`). WT.K at r2-wt-k, WT.T at r2-wt-t, with the fixes routed in round 2 (below).

**New tokens: none. New glyphs: none. One new element:** the editable branch line in the new-chat pane (§1). Glyphs drawn: `─ │ ╭ ╮ ╰ ╯ ├ ┤ ● ○ ✓ › … · ∙ ↑ ↓`, all in DESIGN §5. Speaker labels use DESIGN 7.24's `speaker.you` / `speaker.claude`.

Code facts this spec relies on (routed by the manager, round 2): WT.K returns `"<b>" is not a valid branch name.`, `folder <last part> already exists`, `Worktree is locked.` when the lock has no reason, wraps git failures as `git worktree: <stderr line>`, and lists untracked files one by one (`status.showUntrackedFiles=all`), so `changed` counts files. WT.T checks T3 branch names with WT.K's `ValidateBranch` before `t3` runs, so a T3 start gets the same branch errors as an own start.

## 1. Elements

| Element | Reuses | Tokens | New, and why |
|---|---|---|---|
| Palette entry "New chat in a worktree" | `Actions()` row with `Command: true`, listed by `paletteBlock` (DESIGN 7.8) | as 7.8 | action `worktree.new` (§2) |
| New chat in a worktree: pane | the chat pane in "new" mode (`newChat`, `pane.go:121`, `:185`); panel title "[4] New chat in <project>" unchanged | as 7.3 New chat | `chat.worktree bool` and `chat.branch textinput.Model` on the new chat |
| Its header | `headerLine` new-chat fields, `giveWay` | "+ new chat in a worktree" `fg` (short "+ new chat"), provider `fgB`, " · model" `muted`, "M changes model" `muted` | first field's long text only |
| Field lines (2, under the rule) | `cols(iw, false, false, cw(label, sMuted, 8), …)`, the detail-field form (`viewpane.go:609`) | label `muted`; branch `fg`; folder `muted` | **New: the editable branch line.** A `textinput.Model` with `Prompt ""`, drawn after "branch  " the way the filter line draws `FilterInput.View()` (7.3); cursor `primary`. Opens holding `worktree.NewBranch()`, cursor at the end. "folder" is fixed text per chat kind (§3), cut with `cut`: the pane runs no git call before the start, so it names neither the base branch nor the exact path (the header shows the folder once the chat starts) |
| Help or error slot | `wrap` + `cols(… ce(l, st))`, as today's new-chat sentence (`pane.go:187`) | help `muted`; error `error`; next step `muted` | one slot after a blank line: the help sentence, or after a refused start the error and its next step (§3) |
| Focus | `setFocus` | branch line focused: panel [4] border `primary`, [5] `border`; box focused: as today | **New focus scope `typing/branch`.** Opens on the branch line. `enter` (`branch.next`) moves to the box; `shift+tab` (`focus.prev`) in the box goes back to the branch line while the chat is a new worktree chat; `esc` (`box.leave`) leaves as from the box. A refused start whose error text starts with `branch ` or `folder `, or ends with ` is not a valid branch name.`, puts focus on the branch line (string match, because remote replies carry only the text; own and T3 alike, since WT.T validates T3 names with `ValidateBranch`). Any other error keeps the box. The message goes back into the box (today's `onStart`) |
| Start | `startChat` → `StartInWorktree(…, branch)` when `be.(data.WorktreeStarter)` | - | the branch is trimmed; an empty branch line gives the invalid-name error with `""` |
| Not a git repository | (a) before the pane: `flash(…, true)` when the Git view's cached log for this project (`GitLog.NotRepo`, `data/git.go:144`, loaded through the project's backend, so remote projects too) says so; (b) otherwise the pane opens and the start returns "Not a git repository." into the slot | `error` | (a) uses 7.15's sentence; no new git call before the pane |
| Header tag of a worktree chat | `headerLine` field between the badge and provider · model, `giveWay` | branch `fg`, " · " + folder last part `muted`; removed: " · worktree removed" `warning` | **New field** (pr 3, keep, placed before provider · model so it gives way first). Shown when `Thread.Worktree != ""`. Long = "<b> · <folder>" (only "<folder>" when `Branch == ""`). Short = the branch cut with `cutStart` to n = iw − rlen(status) − 16 cells (at least 8), which leaves provider · model 12 cells. Give way: age drops, the tag goes short, then provider · model is cut (flex). "worktree removed": only for chats on this machine (`!be.Machine().Remote`), when `os.Stat(Worktree)` fails at chat load, never per frame; `keep`, never shortened. A chat on another machine always shows the long or short tag; if its folder is gone, its own serve refuses a send with the §3 sentence |
| Chats row tag | `chatRow` (`rows.go:142`) | `muted` | **New column** after the title when `Thread.Worktree != ""` (the header's condition). Text = `Branch`, else the folder's last part. Width n = `min(rlen(text) + 1, 9)` when iw < 34, `min(rlen(text) + 1, 13)` when iw ≥ 34; the text is `" " + cutStart(text, n − 1)`. From SW 60 it takes the model column's 13 cells. The folder is not in the row at 80 and 120 (room for one tag); the header and E (7.22) show both. Live, waiting and over-memory rows keep today's layout and drop the tag |
| Branches key hint | Git › Branches key row (`tabs.go:277`) | key `fgB`, label `muted` | `@worktree.remove` "remove", priority 1, right after the first binding (one word so all priority-1 hints fit 80 columns: 76 cells), only when the selected branch has a linked worktree and the project is on this machine (not the main checkout) |
| Branches rows | `branchRow`, unchanged | unchanged | none. Below cw 100 the worktree column stays hidden (7.15); the key hint and the side detail's "worktree" field name it. From cw 100 (120 columns, sidebar hidden) the column shows it. After a removal the row stays, worktree cell empty |
| Remove confirm box | the Guard stop box: `box(bw, bh, title, "", true, body)` + `overlay` over the cleared area, choices `cols(bw-2, i == cur, true, sp(1), cs(lbl, sFg), sp(1))` (`guard.go:968-1036`) | border `primary`, title `fgB`, "branch " `muted` + branch `fgB`, path `muted`, text `fg`, second line `muted`, cursor row `sSel` | bw = `min(72, W − 4)`, centred; height = lines + 2; cursor on the first choice. Title "Remove worktree " + folder last part, cut with `cut` to bw − 6. Branch line: `cutStart(b, cwid − 7)`, cwid = bw − 4. Path: `fish(homePath(p), cwid)`. Before the box opens, `os.Stat(path)` on this machine picks the confirm text: present or missing (§3) |
| Second confirm (dirty) | same box | count `error`; reason `fg`; paths `fg`, indent 2, `cutStart` to cwid − 2; "and K more" `muted`; branch line `muted` | first 5 of `changed`, in git's order. **Cursor starts on Cancel** (new): a stray enter must not delete files |
| Removing | same box, `spinnerLine()` (the user's set; drawn `●∙∙`) | `muted` | choices replaced; esc hides the box, the removal goes on (the Guard stopping form) |
| Refused, error | same box, the Guard refused form (`guard.go:1012`) | first line `error`; then `muted` / `fg` | §3. A `git worktree: …` error is shown on at most 2 lines, hard-wrapped at cwid (paths have no spaces); when longer than 2 × cwid, it keeps `git worktree: ` and `cutStart`s the rest to 2 × cwid − 14, so the cause at the end stays |
| Result | `flash` | removed: `fg` (new `statusStyle` case, like the help editor's Saved); refusals before the box: `error` or `warning` | the git log reloads (`refresh`) |

## 2. Keys and Help (actions; WT.U adds them to `actions.go`)

| Action | Keys | Scope | Help group | Help text | Command |
|---|---|---|---|---|---|
| `worktree.new` | `B` | `browse/any` | Chat (`gChat`), after `chat.new` | "New chat in a worktree" | true |
| `worktree.remove` | `D` | `browse/git` (acts on Branches only; elsewhere it does nothing) | Git (`gGit`), after `git.copy` | "Remove the selected branch's worktree" | false |
| `branch.next` | `enter` | `typing/branch` | Chat (`gChat`), after `worktree.new` | "Use this branch, then write the message" | false |
| `box.leave` | `esc` (unchanged) | adds `typing/branch` | unchanged | unchanged | unchanged |

These are three new Help rows, so `help-80.txt`, `help-200.txt` and the `help-edit-*` goldens change (manager adds them to WT.U's Owns).

Clash check (against `actions.go` at a987f5b and `Reserved()`): `B` and `D` are bound by no action and no component KeyMap (`list` and `viewport` use lower-case `b`, `d`, `u`, `f`). **`typing/branch` joins textinput's reserved scopes**: `const in = "typing/filter, typing/palette, typing/branch"` (`actions.go:242`), so the textinput editing keys are reserved there; none of them is `enter` or `esc`. `TestWorktreeKeysNoClash` = the existing clash test with these rows and that scope.

Key rows (7.4 grammar, priorities in brackets):
- **Branch line:** `@branch.next` use branch (1), `@box.leave` leave (1), `esc z` sidebar (1, collapsed only), `@palette` commands (2), `esc ?` help (1), `@quit.force` quit (2). No pane hint: `tab` is not bound on the branch line; enter is the way forward.
- **Box, new worktree chat:** today's box row (`overlays.go:407`) with `@focus.prev` branch (2) after send: `@chat.send` send (1), `@focus.prev` branch (2), `ctrl+j` new line (2), `@box.leave` leave box (1), `@focus.next` pane (3), `esc z` sidebar (1, collapsed only), `@palette` commands (2), `esc ?` help (1), `@quit.force` quit (2).
- **Chats, Projects:** add `@worktree.new` worktree chat (3) after `@chat.new` new chat.
- **Git › Branches:** `@worktree.remove` remove (1) after `@open`, only as in §1.
- **Remove box:** `j/k` move (1), `@open` choose (1), `@overlay.close` cancel (1), `@help` help (1). Removing, refused, error: `@overlay.close` close (1), `@help` help (1).

## 3. Copy, every state

`<b>` branch, `<folder>` the worktree folder's last part, `<path>` its path (`homePath`, `fish` to fit), `<project>` the project title, `<project path>` its path (`homePath`), `<machine>` = `machineName(be)` of the chat's backend ("this Mac" on this Mac, the remote's label otherwise), `<N>` file count, `<K>` N − 5. Next steps name keys that work from where focus is.

| State | Where | Text (style) | Source |
|---|---|---|---|
| Opened, branch line focused | pane | fields `branch  <b>` / `folder  <folder text>`; help "Keep this name or type your own, then press enter to write the first message." (`muted`) | new |
| Box focused | pane | fields as above (no cursor); help "Type the first message and press enter. It starts a chat on the new branch <b>, cut from the current branch (or commit), in its own worktree, with <prov> · <model>." (`muted`) | today's sentence, extended |
| folder, own chat on this machine | field | "made by tec-h, under " + `fish(homePath(worktree.Root()))` cut to fit, so the last part `worktrees` stays (default `~/.local/share/tec-h/worktrees`; `XDG_DATA_HOME` moves it) (`muted`) | plan Global constraints |
| folder, T3 chat | field | "chosen by T3, under ~/.t3/worktrees" (`muted`) | T3 picks its own folder |
| folder, own chat on another machine | field | "made by tec-h on <machine>" (`muted`); that machine's root is not known here | plan Global constraints |
| Branch exists (own and T3) | slot, focus branch line | "branch <b> already exists" (`error`) / "Type another name, then press enter." (`muted`) | plan copy (WT.K; T3 via `ValidateBranch`) |
| Invalid name (own and T3) | slot, focus branch line | "\"<b>\" is not a valid branch name." (`error`) / "Branch names can't have spaces, \"..\" or a leading \"-\"." (`muted`) | new; WT.K returns the first line |
| Folder clash | slot, focus branch line | "folder <folder> already exists" (`error`) / "Type another name, then press enter." (`muted`) | plan copy; `<folder>` = last part (WT.K) |
| T3 too old | slot, focus box | "this machine's t3 cannot start a chat in a worktree" (`error`) / "Update T3 on <machine>, or press esc, then n for a chat in the main checkout." (`muted`) | plan copy + next step; a remote T3 returns the same first line, and `<machine>` names it |
| Remote tec-h too old to start | slot, focus box | "this machine's tec-h cannot start a chat in a worktree" (`error`) / "Install the new tec-h on <machine>, or press esc, then n for a chat in the main checkout." (`muted`) | plan copy + next step |
| Not a git repository, at start | slot, focus box | "Not a git repository." (`error`) / "<project> is not kept in git, so it has no branches. Press esc, then n for a normal chat." (`muted`) | plan copy + next step |
| Not a git repository, known before | status bar | "<project> is not a git repository." (`error`) | DESIGN 7.15 sentence |
| Any refused start | status bar | "Couldn't start the chat: <err>" (`error`) | today's `onStart` |
| Older remote started it in the main checkout | status bar | "Started in the main checkout: tec-h on <machine> is older. Update it to use worktrees." (`warning`) | plan copy (`StartResult.Note`) |
| Header tag | header | "<b> · <folder>"; short "<b>" cut at its start | plan WT.U |
| Worktree removed (this machine only) | header | "<b> · worktree removed" (`worktree removed` `warning`) | Q8 |
| Send to a removed worktree (own chat) | status bar | "This chat's worktree <folder> was removed. Start a new chat." (`error`); the text goes back into the box | plan copy |
| Branches key hint | key row | "D remove" | new |
| D on a branch with no worktree | status bar | "This branch has no worktree." (`warning`) | new |
| D on the main checkout | status bar | "Can't remove the main checkout." (`error`) | plan copy |
| D on another machine's project | status bar | "Remove it on <machine>: open tec-h there." (`warning`) | plan copy |
| Confirm, folder present | box | title "Remove worktree <folder>"; "branch " (`muted`) + "<b>" (`fgB`); "<path>" (`muted`); blank; "Removes this folder from disk. The branch <b> and its commits stay." (`fg`); "If the folder has uncommitted or untracked files, you are asked again." (`muted`); blank; "Remove the worktree" / "Cancel" | new |
| Confirm, folder deleted by hand | box | same top lines; "The folder is already gone. Removing clears git's record of it. The branch <b> and its commits stay." (`fg`); blank; "Remove the worktree" / "Cancel". Own worktree: WT.K prunes and returns success → the "Removed" result below | new |
| Folder deleted by hand, T3 worktree | box, after the confirm | "Couldn't remove the worktree." (`error`); "worktree folder <path> is gone and its repository is unknown" (`muted`, WT.K text, `cutStart` to fit 2 lines); "esc closes. Then run git worktree prune in <project path> to clear it." (`fg`) | WT.K text + next step |
| Second confirm | box | same top lines; blank; "<N> files will be lost." ("1 file will be lost.") (`error`); "They are uncommitted or untracked, so no commit has them." (`fg`); up to 5 paths (`fg`); "and <K> more" (`muted`); "The branch <b> and its commits stay." (`muted`); blank; "Delete <N> files and remove the worktree" ("Delete 1 file and …") / "Cancel" (cursor). `<N>` counts files: WT.K lists untracked files one by one | new |
| Removing | box | "<spinner> Removing the worktree…" (`muted`); "esc hides this box; the removal goes on and the status bar says how it ended." (`muted`) | Guard stopping form |
| D while a hidden removal runs | status bar | "Still removing the worktree <folder>. The status bar says when it ends." (`warning`); no new box | new (R2.WT.U.F1) |
| Hidden removal ends dirty, no other box open | box | the second confirm comes back, cursor on Cancel; the "Still removing" flash is cleared | new (R2.WT.U.F1) |
| Hidden removal ends dirty under another box | status bar | "Worktree <folder> has <N> uncommitted or untracked files. Press D again to choose." ("1 uncommitted or untracked file") (`warning`) | new (R2.WT.U.F1) |
| Hidden removal fails | status bar | "Couldn't remove the worktree: <reason>" (`error`) | new (R2.WT.U.F1) |
| Removed, branch kept | status bar | "Removed worktree <folder>. Branch <b> kept." (`fg`) | new |
| Locked, with reason | box | "Worktree is locked: <reason>" (`error`); "Nothing was removed. Unlock it with git worktree unlock, then try again." (`muted`) | plan copy + next step |
| Locked, no reason | box | "Worktree is locked." (`error`); same second line | new; WT.K returns it |
| Chat running there | box | "A chat is running in this worktree. Stop it first." (`error`); "Nothing was removed." (`muted`) | plan copy |
| Error | box | "Couldn't remove the worktree." (`error`); WT.K's "git worktree: <stderr line>" (`muted`, ≤ 2 lines, end kept, §1); "esc closes. Then press r to see what is left." (`fg`) | new; Guard's "esc closes" form |

## 4. Sizes and goldens

Drawn at 80 × 24 and 120 × 40, dark, with a Light toggle for every frame, plus four frames always light (new, exists, dirty, error at 80). Suggested goldens for WT.U at 80 and 120: `worktree-new`, `worktree-new-box`, `worktree-exists`, `worktree-invalid`, `worktree-t3-old`, `worktree-notgit-start`, `worktree-notgit`, `worktree-header`, `worktree-header-long`, `worktree-removed`, `worktree-branches`, `worktree-confirm`, `worktree-dirty`, `worktree-removing`, `worktree-kept`, `worktree-locked`, `worktree-locked-noreason`, `worktree-gone`, `worktree-gone-t3`, `worktree-running`, `worktree-error`; plus `worktree-branches-wide-120` (sidebar hidden); plus the changed `help-80`, `help-200` and `help-edit-*`.

## 5. What is new, in one list

1. Actions `worktree.new` (B), `worktree.remove` (D), `branch.next`; focus scope `typing/branch` (also a textinput reserved scope); three Help rows.
2. The editable branch line and the folder line in the new-chat pane; the help-or-error slot; the branch-reason focus rule.
3. Header tag (branch · folder, short branch cut at its start, "worktree removed" on this machine only).
4. Chats row branch column (9 or 13 cells; model column from SW 60).
5. Remove box states on the Guard stop box: confirm (folder present or gone), second confirm with Cancel as the default, removing, refused (locked with and without reason, running), errors (T3 folder gone, git failure).
6. Copy marked new in §3; `statusStyle` shows the "Removed worktree" flash in `fg`.
