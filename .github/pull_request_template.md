## What changed

<!-- Describe the change in one or two sentences. -->

## Why

<!-- The problem or issue this solves. -->

Closes #

## How it was tested

<!-- Exact commands and their results. Paste real output where useful. -->

## Risks

<!-- What could break, and what is still unverified. -->

## Checklist

- [ ] Linked issue with acceptance criteria met
- [ ] Failing-then-passing test for bugs; tests for new behavior and edge cases
- [ ] `gofmt -l .`, `go vet ./...`, `staticcheck ./...`, `go test -race -count=1 ./...` all clean
- [ ] Manually run end to end with the real binary (or explain why not applicable yet)
- [ ] Works on Linux, macOS, Windows (CI green)
- [ ] No new dependency without approval and justification
- [ ] Docs updated (`docs/protocol.md`, README, i18n catalogs, CHANGELOG)
- [ ] Performance numbers unchanged or reported
- [ ] No secrets, debug prints, dead code, or unrelated changes in the diff
- [ ] PR description complete and honest
