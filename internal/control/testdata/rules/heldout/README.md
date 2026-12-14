# Held-out cases

`cases.jsonl` holds rows from the behavioral-contract tests of
[kenryu42/cc-safety-net](https://github.com/kenryu42/cc-safety-net) 2.9.6 (MIT, Copyright (c) 2026 J Liew),
dumped as `{c: command, w: cwd, e: allow|deny, u: upstream rule id}`. In the dump, HOME is `/home/u`
and the workspace is `/work/proj`.

Families left out of the dump because they are outside the destructive pack: secrets, network,
disk, unshare, redirects, mkfs, dd, awk, PowerShell, cmd, Windows shells, raw-text analysis,
paranoid mode, the recursion limit, commands that read fixture files (scripts/, lib/, compose/, docs/),
commands over 300 characters, and the 10 rows that contain `\u` escapes.

`TestHeldout` runs every row. A row whose decision differs from upstream must appear in its
`divergent` table (tec-h's decision and the reason) or its `outOfScope` table (a rule family the
pack does not port); any other mismatch fails.
