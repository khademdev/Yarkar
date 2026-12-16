# ADR 0001: Step 0 decisions

- Status: accepted
- Date: 2026-12-16

## Context

Step 0 ended with five open questions in `docs/architecture.md` and three
protocol questions in `docs/protocol.md`. M1 cannot start until they are
settled.

## Decisions

1. **TOML dependency: use `github.com/BurntSushi/toml`.** Approved by the
   human. The standard library has no TOML parser. A hand-written parser would
   be a maintenance risk for little gain. The module is pure Go, has no CGO,
   and its size and maintenance cost are small.
2. **Persian font: system font stack only in v1.** No font is embedded. The
   binary stays small. A subsetted Vazirmatn woff2 can be added later after we
   measure and report its size.
3. **Server port: ephemeral port per run by default.** The opened URL carries
   the port. `port` in config can set a fixed port when a user needs one.
4. **API key: environment variables only.** `YARKAR_API_KEY` is the source of
   the key. A config file that defines `api_key` is rejected so secrets never
   sit in a file that might be logged or committed.
5. **Provider API shape: OpenAI-compatible Chat Completions for v1.** This
   covers OpenRouter, Ollama, LM Studio, and other compatible servers. A native
   Responses or Anthropic API can be added later behind the same `Provider`
   interface.

Protocol questions:

- Pending approvals are found by replaying the event stream; v1 has no
  separate pending-approvals list endpoint.
- Session deletion is deferred until after M2.
- The server uses an ephemeral port by default (see decision 3).

## Alternatives considered

- **Hand-written TOML parser**: zero dependencies, but it would reject valid
  TOML and add parsing bugs we would have to own.
- **Embedded Vazirmatn font**: better rendering on systems without a Persian
  font, but adds several hundred KB to the binary before we have size numbers.
- **Fixed default port**: simpler to remember, but two running instances
  collide and a known port is easier to probe from a web page.
- **API key in `config.toml`**: easier first run, but risks a secret in a file
  that is easy to share or commit.
- **OpenAI Responses API**: richer, but less widely supported by compatible
  servers today.

## Consequences

- `go.mod` gains one direct dependency: `github.com/BurntSushi/toml`.
- Users set `YARKAR_API_KEY` in their shell or service environment.
- `config.toml` files have a `schema_version = 1` field and are validated on
  load. Unknown keys are ignored so newer files still load.
- The web UI must rely on the system font stack.
- `yarkar --open` and similar flows must use the actual bound port from the
  listener, not a constant.
