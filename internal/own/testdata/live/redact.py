"""Redact live fixture captures in place (R3.1.A). Idempotent: re-running on redacted files changes nothing.

Usage: python3 -I redact.py [--standins <file.sed>] <dir>...
Each <dir> holds stdout.jsonl (CLI -> us) and stdin.jsonl (us -> CLI); the provider comes from the dir name
(claude-* or codex-*). Home, user name and temp paths come from this machine; the stand-in map (s/a/b/g lines,
kept outside the repo) is optional. No private word is written in this file.
"""
import getpass, json, os, re, sys

R = "<redacted>"
HOME, USER = os.path.expanduser("~"), getpass.getuser()
TMP = re.compile(r"/private/var/folders/[^/\"]+/[^/\"]+/T/tmp\.[A-Za-z0-9]+")
BUILTIN_MCP = {"codex_apps"}
ID_PREFIXES = ("msg_", "toolu_", "call_", "rs_", "req_")


def walk(v, f):
    if isinstance(v, dict):
        return {k: f(k, walk(x, f)) for k, x in v.items()}
    if isinstance(v, list):
        return [walk(x, f) for x in v]
    return v


def claude(m):
    t, st = m.get("type"), m.get("subtype")
    if t == "system" and st == "hook_response":
        for k in ("output", "stdout", "stderr"):
            if m.get(k):
                m[k] = R
    if t == "control_response" and isinstance(m["response"].get("response"), dict):
        r = m["response"]["response"]
        if "commands" in r:  # initialize: the account's skills, agents and login
            r["commands"], r["agents"] = [], []
            r["account"] = {k: R for k in r["account"]}
            r["account"]["email"] = "user@example.invalid"  # .invalid: ship-scan's email rule skips it
    if t == "system" and st == "init":
        m["tools"] = [x for x in m["tools"] if not x.startswith("mcp__")]
        m["mcp_servers"], m["slash_commands"], m["skills"], m["plugins"] = [], [], [], []
        m["agents"] = ["general-purpose"]
        m["messaging_socket_path"] = "/tmp/cc-socks/1.sock"
    if t == "user":
        for c in m["message"].get("content") or []:
            if isinstance(c, dict) and c.get("type") == "text" and c["text"].startswith("Base directory for this skill"):
                c["text"] = "Base directory for this skill: " + R
    return walk(m, lambda k, v: R if k == "signature" and isinstance(v, str) else v)


def codex(m):
    def f(k, v):
        if isinstance(v, dict) and v.get("type") == "commandExecution" and re.search(r"/\.(codex|claude)[^/]*/", v.get("command", "")):
            v["aggregatedOutput"] = R  # output of reads outside the temp project
        if k == "instructionSources":
            return [R]
        if k == "serverName":
            return "example-host.local"
        if k in ("installationId", "planType") and v is not None:
            return R
        return v
    return walk(m, f)


def names(all_msgs):
    """Skill, reference-file and MCP server names seen in the capture -> neutral stand-ins."""
    skills, refs, mcps = [], [], []
    for p, msgs in all_msgs:
        for m in msgs:
            s = json.dumps(m)
            if p == "claude":
                for c in ((m.get("message") or {}).get("content") or []) if m.get("type") == "assistant" else []:
                    if isinstance(c, dict) and c.get("type") == "tool_use" and c.get("name") == "Skill":
                        skills.append(c["input"].get("skill", ""))
            skills += re.findall(r"/skills/([A-Za-z0-9._:-]+)/", s)
            refs += re.findall(r"/skills/[A-Za-z0-9._:-]+/references/([A-Za-z0-9._-]+)", s)
            if m.get("method") == "mcpServer/startupStatus/updated":
                mcps.append(m["params"].get("name", ""))
    out = {}
    for found, base, sep in ((skills, "example-skill", "-"), (refs, "example", "-"), (mcps, "example_mcp", "_")):
        n = 0
        for x in dict.fromkeys(found):
            if not x or x.startswith("example") or x in BUILTIN_MCP:
                continue
            n += 1
            stand = base + ("" if n == 1 else f"{sep}{n}")
            if base == "example":
                stand += os.path.splitext(x)[1]
            out[x] = stand
    return out


def text_rules(name_map):
    rules = [(TMP, "/tmp/project"),
             (re.compile(r"-private-var-folders-[A-Za-z0-9_-]+?-T-tmp-[A-Za-z0-9]+"), "-tmp-project"),
             (re.compile(r"/private/tmp/claude-\d+"), "/tmp/claude"),  # Claude's per-uid temp dir
             (re.compile(re.escape(HOME)), "/Users/example"),
             (re.compile(r"/\.claude-[A-Za-z0-9_-]+/"), "/.claude/")]
    for k in sorted(name_map, key=len, reverse=True):
        rules.append((re.compile(r"(?<![\w-])" + re.escape(k) + r"(?![\w-])"), name_map[k]))
    rules.append((re.compile(re.escape(USER), re.I), "example"))
    return rules


def fix_chunks(chunks, rules):
    """Apply rules to text cut across stream chunks [(dict, key)]: rewrite the joined text, keep the chunk count."""
    joined = "".join(d[k] for d, k in chunks)
    for rx, rep in rules:
        spans = [(x.start(), x.end()) for x in rx.finditer(joined)]
        if not spans:
            continue
        pos = 0
        for d, k in chunks:
            new = []
            for i, ch in enumerate(d[k], pos):
                sp = next((s for s in spans if s[0] <= i < s[1]), None)
                if sp is None:
                    new.append(ch)
                elif i == sp[0]:
                    new.append(rep)
            pos += len(d[k])
            d[k] = "".join(new)
        joined = "".join(d[k] for d, k in chunks)


def stream_groups(p, msgs):
    groups, done = {}, []
    for m in msgs:
        if p == "claude" and m.get("type") == "stream_event":
            ev = m["event"]
            if ev.get("type") == "message_start":  # block indexes restart per message
                done += [groups.pop(key) for key in [g for g in groups if g[0] == "c"]]
            d = ev.get("delta") or {}
            k = {"input_json_delta": "partial_json", "text_delta": "text"}.get(d.get("type"))
            if k:
                groups.setdefault(("c", ev.get("index"), k), []).append((d, k))
        if p == "codex" and m.get("method", "").endswith("/delta") and isinstance((m.get("params") or {}).get("delta"), str):
            groups.setdefault(("x", m["params"].get("itemId")), []).append((m["params"], "delta"))
    return done + list(groups.values())


def stand_in(prefix, fmt, ids, count, keep):
    def g(mo):
        s = mo.group(0)
        if keep.fullmatch(s):
            return s
        if s not in ids:
            count[prefix] = count.get(prefix, 0) + 1
            ids[s] = fmt.format(count[prefix])
        return ids[s]
    return g


def scrubber(rules, ids, count):
    """One function for every decoded string (keys too): rules, then UUID and prefixed-id stand-ins."""
    uuid = re.compile(r"(?<![0-9A-Za-z])[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(?![0-9A-Za-z])")
    uuid_fn = stand_in("uuid", "00000000-0000-4000-8000-{:012d}", ids, count, re.compile(r"00000000-0000-4000-8000-\d{12}"))
    pre_rx = [(re.compile(r"(?<![0-9A-Za-z_])" + pre + r"[0-9A-Za-z]{16,}(?![0-9A-Za-z])"),
               stand_in(pre, pre + "{:016d}", ids, count, re.compile(pre + r"\d{16}"))) for pre in ID_PREFIXES]

    def fn(s):
        for rx, rep in rules:
            s = rx.sub(rep, s)
        s = uuid.sub(uuid_fn, s)
        for rx, g in pre_rx:
            s = rx.sub(g, s)
        return s
    return fn


def deep(v, fn):
    if isinstance(v, dict):
        return {fn(k): deep(x, fn) for k, x in v.items()}
    if isinstance(v, list):
        return [deep(x, fn) for x in v]
    return fn(v) if isinstance(v, str) else v


def self_test():
    fn = scrubber(text_rules({"foo-skill": "example-skill"}), {}, {})
    got = deep({"t": "Skills:\nfoo-skill and /x/skills/foo-skill/SKILL.md\tfoo-skill"}, fn)["t"]
    assert got == "Skills:\nexample-skill and /x/skills/example-skill/SKILL.md\texample-skill", got
    assert fn("toolu_01ABvE8szyXzvLfQ6hLKFXPy\n") == "toolu_0000000000000001\n"
    assert fn("/private/tmp/claude-501/-tmp-project/x") == "/tmp/claude/-tmp-project/x"


def main(argv):
    self_test()
    standins = []
    if argv[:1] == ["--standins"]:
        for line in open(argv[1]):
            if line.startswith("s/"):
                a, b = line.rstrip("\n").split("/")[1:3]
                standins.append((re.compile(a), b.replace("\\", "")))
        argv = argv[2:]
    files = [(d, "codex" if os.path.basename(d.rstrip("/")).startswith("codex") else "claude", side)
             for d in argv for side in ("stdout", "stdin")]
    loaded = [(p, [json.loads(l) for l in open(f"{d}/{side}.jsonl") if l.strip()]) for d, p, side in files]
    rules = text_rules(names(loaded)) + standins
    fn = scrubber(rules, {}, {})
    out = []
    for (d, p, side), (_, msgs) in zip(files, loaded):
        if side == "stdout":
            for g in stream_groups(p, msgs):
                fix_chunks(g, rules)
            msgs = [(claude if p == "claude" else codex)(m) for m in msgs]
        out.append((f"{d}/{side}.jsonl", "".join(
            json.dumps(deep(m, fn), separators=(",", ":"), ensure_ascii=False) + "\n" for m in msgs)))
    for path, s in out:  # write only after every file is redacted, so a failure leaves all files as they were
        open(path, "w").write(s)


if __name__ == "__main__":
    main(sys.argv[1:])
