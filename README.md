# Yarkar (یارکار)

Yarkar is an open-source, Persian-first AI coding agent written in Go.

## Status

M1 (Core) is implemented: configuration, an OpenAI-compatible streaming
provider, the agent loop, the `read_file`, `edit_file`, and `list_dir` tools
with approval for writes, Persian input normalization, fa/en message catalogs,
and the one-shot CLI (`yarkar "<instruction>"`). The local server, protocol
endpoints, and the web UI arrive in M2 and M3. See
[docs/architecture.md](docs/architecture.md) and
[docs/protocol.md](docs/protocol.md).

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
value. `yarkar "..."` asks `[y/N]` before any file is edited.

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
```

API keys are read only from `YARKAR_API_KEY`; a config file that defines
`api_key` is rejected.

Flags: `--config <path>`, `--project <dir>`, `--lang fa|en`, `--version`,
`-h`/`--help`.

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
