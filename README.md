# Yarkar (یارکار)

Yarkar is an open-source, Persian-first AI coding agent written in Go.

## Status

M1 (Core), M2 (Server + protocol), M3 (Web UI), M4 (Execution + safety), and
M5 (Evals + hardening) are implemented: configuration, an OpenAI-compatible streaming provider, the
agent loop, the `read_file`, `edit_file`, `write_file`, `list_dir`,
`run_command`, and `search` tools, approval for writes and commands,
dangerous-command rules with reasons, session-scoped approvals, Persian input
normalization, fa/en message catalogs, the one-shot CLI
(`yarkar "<instruction>"`), the local HTTP/SSE server on `127.0.0.1` with a
per-run token, sessions stored under `~/.yarkar/sessions`, runs, approvals,
and cancel, and the embedded web UI in `web/` (vanilla HTML/CSS/JS, no build
step, no CDN). The UI is RTL Persian with session list and history, live SSE
chat streaming, safe DOM-only markdown rendering with bidi isolation for
inline English and LTR code blocks, inline tool approval cards with diff and
command previews, "allow for this session", a danger warning for dangerous
calls, cancel, and localized Persian errors. See
[docs/architecture.md](docs/architecture.md) and
[docs/protocol.md](docs/protocol.md).

M5 adds an eval runner with 10 small bug-fix tasks in `evals/`, a context
budget with history summarization (`context_window_tokens`), retries with
backoff for transient provider errors, security hardening and fuzz tests for
permissions, paths, tools, normalization, and prompt injection, and CI tests
on Linux, macOS, and Windows.

### Evals

`evals/` contains 10 small Go, JavaScript, and Python bug-fix tasks and a
runner that reports the pass rate. It needs a working OpenAI-compatible
provider key and, for all tasks, Go, Node.js, and Python on `PATH`:

```sh
export YARKAR_API_KEY="sk-..."
export YARKAR_MODEL="gpt-4o-mini"
# optional; defaults to https://api.openai.com/v1
export YARKAR_BASE_URL="https://openrouter.ai/api/v1"
go run ./evals/runner
```

See [evals/README.md](evals/README.md) for flags and the task format.

### Tools and permissions

| Tool | Permission | Notes |
|---|---|---|
| `read_file` | read | Line ranges, binary detection, output cap. |
| `list_dir` | read | Shallow listing; skips `.git`, `node_modules`, and other heavy directories. |
| `edit_file` | write | Exact-match edit; returns a unified diff. |
| `write_file` | write | Creates a new file only; returns a unified diff. |
| `run_command` | execute | Runs in the project root with `command_timeout_seconds`; output cap; kills the whole process group on timeout or cancel. |
| `search` | read | Uses `ripgrep` when installed; otherwise a built-in fallback that respects `.gitignore`. |

Read tools run without approval inside the project root. `write`, `execute`,
and `dangerous` calls ask the user first. A call that matches a dangerous rule
(for example `rm -rf` or a write outside the project root) is shown as
`dangerous` with the rule reason and can only be allowed once. For safe
`write` and `execute` calls, "allow for this session" grants that tool and its
normalized target (resolved relative path, or normalized command) for the rest
of the session in memory; a different target asks again. Grants are never
persisted and are cleared on shutdown.

## Quick start

Requirements:

- Go 1.26 or newer
- An API key for an OpenAI-compatible endpoint (OpenAI, OpenRouter, Ollama,
  LM Studio, and others)

Build and run:

```sh
go build -o bin/yarkar ./cmd/yarkar
export YARKAR_API_KEY="sk-..."
export YARKAR_MODEL="gpt-4o-mini"
export YARKAR_BASE_URL="https://api.openai.com/v1"   # optional; this is the default
./bin/yarkar "این تست را بررسی کن"
```

For local servers, set `YARKAR_BASE_URL` to the server URL (for example
`http://127.0.0.1:11434/v1` for Ollama) and `YARKAR_API_KEY` to any non-empty
value. `yarkar "..."` asks `[y/N]` before any file is edited or command is run.

Server mode:

```sh
./bin/yarkar            # start the server, print its token URL, open the browser
./bin/yarkar --no-open  # start the server, print the token URL only
./bin/yarkar --port 4312 --no-open
```

The server listens on `127.0.0.1` only, prints
`http://127.0.0.1:<port>/?token=<token>`, and stops cleanly on Ctrl+C. Without
`--port` it uses the config `port` (ephemeral by default). Sessions are stored
in `~/.yarkar/sessions`.

### Configuration

Optional TOML files, from lowest to highest precedence:
`~/.yarkar/config.toml`, then `<project>/.yarkar/config.toml`, then environment
variables (`YARKAR_BASE_URL`, `YARKAR_API_KEY`, `YARKAR_MODEL`, `YARKAR_LANG`,
`YARKAR_PORT`).

```toml
schema_version = 1
base_url = "https://api.openai.com/v1"
model = "gpt-4o-mini"
lang = "fa"   # fa or en
command_timeout_seconds = 60   # 1..600; default 60
context_window_tokens = 128000   # 1000..10000000; default 128000
```

`command_timeout_seconds` bounds how long one `run_command` call may run. The
model may ask for a shorter per-call timeout, but never a longer one.

`context_window_tokens` is the model context window in tokens. When a request
reaches 70% of it, older turns are summarized. The system prompt, tool schemas,
and recent turns stay intact.

Transient provider errors (HTTP 429, 408, 5xx, and network failures) are
retried up to 3 times with backoff (250 ms, 500 ms, 1 s) when no streamed text
has been sent yet. Auth and validation errors are not retried.

API keys are read only from `YARKAR_API_KEY`; a config file that defines
`api_key` is rejected.

### Proxy

When `HTTPS_PROXY`, `HTTP_PROXY`, or `NO_PROXY` is set, the provider uses those
environment variables (standard Go behavior). On Windows, when none of these
variables is set, Yarkar reads the system proxy from Internet Settings
(`ProxyEnable` and `ProxyServer`) and uses it automatically. If the provider
answers 401 or 403 on Windows while no proxy is configured, the error message
reminds you to set `HTTPS_PROXY` or `HTTP_PROXY`. Loopback addresses (for
example Ollama on `127.0.0.1`) always bypass the proxy. Linux and macOS use
only the environment variables.

Flags: `--config <path>`, `--project <dir>`, `--lang fa|en`, `--no-open`,
`--port <n>`, `--version`, `-h`/`--help`.

## Development

Yarkar uses the Go standard library first and has no CGO dependency.

Checks run by CI on every pull request and push to `main`:

```sh
gofmt -l .
go vet ./...
staticcheck ./...
go test -race -count=1 ./...
go build ./...
```

The test job runs these checks on Linux (ubuntu), macOS, and Windows (amd64).
A cross-compile check covers linux, darwin, and windows on amd64 and arm64.

Performance check:

```sh
go build -o bin/yarkar ./cmd/yarkar
scripts/bench.sh ./bin/yarkar
```

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) before you
open an issue or a pull request. All work goes through issues and pull requests.

## License

MIT. See [LICENSE](LICENSE).

## فارسی

برای توضیح فارسی به [README.fa.md](README.fa.md) مراجعه کنید.
