# Plan (board copied from plan r7, ETA cells filled for tests)

Some prose before the board.

| Not | A board |
|---|---|
| x | y |

| ID | Stage | Owner role | Model | Depends on | Done when | ETA |
|---|---|---|---|---|---|---|
| S0 | Repo scaffold | engineer A | Sonnet 5.5 | plan approved | check 0.x passes | done |
| S1 | Design phases 1-4 | designer | Opus 5.5 | S0 | build spec published | done |
| S1.C | Design check (phases 3-4) | design-checker | Fable 5.2 | S1 | APPROVED (r3) + owner gate | 15:30 (~40 min) |
| S1.R2 | Design round 2: grid fix, agent pane, palette, help, keys errors (S1b) | designer | Opus 5.5 | plan r4 approved | 1b.x checks pass | manager fills |
| S1.R2.C | Design check, round 2 | design-checker | Fable 5.2 | S1.R2 | APPROVED + owner gate | manager fills |
| S2 | Data layer + remote mode | engineer A | Sonnet 5.5 | S0 | checks 2.x pass | done |
| S2.C | Code check, data | code-checker | Opus 5.5 | S2 | APPROVED (r2) | done |
| S2b | Data additions: agent tree, task folder, ETA (2b) | engineer A | Sonnet 5.5 | plan r4 approved (parallel to S1.R2) | checks 2b.x pass | ~40 min |
| S2b.C | Code check, data additions | code-checker | Opus 5.5 | S2b | APPROVED (the devbox binary checks wait for S3/4.C) | manager fills |
| S3 | TUI + `main.go`, now with agent pane, palette, help, action registry | engineer B | Sonnet 5.5 | S1.R2.C; 2.1 + 2b.1 interfaces; 4.3 keys API | checks 3.x pass | 17:05 |
| S4 | Ghostty + build/install + keys file parser | engineer C | Sonnet 5.5 | S0; 3.1 flags; 4.3 fixed here | checks 4.x pass | manager fills |
| S3/4.C | Code check, UI + Ghostty + keys + install targets; runs the deferred binary checks of S2 and S2b | code-checker | Opus 5.5 | S3, S4 | APPROVED + owner gate | manager fills |
| S5 | QA (acceptance tests, on the staged binaries) | qa-tester | Fable 5.2 | S2b.C, S3/4.C | A1-A19 pass + owner gate | manager fills |
| S6 | Built-UI check against the Artifact | design-checker | Fable 5.2 | S5 owner gate | APPROVED + owner gate | manager fills |
| S7 | Install `[owner: deploy]` (7.1-7.3) | engineer C | Sonnet 5.5 | S6 owner gate + the owner's yes to deploy | checks 7.x pass | manager fills |
| S7.Q | QA rerun on the installed `t3c` (7.4) | qa-tester | Fable 5.2 | S7 | 7.4 passes + owner gate | manager fills |

After the board.
