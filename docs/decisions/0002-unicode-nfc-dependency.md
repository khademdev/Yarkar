# ADR 0002: Use golang.org/x/text for Unicode NFC

- Status: accepted
- Date: 2026-12-16

## Context

The project brief and `docs/architecture.md` require input normalization to
apply Unicode NFC before folding Arabic letter variants and mapping digits to
ASCII. The Go standard library has no Unicode normalization package. The
current fold and digit mapping do not compose decomposed sequences such as a
base letter followed by a combining hamza or madda (issue #14).

## Decision

Add `golang.org/x/text` and use `golang.org/x/text/unicode/norm` (`norm.NFC`)
inside `internal/i18n.Normalize`, applied only to plain text outside fenced
code blocks and inline code spans. Approved by the human on 2026-12-16.

## Alternatives considered

- **Hand-written NFC table for the Arabic/Persian blocks**: no new dependency,
  but incomplete for other scripts, easy to get wrong, and a maintenance cost.
- **Skip NFC**: Persian keyboard input is usually already NFC, but decomposed
  input from other sources would not fold correctly and the requirement would
  stay unmet.

## Consequences

- `go.mod` gains a second direct dependency: `golang.org/x/text` (pure Go, no
  CGO). It is a well-maintained Go team module.
- The minimum Go version in `go.mod` rises to the version required by the
  selected `golang.org/x/text` release (1.26.0 at the time of this ADR).
- Normalization now composes decomposed sequences in prose and keeps code
  blocks and inline code byte-for-byte unchanged.
- Binary size impact must be reported with the M1 benchmark numbers.
