#!/bin/bash
# Copied unchanged (from this line down) from the context-saver task, proposals/scripts/tokens.sh (owner-approved);
# usage_test.go runs it on the fixtures so the meter is checked against the real method (C3).
# Usage: tokens.sh <session transcript dir or .jsonl>
# One tab-separated row per transcript: file, agent type, calls, sum and median of input + cache_creation + cache_read per call, sum of output.
# Same layout rules as who-ran.sh. A message id that appears more than once (one record per content block) counts once, last record wins.
# Fails loudly (stderr, non-zero) on a missing path, a jq error or no transcripts.
fail() { echo "tokens: $1" >&2; exit "${2:-1}"; }
[ -n "$1" ] || fail "usage: tokens.sh <session dir or .jsonl>" 2
J=/usr/bin/jq; [ -x "$J" ] || J=jq
case $1 in
  *.jsonl) [ -f "$1" ] || fail "no such file: $1" 2 ;;
  *) [ -d "$1" ] || fail "no such folder: $1" 2 ;;
esac
d=${1%/}; d=${d%.jsonl}
found=0
row() { # <role> <jsonl>
  local r
  found=1
  [ -f "$2" ] || { printf '%s\t%s\tno transcript\n' "$2" "$1"; return; }
  r=$("$J" -s -r --arg f "$2" --arg r "$1" '
    [.[] | select(.type == "assistant" and .message.usage)] | group_by(.message.id // .uuid) | map(.[-1].message.usage) as $u
    | ($u | map((.input_tokens // 0) + (.cache_creation_input_tokens // 0) + (.cache_read_input_tokens // 0)) | sort) as $in
    | if ($u | length) == 0 then [$f, $r, "no transcript"] else
      [$f, $r, ($u | length), ($in | add // 0),
       (if ($in | length) == 0 then 0 else (($in[(length - 1) / 2 | floor] + $in[length / 2 | floor]) / 2 | floor) end),
       ($u | map(.output_tokens // 0) | add // 0)] end | @tsv' "$2") || fail "jq failed on $2"
  printf '%s\n' "$r"
}
for m in "$d"/subagents/agent-*.meta.json; do
  [ -f "$m" ] || continue
  role=$("$J" -r '.agentType // "unknown"' "$m") || fail "jq failed on $m"
  row "$role" "${m%.meta.json}.jsonl"
done
if [ -f "$d.jsonl" ]; then
  role=main
  [ -f "$d.meta.json" ] && { role=$("$J" -r '.agentType // "unknown"' "$d.meta.json") || fail "jq failed on $d.meta.json"; }
  row "$role" "$d.jsonl"
fi
[ "$found" = 1 ] || fail "no transcripts found in $1"
