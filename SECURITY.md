# Security Policy

## Reporting a vulnerability

Do not report security vulnerabilities in public issues, pull requests, or
discussions.

Report them privately through GitHub Security Advisories:

https://github.com/khademdev/Yarkar/security/advisories/new

Include:

- a description of the problem and its impact,
- steps to reproduce or a proof of concept,
- affected versions or commits,
- any suggested fix.

You will get a response as soon as possible. Please give the maintainers time
to fix and release the issue before you disclose it publicly.

## Supported versions

Yarkar is in early development. Until the first release (`v0.1.0`), only the
`main` branch receives security fixes.

## Scope

Security bugs include, but are not limited to:

- path traversal or writes outside the project root,
- command injection through tool calls or model output,
- secret leakage in logs, output, or commits,
- denial of service through unbounded input or resource use.
