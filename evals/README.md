# Yarkar evals

Small, realistic bug-fix tasks and a runner that measures how often the Yarkar
agent fixes them. The pass rate is the project's main quality signal for the
agent loop and tools.

## Requirements

- Go 1.26 or newer (runs the runner and the Go tasks)
- Node.js and Python are required for the JavaScript and Python tasks
- An API key for an OpenAI-compatible provider (`YARKAR_API_KEY`)

## Run

```sh
export YARKAR_API_KEY="sk-..."
export YARKAR_MODEL="gpt-4o-mini"
# optional; defaults to https://api.openai.com/v1
export YARKAR_BASE_URL="https://openrouter.ai/api/v1"

go run ./evals/runner
go run ./evals/runner --filter go-fix-average --json
go run ./evals/runner --tasks path/to/tasks --timeout 60
```

`YARKAR_API_KEY` and `YARKAR_MODEL` are required. `YARKAR_BASE_URL` defaults to
`https://api.openai.com/v1`. The runner exits 0 when every selected task passes
and 1 when any task fails.

Each task is copied into a fresh temp directory. The agent runs with the normal
tool registry and system prompt; `write` and `execute` calls are approved
automatically and `dangerous` calls are always denied. After the agent stops,
the task's `verify` command runs in the work directory; exit code 0 means the
task passed.

Flags:

- `--tasks <dir>`: load tasks from a directory instead of the embedded set.
- `--filter <id,id>`: run only the listed task ids.
- `--timeout <seconds>`: override every task's timeout (default: the task's
  `timeout_seconds`, else 180).
- `--json`: write the full report as JSON.

## Task format

```
evals/testdata/tasks/<task-id>/
  task.json
  repo/            fixture copied to the work dir
```

`task.json`:

```json
{
  "id": "go-fix-average",
  "title": "Fix the average helper",
  "language": "go",
  "prompt": "The Go tests in this project fail. Find the bug and fix it so all tests pass. Do not change the tests.",
  "verify": ["go", "test", "./..."],
  "timeout_seconds": 120
}
```

- `id` must be unique and contain no spaces or path separators.
- `verify` is an argv array run without a shell. `python` falls back to
  `python3` and back when one is missing.
- Go fixtures name their module file `go.mod.fixture`; the runner copies it as
  `go.mod`. The go tool refuses to embed files from a nested Go module, so the
  fixture directory must not contain a real `go.mod`.

## Tasks

Go (5):

- `go-fix-average`: the average helper sums values but never divides.
- `go-fix-clamp`: the clamp helper ignores the lower bound.
- `go-fix-sum-last`: the slice sum loop stops one element early.
- `go-fix-reverse-runes`: `Reverse` swaps bytes, which corrupts Persian text (Persian prompt).
- `go-fix-json-tag`: a typo in the `email` JSON tag drops the field on decode.

JavaScript (3):

- `js-fix-slugify`: `slugify` does not lowercase the text.
- `js-fix-numeric-sort`: scores are sorted as strings, so `10` comes before `2`.
- `js-fix-persian-digits`: only the first ASCII digit is converted to a Persian digit.

Python (2):

- `py-fix-mean`: the mean divides by `len(values) - 1`.
- `py-fix-dedupe-order`: removing duplicates with `set` loses the input order.

Every fixture fails its verify command before a fix. `go test ./evals/...`
checks that property for each task whose runtime (Go, Node, Python) is on PATH.
