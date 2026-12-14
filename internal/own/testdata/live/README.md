# Live fixtures (R3.1.A)

One real turn per CLI, captured 2026-12-13 on macOS arm64 from the signed-in CLIs on `PATH`, unmodified.

| Folder | CLI | How it ran |
|---|---|---|
| `claude-2.1.346/` | Claude Code 2.1.346 | `claude -p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --permission-prompt-tool=stdio --model sonnet` |
| `codex-0.177.1/` | codex-cli 0.177.1 | `codex app-server`; `thread/start` with `approvalPolicy: "untrusted"`, `sandbox: "read-only"` |

- `stdout.jsonl`: every line the CLI wrote, in order. `stdin.jsonl`: every line we sent (requests and approval answers).
- Project: an empty temp dir holding only `README.txt` ("A sample project for test fixtures."). Prompt: "Create hello.txt containing hi, ask before writing, and use one sub-agent to read README.txt."
- Approvals: Claude `can_use_tool` allowed for file tools inside the project and `AskUserQuestion` (first option), denied otherwise (one `Bash` denial is in the file). Codex: every `item/commandExecution/requestApproval` accepted; Codex wrote no file, so there is no `fileChange` approval.
- **The Codex capture stops before the root turn ends.** The capture closed at the first `turn/completed`, which is the sub-agent thread's; the root thread's turn has `turn/started` and stays `active` (no `turn/completed`). 1.D adds a hand fixture for the root turn end from the schema.

What is in them:

| Claude | Codex |
|---|---|
| `system/init`, `control_response` to `initialize` | `initialize` response, `thread/start`, `turn/start` responses |
| `control_request can_use_tool` ×3 (`AskUserQuestion`, `Bash` denied, `Write` allowed) | `item/commandExecution/requestApproval` ×4, `serverRequest/resolved` |
| sub-agent: `Agent` tool_use, lines with `parent_tool_use_id`, `system/task_started`, `task_progress`, `task_updated`, `task_notification` | sub-agent: `item/*` `collabAgentToolCall`, `subAgentActivity` (started/completed), a second thread's `turn/started` |
| `rate_limit_event` (`rate_limit_info`: `status`, `resetsAt`, `rateLimitType`, `unifiedWindows`) | `account/rateLimits/updated` ×7, `thread/tokenUsage/updated` |
| `stream_event` (partial messages), `system/hook_started`/`hook_response`, `system/status`, `system/thinking_tokens`, `result` | `item/agentMessage/delta`, `item/started`/`completed`, `thread/status/changed`, `turn/completed` (sub-agent turn only) |

Redaction: `python3 -I redact.py --standins <stand-in map .sed> claude-<v> codex-<v>` rewrites both folders in place; it is idempotent and checks every line stays valid JSON. Text cut across stream chunks (`input_json_delta`, `text_delta`, Codex `*/delta`) is rewritten on the joined text, keeping the chunk count, so deltas still add up to the final text.

- Temp project path → `/tmp/project`; Claude temp dir `/private/tmp/claude-<uid>` → `/tmp/claude`; home → `/Users/example`; config dir `.claude-<name>` → `.claude`; user name → `example`; host name → `example-host.local`.
- UUIDs → `00000000-0000-4000-8000-<n>`; `msg_`, `toolu_`, `call_`, `rs_`, `req_` ids → `<prefix><n>`; the same original always maps to the same stand-in.
- Names: skills → `example-skill`, `example-skill-2`; skill reference files → `example.md`; MCP servers (other than built-in `codex_apps`) → `example_mcp`.
- Removed content: hook outputs, the skills/commands/agents/plugins/MCP lists in `init` and the `initialize` response, account fields (email → `user@example.invalid`), Codex `planType`, thinking signatures, skill text loaded into the chat, and the output of Codex commands that read files outside the project.
- The stand-in map (`--standins`) holds the private words and stays outside the repo.
