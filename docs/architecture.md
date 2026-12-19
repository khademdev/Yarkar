# Yarkar Architecture

This document is the Step 0 architecture summary for Yarkar (یارکار). It
explains how the system is put together, why the main decisions were made, and
which risks and open questions remain. The wire protocol is defined separately
in [`docs/protocol.md`](protocol.md).

## 1. Goals that shape the design

1. **Speed and small size**: cold start under 50 ms, idle RAM under 20 MB, a
   single static binary under 15 MB, and under 20 ms of added time-to-first-token
   overhead.
2. **Minimal dependencies**: the Go standard library is the default. Zero CGO.
   No Node, Python, or other runtime requirement.
3. **Safety**: the agent never changes files or runs commands without the
   permission the user granted. Model input from files or command output is
   data, not instructions.
4. **Persian-first**: Persian UI, RTL layout, correct bidi handling for mixed
   Persian/English text, Persian input normalization, and English for code,
   paths, commands, identifiers, and commit messages.

## 2. Core and clients

The core is a thin Go process. It has no UI code and no UI library. It owns the
agent loop, tools, providers, sessions, permissions, and context management.
Clients talk to it over a versioned JSON protocol on loopback.

```
  +-----------------------------------------------+
  |  yarkar core (single static Go binary)        |
  |  agent loop - tools - providers - sessions    |
  |  permissions - context management             |
  |  local server: 127.0.0.1 only, HTTP + SSE     |
  +----------------------+------------------------+
                         |  /v1 JSON protocol
       +-----------------+-------------------+
       v                 v                   v
   Embedded web UI   CLI one-shot mode   Future clients
   (go:embed HTML,   `yarkar "..."`      (TUI, desktop,
    minimal JS/CSS)                       editor plugins)
```

Why this split:

- A native client can be added later without changing the core. The protocol
  document is the contract, so a client never imports core packages.
- The web UI is the first client and is embedded with `go:embed`. It uses
  vanilla JavaScript and CSS with no bundler, no npm, no framework, no CDN, and
  no build step. It works fully offline.
- The CLI one-shot mode is a second, thin client. It starts an in-process core
  (no HTTP round trip needed), prints the response, and exits. It shows a
  one-line tip when the terminal probably renders Persian poorly; it does not
  try to shape Persian text itself in v1.

Entry modes:

- `yarkar` starts the local server, opens the browser on the UI, and keeps
  running until interrupted.
- `yarkar --no-open` starts the server only and prints its URL.
- `yarkar "<instruction>"` runs one-shot in the terminal.
- Flags: `--config <path>`, `--project <dir>`, `--lang fa|en`, `--no-open`,
  `--port <n>`, `--version`, `-h`/`--help`.

## 3. Package layout

```
cmd/yarkar/          process entry, flag parsing, wiring
internal/
  agent/             agent loop, context budget, summarization
  provider/          Provider interface, OpenAI-compatible implementation, mock
  tools/             Tool interface, registry, implementations
  permission/        rules file loader, dangerous patterns, approval flow
  server/            HTTP handlers, SSE, auth, Host/Origin checks, static embed
  session/           append-only JSONL store, replay, schema version
  config/            config loading and schema version
  i18n/              fa/en message catalogs, Persian normalization helpers
  prompt/            embedded system.md
web/                 index.html, app.js, style.css (embedded into the binary)
docs/                protocol.md, architecture.md, decisions/
evals/               small benchmark repos and runner
```

No package holds global mutable state. Every long operation takes a
`context.Context`, and every goroutine has an owner and a cancel path.

## 4. Provider abstraction

A provider streams one chat completion that may contain text and tool calls.

```go
type Provider interface {
    Stream(ctx context.Context, req Request) (Stream, error)
}

type Stream interface {
    Next(ctx context.Context) (Event, error) // io.EOF ends the stream
    Close() error
}
```

`Request` holds the system prompt, messages, tool schemas, model name, and
generation options. `Event` is a small union: text delta, tool-call delta,
usage, finish reason, or error.

v1 implements one provider: **OpenAI-compatible Chat Completions** with
streaming. It takes `base_url`, `api_key`, and `model` from config, so it works
with OpenRouter, Ollama, LM Studio, and other compatible servers. A mock
provider in `internal/provider` replays scripted streams for deterministic tests.

The interface is small on purpose. A native Anthropic provider only needs a new
`Stream` implementation; the agent loop does not change.

Trade-off: OpenAI-compatible Chat Completions is the widest common denominator,
but some providers expose richer native features (for example prompt caching
controls) through their own APIs. Those can be added later without changing the
interface.

## 5. Tool abstraction

Every tool implements one interface:

```go
type Tool interface {
    Name() string
    Description() string
    Schema() json.RawMessage        // JSON Schema for arguments
    Permission() PermissionClass    // read, write, execute, dangerous
    Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error)
}
```

- `ToolEnv` gives the tool the project root, resolved config, and a session
  approval store. It does not give the tool access to server or UI state.
- The registry is a map built at startup. Adding a tool does not touch the agent
  loop. Future plugin or MCP support can register more tools in the same
  registry; nothing for that is built now.
- Every tool result is capped at about 2000 tokens. Longer output is truncated
  with a clear marker that tells the model how to get more (for example a line
  range or a narrower search).
- Tool failures are returned to the model as structured, actionable messages,
  not stack traces, so the model can correct itself.

v1 tools:

| Tool | Permission | Notes |
|---|---|---|
| `read_file` | read | line ranges, respects `.gitignore`, refuses binary files, truncates large output |
| `edit_file` | write | exact string replacement that must match exactly once; returns a unified diff; fails loudly on ambiguity |
| `write_file` | write | new files only; fails if the path exists (use `edit_file`); returns a unified diff |
| `list_dir` | read | shallow; skips `.git`, `node_modules`, and other heavy directories |
| `run_command` | execute | timeout (default 60 s, configurable), output cap, project-root working directory, process-group kill |
| `search` | read | uses `ripgrep` when installed, otherwise a built-in Go fallback that respects `.gitignore` |

M1 shipped `read_file`, `edit_file`, and `list_dir`. M4 shipped `write_file`,
`run_command`, and `search`. All six tools are in the default registry.

## 6. Permissions and safety

Permission classes:

- `read`: auto-allowed inside the project root.
- `write`: needs user approval, with a preview (diff for edits).
- `execute`: needs user approval, with the exact command shown.
- `dangerous`: always needs explicit approval. No "allow for this session".

Dangerous patterns live in a data rules file, not in scattered conditionals:
`rm -rf`, `git push --force`, `git reset --hard`, `chmod -R`, `curl | sh`,
writes outside the project root, and paths touching `~/.ssh`, credentials, or
system directories. The file is `internal/permission/rules.toml`, embedded in
the binary with `go:embed` and loaded by the `internal/permission` package.
It has a `schema_version` (currently `1`), a non-empty `[[command_rules]]`
list, and a non-empty `[[path_rules]]` list. Each rule has a unique `name`, a
Go regular expression `pattern` (matched case-insensitively), and a
human-readable `reason` shown in the approval summary. The loader rejects a
wrong schema version, empty lists, empty fields, duplicate names, and invalid
regular expressions. Commands are also checked for redirect targets and
path-like tokens (`ClassifyCommand`); paths are checked against the rules and
for escaping the project root (`ClassifyPath`). A call classified as dangerous
uses the `dangerous` permission class.

Design rules:

- **Paths**: every file tool resolves the path, follows symlinks, and checks
  that the result stays inside the project root. The same check applies to
  `write_file` targets. After resolution, a path outside the root is denied.
- **Atomic edits**: write a temp file in the target directory, then rename.
  Preserve file mode and original line endings (LF or CRLF).
- **Approval**: the agent pauses on a `write`, `execute`, or `dangerous` tool
  call and emits an `approval.requested` event. A client answers through the
  protocol. The permission layer enforces the decision; nothing the model reads
  can grant itself permission. "Allow for this session" is stored in memory
  per session as a (tool, normalized target) grant: the resolved relative path
  for file tools, or the normalized command for `run_command`. A later call
  with the same key runs without a new approval request; a different target
  asks again. Grants are never stored for the dangerous class, are not shared
  between sessions, and are cleared when the server shuts down.
- **Process kill**: on timeout or cancel, kill the whole process group. Linux
  and macOS use a process group (`Setpgid` and a kill of `-pid`, in
  `internal/tools/proc_unix.go`); Windows assigns the process to a Job Object
  and terminates the job through stdlib `syscall` (`internal/tools/proc_windows.go`).
- **Prompt injection**: the system prompt tells the model that file contents,
  command output, and fetched text are data. The permission layer does not rely
  on the model obeying this; it checks every action itself.
- **Network**: no telemetry and no network calls except to the configured model
  endpoint. The local server listens on `127.0.0.1` only.

## 7. Context and cost management

- Token counts are approximate (character and word heuristics tuned for Persian
  and English). No heavy tokenizer is bundled. The model window is set with
  `context_window_tokens` (default 128000).
- The system prompt and tool schemas stay at the start of the request and do
  not change between turns, so provider prompt caching can work.
- When the context passes about 70% of the model window, older turns are
  summarized into one summary message. The system prompt, tool schemas, and
  recent turns stay intact, and a tool call is never split from its results.
  If the provider still rejects a request as too large, older turns are
  summarized and the request is retried once.
- Diffs and line-range reads are preferred over whole files.
- Usage (tokens and optional rough cost) is reported to clients through a
  `usage` event and shown as a small indicator in the UI.

## 7.1 Loop robustness

- Transient provider errors (HTTP 429, 408, 5xx, and network or stream-read
  failures) are retried up to 3 times with exponential backoff (250 ms, 500 ms,
  1 s; capped at 4 s). A retry happens only while no streamed text has reached
  callbacks, so output is never duplicated. Retries honor context cancellation
  and report through the `OnRetry` callback. Auth errors, 4xx validation
  errors, context overflow, and unknown errors are never retried.
- When the step limit is reached the run fails with a clear error that names
  the limit, and emits a final `usage` event first so spent tokens are not
  lost. A model that finishes with `finish_reason: "tool_calls"` but sends no
  tool calls fails with a clear error instead of ending silently.
- `run.completed` reports the model's actual final `finish_reason`, so a
  truncated answer (`length`) is visible to clients and is not reported as
  `stop`.

## 8. Sessions and config

- **Sessions**: append-only JSONL under `~/.yarkar/sessions/<session-id>.jsonl`.
  Each record carries `schema_version` and a monotonically increasing `seq`.
  Sessions are resumable: loading a session replays its records and rebuilds
  state. The same event sequence feeds SSE replay, so persisted history and live
  events use one format.
- **Config**: TOML with a `schema_version` field. Precedence from lowest to
  highest: `~/.yarkar/config.toml`, then `<project>/.yarkar/config.toml`, then
  environment variables (`YARKAR_BASE_URL`, `YARKAR_API_KEY`, `YARKAR_MODEL`,
  `YARKAR_LANG`, `YARKAR_PORT`). The optional `command_timeout_seconds` field
  (1-600, default 60) bounds one `run_command` call; a per-call
  `timeout_seconds` can shorten it but not exceed it. The optional
  `context_window_tokens` field (1000-10000000, default 128000) sets the model
  context window used for summarization. API keys come only from environment variables;
  a config file that defines `api_key` is rejected. Keys are never printed,
  logged, or returned by the protocol. `GET /v1/health` and any error message
  never include secret values.
- **Unknown config keys**: ignored with a warning when possible; an unsupported
  `schema_version` fails with a clear message.

## 9. Persian-first and i18n

- All user-facing strings live in embedded message catalogs: `fa` (default)
  and `en` (secondary). Logic code never hard-codes user-facing text.
- **Input normalization** runs at the edge, before text reaches the model or a
  tool: Unicode NFC, Arabic-to-Persian letter folding (`ي` to `ی`, `ك` to `ک`,
  and similar variants), and Persian/Arabic-Indic digits mapped when needed.
  Normalization never touches code blocks, file contents, paths, or identifiers;
  those are masked or skipped during normalization.
- **Output**: the internal system prompt is English and tells the model to
  reply in Persian unless the user writes in another language, while keeping
  code, identifiers, paths, commands, and commit messages in English. Persian
  digits are used in Persian prose; Latin digits stay inside code and paths.
- **Web UI**: `<html lang="fa" dir="rtl">`. Inline English fragments use
  `<bdi>`. Code blocks, file paths, diffs, and commands use `dir="ltr"` with
  `unicode-bidi: isolate`. Markdown rendering streams without reflowing or
  flickering RTL text.
- **Fonts**: a system font stack with a Persian-capable fallback. No font is
  embedded in v1. A subsetted OFL Persian font (for example Vazirmatn woff2)
  can be added later after its binary size impact is measured and approved
  (see ADR 0001).

## 10. Server and client protocol

The local server is built on `net/http` with Server-Sent Events for streaming.
It listens on `127.0.0.1` only, on an ephemeral port per run by default; the
optional `port` setting in config fixes the port when a user needs it. It generates a random per-run auth token, passes it to the browser
through the opened URL, sets an HttpOnly cookie, and validates `Host` and
`Origin` on every request to block DNS rebinding and CSRF. The full contract is
in [`docs/protocol.md`](protocol.md); it is written before implementation and
future clients must be implementable from it alone.

## 11. Cross-platform plan

- Linux, macOS, and Windows on amd64 run the full race-enabled test suite in
  CI on every PR; amd64 and arm64 are also checked by CI cross-compile.
- `filepath` for all path handling, including Windows drive letters and
  case-insensitivity assumptions kept conservative.
- Original line endings (LF or CRLF) are detected per file and preserved on
  edit.
- Command execution has a Windows-safe path; no reliance on POSIX shells or
  `sh -c` on Windows.
- Platform-specific code is isolated in files with build tags and kept as small
  as possible.

## 12. Performance plan

Targets are measured, not estimated, at every milestone:

| Metric | Target |
|---|---|
| Cold start | < 50 ms |
| Idle RSS (core process) | < 20 MB |
| Static binary size | < 15 MB |
| Added time-to-first-token overhead | < 20 ms |

A reproducible benchmark script lives in the repo and runs on every milestone
and on PRs that touch startup, the agent loop, or the server. If a target is
missed, the report says so and gives the cause and a proposed fix.

Measured with `scripts/bench.sh ./bin/yarkar` on Windows amd64 (go1.27.4),
three runs for M5 (2026-12-19):

| Metric | Target | M4 | M5 (range of 3 runs) |
|---|---|---|---|
| Binary size | < 15 MB | 11.80 MB | 11.84 MB (+0.04 MB) |
| Cold start median (`--version`, 20 runs) | < 50 ms | 24.79 ms | 44.45–48.44 ms |
| Cold start avg | < 50 ms | 30.63 ms | 47.06–59.49 ms (one run over target under host load) |
| Cold start min | < 50 ms | 21.64 ms | 34.84–39.95 ms |
| Idle server RSS (WorkingSet64) | < 20 MB | 8.01 MB | 7.80–7.86 MB |
| Peak RSS upper bound | — | unavailable on Windows | unavailable on Windows |

The median, min, binary size, and idle RSS stay under target. The average is
close to 50 ms and one run went over it under host load; the cold-start change
from M4 is not explained by code size (+0.04 MB) and needs a clean-host
re-measurement. Added time-to-first-token overhead is not measured separately;
local file tools do no network work and the agent loop adds no blocking I/O
before the provider request.

## 13. Dependencies

Aim: fewer than 5 direct dependencies, each justified in writing.

Approved list (see ADR 0001 and ADR 0002):

| Dependency | Why | Why stdlib is not enough |
|---|---|---|
| `github.com/BurntSushi/toml` | Parse `config.toml` | The standard library has no TOML parser; a hand-written parser would be a maintenance risk for little gain. Pure Go, no CGO, small. |
| `golang.org/x/text` | Unicode NFC for Persian input normalization | The standard library has no Unicode normalization; a hand-written table would be incomplete and hard to maintain. Pure Go, no CGO. |

Everything else uses the standard library: `net/http` for the server, `go:embed`
for web assets and catalogs, `encoding/json` for the protocol, `os/exec` for
commands, and `context` for cancellation. `ripgrep` is an optional external
binary for `search`; it is not a Go dependency and the tool works without it.
This gives two approved dependencies, well under the limit of five.

## 14. Testing and evals

- Unit tests: `edit_file` exact-match and ambiguity cases, path traversal with
  symlinks, permission rules, context truncation and summarization, Persian
  normalization, and SSE event encoding.
- Persian-specific tests: `ي`/`ی` and `ك`/`ک` folding, ZWNJ preservation, digit
  conversion, and mixed RTL/LTR strings through the full pipeline.
- An offline integration test uses the mock provider with scripted streaming
  and tool calls, so the agent loop is deterministic. Mocks never replace a real
  end-to-end run against a real provider.
- M5 security hardening tests cover rule bypasses (quoted flags, `.exe`
  suffixes, interpreter paths, plain-token protected names), path and symlink
  escapes, Windows traversal, prompt-injection attempts in the agent loop, and
  binary-input normalization. Fuzz tests exist for rule normalization and
  classification, tool argument decoding, and i18n normalization.
- CI runs the full check set (gofmt, vet, staticcheck, `go test -race`, build)
  on Linux, macOS, and Windows amd64, plus six cross-compile jobs.
- `evals/` holds 10 small, realistic bug-fix tasks (small Go, JS, and Python
  repos) and a runner that reports pass rate. It is built in M5 and treated as
  a first-class deliverable. Runner tests use the mock provider; every fixture
  is checked to fail before a fix. A full run of the 10 tasks against a real
  model provider is still pending a working provider API key.

## 15. Risks and trade-offs

- **Persian text in terminals**: most terminals lack joining and bidi. Mitigated
  by recommending the web UI and not hacking shaping in v1.
- **Bidi in streaming markdown**: partial markdown can flip punctuation
  direction. Needs careful isolation and incremental rendering rules in M3.
- **Windows process control**: process groups behave differently. M4 added a
  Job Object path in `internal/tools/proc_windows.go`; CI runs the Windows
  tests on windows-latest, and macOS tests cover the Unix process-group path.
- **Prompt injection**: cannot be solved by prompt wording alone. The
  permission layer and path checks are the real boundary.
- **Approximate token counting**: can be off for Persian and code, so the 70%
  threshold has a safety margin and provider errors for over-limit context are
  handled gracefully.
- **Summary quality**: summarizing in Persian or English can lose detail. The
  last turns and tool state stay intact; summarization and overflow retry are
  covered by mock-provider tests. A real-provider validation run is still
  pending a working API key.
- **Binary size**: no font is embedded in v1, so size risk stays low. Adding a
  Persian font later must be measured first.
- **Config parser dependency**: one small dependency (`BurntSushi/toml`) is
  approved in ADR 0001.

## 16. Decisions (resolved)

Step 0 questions were answered and recorded in
[`docs/decisions/0001-step0-decisions.md`](decisions/0001-step0-decisions.md):

1. **TOML dependency**: use `github.com/BurntSushi/toml`.
2. **Persian font**: system font stack only in v1; no embedded font.
3. **Server port**: ephemeral port per run by default; `port` in config can fix
   it.
4. **API key storage**: environment variables only; `api_key` in a config file
   is rejected.
5. **Provider API shape**: OpenAI-compatible Chat Completions for v1.
