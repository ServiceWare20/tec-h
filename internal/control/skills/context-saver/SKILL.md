---
name: context-saver
description: Use when the tec-h mode text says "Context saver: <level>. Follow the `## <level>` section of the `context-saver` skill", to spend fewer tokens per run at the Lite, Medium, Harsh or Aggressive level, or with the Custom or Auto set of techniques, without cutting what must never be cut.
---

# context-saver

tec-h picks one level per chat (K4.1) and names it in the mode text, which stays the same for the life of the chat so the prompt cache holds. Read only the section it names. Each level includes the levels above it, so a section restates what it adds on top of them.

Every section starts with the never-cut list (tech-modes K4.4). Those items win over anything the level turns on: when a saving would cut one of them, do not make that saving.

`CORE.md` is the task folder's context file, written by `core.sh`. Read it by path; never paste it into a message or hook output.

Reductions are estimates until the context-saver S3 trial measures them; then the Kit view shows "measured <date>".

## lite

Never cut, in any level:
- owner words verbatim
- never-list tags and gates
- checker, QA and tie-breaker full reads, model and effort
- pasted evidence in verdicts
- error output of a failing command
- security and input validation
- the bounded-runs rule

Turns on:
- Terse replies; reports of 150 words or fewer.
- Offer `CORE.md` as the first read in every brief.

Reduction: 5-15% of input tokens per agent run (estimate).
Downside: little; a terse reply can drop a reason the owner wanted. When a reason changes the decision, keep it.

## medium

Never cut, in any level:
- owner words verbatim
- never-list tags and gates
- checker, QA and tie-breaker full reads, model and effort
- pasted evidence in verdicts
- error output of a failing command
- security and input validation
- the bounded-runs rule

Turns on (with Lite):
- Builders read `CORE.md`, their own plan section and the latest verdict for their scope only (`core.sh`, work-pipeline section 3a). Checkers, QA and the tie-breaker still read in full.
- Plan history is archived to `plan-history.md`; `plan.md` keeps only the latest change block.
- `CORE.md` stays within 8,000 bytes, static parts first, so the cached prefix stays the same.
- Old tool output stays out of context: keep its file path, not its text. Re-read the file when a line is needed.

Needs context-saver part A installed: `core.sh`, work-pipeline section 3a, `plan-history.md` and the manager HANDOFF file (today they are only proposals in the context-saver task). Until they are installed, follow Lite and say in one line that Medium is not available.

Reduction: 30-50% (estimate; S3 measures it).
Downsides: a builder can miss context from another section and add a check round; a line kept out may be needed, so re-read the evidence file before you guess.

## harsh

Never cut, in any level:
- owner words verbatim
- never-list tags and gates
- checker, QA and tie-breaker full reads, model and effort
- pasted evidence in verdicts
- error output of a failing command
- security and input validation
- the bounded-runs rule

Turns on (with Lite and Medium):
- The manager restarts from `CORE.md` and its HANDOFF file at about half context.
- Subagent reports are 80 words or fewer.
- Sticky modes are trimmed to the skills the chat has used.
- Long tool output is cut to its head and tail. A failing command's error output is never cut (see the list above).
- rtk stays off until the S3 trial measures it and it is installed.

Needs context-saver part A installed, as Medium does. Until it is installed, follow Lite and say in one line that Harsh is not available.

Reduction: 45-65% (estimate).
Downsides: a restart rebuilds the prompt cache (one expensive turn); nuance is lost across restarts; cut output can hide the cause of a failure, so read the full output file when a run fails.

## aggressive

Never cut, in any level:
- owner words verbatim
- never-list tags and gates
- checker, QA and tie-breaker full reads, model and effort
- pasted evidence in verdicts
- error output of a failing command
- security and input validation
- the bounded-runs rule

Turns on (with Lite, Medium and Harsh):
- Code is read by symbol (serena or token-savior), not whole files.
- Builders get diff hunks, not whole files.
- Reports are one line.

Not available yet (K4.8): Aggressive needs a symbol reader, and none is approved until it passes its own trial and licence check (serena is GPL-3.0). Until then tec-h shows this level greyed out with "needs symbol reader". If this section is named anyway, follow Harsh (or Lite, while Harsh's needs are not installed) and say in one line that Aggressive is not available.

Reduction: 60-80% (estimate, least certain).
Downsides: more misses and fix rounds; the GPL-3.0 licence (serena) or the MCP tool-list cost; harder debugging; on short tasks it can cost more than it saves.

## custom

Never cut, in any level:
- owner words verbatim
- never-list tags and gates
- checker, QA and tie-breaker full reads, model and effort
- pasted evidence in verdicts
- error output of a failing command
- security and input validation
- the bounded-runs rule

Turn on only the techniques the mode text lists; each works as in the level section it comes from. Of several report limits, the shortest applies. A listed technique that needs context-saver part A, when part A is not installed: skip it and say so in one line.

Reduction: depends on what is on (estimate).
Downsides: those of each technique turned on, as its level section lists them.

## auto

Never cut, in any level:
- owner words verbatim
- never-list tags and gates
- checker, QA and tie-breaker full reads, model and effort
- pasted evidence in verdicts
- error output of a failing command
- security and input validation
- the bounded-runs rule

Pick per task, only from the techniques the mode text lists; each works as in the level section it comes from. Of several report limits, the shortest applies.
- What the user says they need wins over any pick ("full detail", "explain", "keep it short").
- A question or a lookup: Terse replies only.
- Building or fixing across files in a task folder: Scoped reads, Output by path, Short reports.
- A long run past half context: Restart at half.
- Debugging a failure: never Head and tail on that output.
- When unsure, pick less.

Say the picks: the first reply of each task starts with one line `Context saver picks: <names, or none>`. Repeat that line when the picks change.

Reduction: picked per task (estimate).
Downside: picks can be wrong. The never-cut list still wins.
