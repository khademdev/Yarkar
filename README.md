# Yarkar (یارکار)

Yarkar is an open-source, Persian-first AI coding agent written in Go.

## Status

The project is in its initial setup phase. The repository structure, CI, and
contribution workflow are in place. The protocol specification and architecture
summary are the next step, before any implementation code is written.

## Development

Yarkar uses the Go standard library first and has no CGO dependency.

Requirements:

- Go 1.25 or newer
- Git

Checks run by CI on every pull request and push to `main`:

```sh
gofmt -l .
go vet ./...
staticcheck ./...
go test -race -count=1 ./...
go build ./...
```

A cross-compile check covers linux, darwin, and windows on amd64 and arm64.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) before you
open an issue or a pull request. All work goes through issues and pull requests.

## License

MIT. See [LICENSE](LICENSE).

## فارسی

برای توضیح فارسی به [README.fa.md](README.fa.md) مراجعه کنید.
