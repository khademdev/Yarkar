# Contributing to Yarkar

Thank you for your interest in Yarkar. This document explains how to
contribute. [AGENTS.md](AGENTS.md) is the full engineering rulebook and is
binding for everyone, including automated agents.

## Ground rules

- Be correct before being fast. A small working change beats a large change
  that "probably" works.
- Never claim what you have not verified. Report exactly what you ran and what
  happened.
- No stubs, mocks in production paths, or hidden `TODO`s that stand in for
  missing features.
- Talk to maintainers in Persian; keep code, identifiers, paths, commands, and
  commit/PR titles in English.

## Workflow

1. **Issue first.** Every unit of work starts as an issue with context,
   testable acceptance criteria, out-of-scope notes, and a milestone.
2. **Branch.** Never commit directly to `main`. Use `feat/<short-name>`,
   `fix/<short-name>`, `docs/<short-name>`, or `chore/<short-name>`.
3. **Test.** For a bug, write a failing test first. For a feature, add tests
   with the code, including edge cases (empty input, Unicode/Persian input,
   cancellation, Windows paths, permission errors, network failures).
4. **Implement minimally.** No drive-by refactors or unused code.
5. **Verify.** Run, in this order:

   ```sh
   gofmt -l .
   go vet ./...
   staticcheck ./...
   go test -race -count=1 ./...
   go build ./...
   ```

6. **Pull request.** Link the issue (`Closes #N`). Describe what changed,
   why, the exact test commands and results, and risks. Keep PRs under about
   400 changed lines (excluding tests and generated files).
7. **Review.** Do not merge your own PR unless a maintainer tells you to.

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/) in English,
for example `feat(tools): add exact-match edit_file`.

Never commit secrets, API keys, tokens, `.env` files, local configuration, or
large binaries. Check `git diff --staged` before every commit.

## Dependencies

The standard library comes first. A new dependency needs a written
justification (what it does, why the standard library is not enough, size,
maintenance) in the PR and maintainer approval. CGO is not allowed.

## Reporting problems

- Bugs and feature requests: open an issue using the templates.
- Security vulnerabilities: do **not** open a public issue. Follow
  [SECURITY.md](SECURITY.md).
