# Yarkar Protocol v1 (Draft)

Status: **implemented** for M1-M4. This document is the contract between the
Yarkar core and every client (embedded web UI, CLI, future native clients). If
this document and the code disagree, the document is right until an explicit
protocol change lands.

## 1. Overview

- Transport: HTTP/1.1 on loopback, JSON for requests and responses, Server-Sent
  Events (SSE) for streaming.
- Base URL: `http://127.0.0.1:<port>`. The server never listens on `0.0.0.0`.
- All JSON is UTF-8. Timestamps are RFC 3339 in UTC. IDs are opaque strings;
  clients must not parse them.
- Every API path starts with `/v1`.
- One Yarkar core instance serves one project root (the directory it was
  started in, or the project path given on the command line).

## 2. Versioning rules

1. The major version is in the path: `/v1`.
2. Within `/v1`, only additive changes are allowed:
   - new endpoints,
   - new optional request fields,
   - new response fields,
   - new event types,
   - new error codes.
3. Clients must ignore unknown fields, unknown event types, and unknown error
   codes.
4. Removing a field, endpoint, or event, or changing the meaning of an existing
   field, requires a new prefix (`/v2`). `/v1` keeps working until it is
   removed in a future major release with notice in the changelog.
5. The event envelope field `v` is always `1` for this protocol.
6. Persisted session records and the config file have their own independent
   `schema_version` fields. They do not change when the HTTP protocol version
   changes.

## 3. Authentication and request checks

At startup the core generates a random 256-bit token (base64url, no padding).
It is regenerated on every run.

- **Browser flow**: `yarkar` opens
  `http://127.0.0.1:<port>/?token=<token>`. The server validates the token,
  sets an HttpOnly, `SameSite=Strict`, `Path=/` cookie named `yarkar_auth`, and
  redirects (`303`) to `/` so the token is not kept in the address bar.
- **Non-browser clients**: send `Authorization: Bearer <token>` on every
  `/v1` request.
- **Cookie clients**: send the `yarkar_auth` cookie. SSE uses this because the
  browser `EventSource` API cannot set headers.
- Static assets (`/`, `/app.js`, `/style.css`, `/favicon.ico`) are served
  without auth. They contain no session data. Every endpoint under `/v1`
  requires auth, except `GET /v1/health`, which returns only version strings.

Request validation on every route:

| Check | Rule | Failure |
|---|---|---|
| `Host` | Must be `127.0.0.1:<port>` or `localhost:<port>` with the exact listening port | `403 invalid_host` |
| `Origin` | If present, must be `http://127.0.0.1:<port>` or `http://localhost:<port>` | `403 invalid_origin` |
| Auth | Valid cookie or bearer token | `401 unauthorized` |
| Method | As listed per endpoint | `405 method_not_allowed` |
| Content type | `application/json` for JSON bodies | `415 unsupported_media_type` |
| Body size | Max 1 MiB by default | `413 payload_too_large` |

There are no CORS headers. Cross-origin browser requests fail on `Origin`
validation. `GET /v1/health` skips auth but still enforces `Host`.

## 4. Common formats

### 4.1 Error response

```json
{
  "error": {
    "code": "session_busy",
    "message": "a run is already active in this session",
    "details": {}
  }
}
```

`message` is a developer-facing English string. `details` is optional and
must not contain secrets. Clients display localized text using the error
`code` and their own message catalog; they may fall back to `message`.

Error codes in v1:

| Code | HTTP status | Meaning |
|---|---|---|
| `bad_request` | 400 | Invalid JSON or invalid field |
| `unauthorized` | 401 | Missing or invalid token |
| `forbidden` | 403 | Action not allowed |
| `invalid_host` | 403 | `Host` header not allowed |
| `invalid_origin` | 403 | `Origin` header not allowed |
| `not_found` | 404 | Session or resource does not exist |
| `method_not_allowed` | 405 | Wrong HTTP method |
| `session_busy` | 409 | A run is already active in this session |
| `approval_not_found` | 404 | Unknown or already-resolved approval |
| `approval_expired` | 409 | Approval request is no longer pending |
| `session_scope_forbidden` | 400 | `scope: "session"` used for a `dangerous` tool |
| `payload_too_large` | 413 | Request body over the limit |
| `unsupported_media_type` | 415 | Body is not JSON |
| `internal_error` | 500 | Unexpected server error (no secret content) |

### 4.2 Session

```json
{
  "id": "sess_01J9Z6Y8V0M3T6R2W1K4P7Q8S9",
  "title": "Fix the login bug",
  "project_root": "/home/user/project",
  "schema_version": 1,
  "created_at": "2026-12-16T10:00:00Z",
  "updated_at": "2026-12-16T10:05:12Z",
  "active_run_id": null
}
```

`title` is shown in the UI. The server sets a default title from the first user
message; clients may not set it in v1. `project_root` is absolute. `active_run_id`
is the run in progress, or `null`.

### 4.3 Message

```json
{
  "id": "msg_01J9Z6Z2A1B2C3D4E5F6G7H8J9",
  "session_id": "sess_01J9Z6Y8V0M3T6R2W1K4P7Q8S9",
  "run_id": "run_01J9Z6Z3...",
  "role": "assistant",
  "created_at": "2026-12-16T10:03:00Z",
  "content": [
    { "type": "text", "text": "فایل را خواندم و مشکل را پیدا کردم." },
    {
      "type": "tool_call",
      "call_id": "call_1",
      "name": "edit_file",
      "arguments": { "path": "auth.go", "old": "...", "new": "..." }
    }
  ]
}
```

`role` is `user`, `assistant`, or `tool`. Content part types:

| Type | Fields | Used in roles |
|---|---|---|
| `text` | `text` (string) | user, assistant |
| `tool_call` | `call_id`, `name`, `arguments` (JSON object) | assistant |
| `tool_result` | `call_id`, `name`, `status` (`ok`, `error`, `denied`), `output` (string) | tool |

`role: "user"` messages have a single `text` part in v1.

### 4.4 SSE event envelope

Each SSE message uses the event type as both the SSE `event:` name and the
envelope `type`. The SSE `id:` equals `seq`.

```
id: 7
event: message.delta
data: {"v":1,"seq":7,"ts":"2026-12-16T10:03:01Z","type":"message.delta","data":{"run_id":"run_01J9Z6Z3","message_id":"msg_01J9Z700","delta":"سلام"}}

```

- `seq` is a strictly increasing integer per session, starting at 1. It is
  assigned when the event is persisted and never reused.
- The stream sends `retry: 2000` once after connecting.
- A comment heartbeat `: ping` is sent every 15 seconds when the stream is idle.
- Clients should reconnect automatically. On reconnect the browser sends
  `Last-Event-ID: <seq>`; the server replays events with `seq` greater than
  that value, then continues live. A non-browser client may use the query
  parameter `after=<seq>` instead (default `0`, which replays the full history).

## 5. Endpoints

### 5.1 `GET /v1/health`

No auth. Returns:

```json
{ "status": "ok", "version": "0.1.0", "protocol": "v1" }
```

### 5.2 `GET /v1/sessions`

Lists sessions, newest `updated_at` first.

```json
{ "sessions": [ Session, ... ] }
```

### 5.3 `POST /v1/sessions`

Creates a new empty session. Request body: `{}` or `{ "title": "optional title" }`.

Response `201 Created` with a `Session` object. `active_run_id` is `null`.

### 5.4 `GET /v1/sessions/{session_id}`

Returns one `Session`. `404 not_found` if it does not exist.

### 5.5 `GET /v1/sessions/{session_id}/messages`

Returns persisted messages in order:

```json
{ "messages": [ Message, ... ] }
```

Tool results are included as `role: "tool"` messages.

### 5.6 `POST /v1/sessions/{session_id}/messages`

Starts a new run for a user message.

Request:

```json
{ "text": "این تست را برایم درست کن" }
```

`text` must be non-empty after trimming. The server normalizes the text for
Persian input (see architecture) before storing or sending it to the model.
Code blocks inside the text are not normalized.

Response `202 Accepted`:

```json
{
  "run_id": "run_01J9Z6Z3K4M5N6P7Q8R9S0T1U2",
  "message_id": "msg_01J9Z6Z2A1B2C3D4E5F6G7H8J9"
}
```

If a run is already active in this session: `409 session_busy`.

The event stream emits `user.message` and then `run.started`.

### 5.7 `POST /v1/sessions/{session_id}/cancel`

Cancels the active run in this session.

Request: `{}` or `{ "run_id": "..." }`. If `run_id` is given and does not match
the active run, the server returns `409` with code `bad_request` details, or
ignores it when the run already ended (idempotent cancel). Recommended client
behavior: omit `run_id`.

Response `200 OK`:

```json
{ "cancelled": true }
```

`cancelled` is `false` when there was no active run. Cancellation is
asynchronous: the response returns at once, and the stream emits
`run.cancelled` after in-flight work stops. Pending approvals are resolved with
`deny` by `system`. In-flight tool processes are killed as a whole process
group.

### 5.8 `GET /v1/sessions/{session_id}/events`

Opens an SSE stream. Headers:

```
Content-Type: text/event-stream
Cache-Control: no-cache
Connection: keep-alive
X-Accel-Buffering: no
```

Query parameters:

- `after` (optional integer, default `0`): replay events with `seq > after`.
- `live` (optional `0` or `1`, default `1`): when `0`, replay only and close
  the stream after the last persisted event.

If `Last-Event-ID` is present, it wins over `after`. Multiple clients may
subscribe to the same session at the same time; each gets the replay and live
events independently.

### 5.9 `POST /v1/sessions/{session_id}/approvals/{approval_id}`

Answers a pending approval request.

Request:

```json
{ "decision": "allow", "scope": "once" }
```

- `decision`: `allow` or `deny`.
- `scope`: `once` or `session` (default `once`). `session` is rejected with
  `400 session_scope_forbidden` when the tool's permission class is
  `dangerous`.
- The first valid answer wins. Later answers return `approval_expired`.
- Unknown `approval_id` returns `approval_not_found`.

Response `200 OK`:

```json
{ "approval_id": "apr_01J9Z700A1B2C3D4E5F6G7H8J9", "decision": "allow", "scope": "once" }
```

The stream emits `approval.resolved` followed by execution of the tool call.

When the answer is `allow` with `scope: "session"` for a `write` or
`execute` call, the server remembers a session-scoped grant for that tool and
its normalized target: the resolved project-root relative path for file tools,
or the normalized command for `run_command`. Later calls in the same session
with the same tool and target execute without a new `approval.requested`
event and without a new `approval.resolved` event. A different target still
asks. Grants are in memory for the server process lifetime only, are never
inherited by another session, and are cleared on shutdown. The `dangerous`
class can never be granted for a session (`session_scope_forbidden`). The
`approval.resolved` event for a session-scoped allow keeps
`scope: "session"` and `by: "user"`.

## 6. Event types

All `data` payloads below are the value of the envelope's `data` field.

| Event type | When | `data` fields |
|---|---|---|
| `user.message` | User message accepted | `message_id`, `text` |
| `run.started` | Run begins | `run_id`, `assistant_message_id` |
| `message.delta` | Streaming text chunk from the model | `run_id`, `message_id`, `delta` |
| `message.completed` | Assistant message finished | `run_id`, `message_id`, `finish_reason` |
| `tool.call` | Model requested a tool call | `run_id`, `call_id`, `name`, `arguments` |
| `approval.requested` | Tool needs user permission | `run_id`, `approval_id`, `call_id`, `tool`, `permission_class`, `summary`, `preview` |
| `approval.resolved` | Approval answered or auto-denied | `run_id`, `approval_id`, `decision`, `scope`, `by` |
| `tool.result` | Tool call finished | `run_id`, `call_id`, `name`, `status`, `output`, `truncated`, `diff` |
| `usage` | Token usage for the run so far | `run_id`, `input_tokens`, `output_tokens`, `estimated`, `cost_usd` |
| `run.completed` | Run finished normally | `run_id`, `finish_reason` |
| `run.failed` | Run failed with an error | `run_id`, `error` |
| `run.cancelled` | Run stopped by cancel | `run_id` |

Details:

- `finish_reason` in `message.completed`: `stop`, `tool_calls`, `length`, or
  `cancelled`. `finish_reason` in `run.completed`: the model's final finish
  reason after any tool loop, usually `stop`; `length` means the model stopped
  at its output limit and the answer may be truncated.
- `message.delta` and `message.completed` refer to the assistant message the
  text belongs to. A run may contain several assistant messages when the model
  calls tools between text chunks; each gets its own `assistant_message_id` and
  its `message.completed`.
- `message.delta.delta` is plain text, never markdown structure guarantees;
  clients render markdown incrementally.
- `tool.call.arguments` is a JSON object (already parsed), not a string.
- `tool.result.status`: `ok`, `error`, or `denied`.
  - `output` is a string, capped at about 2000 tokens, already truncated by the
    tool layer.
  - `truncated` is `true` when the output was cut.
  - `diff` is present only for `edit_file` and `write_file` and contains a
    unified diff as a string; otherwise `null`.
- `approval.requested.preview` is either
  `{ "kind": "diff", "text": "<unified diff>" }` or
  `{ "kind": "command", "text": "<exact shell command>" }` or
  `{ "kind": "path", "text": "<resolved path>" }`.
- `approval.requested.permission_class`: `write`, `execute`, or `dangerous`.
  `read` never asks for approval. A call that matches a dangerous pattern
  (for example `rm -rf`, a force push, or a path inside `~/.ssh`) is reported
  as `dangerous`, and `summary` includes the rule reason.
- `approval.resolved.by`: `user` (answered through the API) or `system`
  (auto-denied because the run was cancelled).
- `usage` is emitted at most once per run, after `message.completed` of the
  final assistant message and before `run.completed` (or before `run.failed`
  when a run stops at the step limit or the model reports tool calls without
  sending any). `estimated` is `true` when
  the provider did not return usage and Yarkar estimated it. `cost_usd` is
  `null` unless pricing is configured.
- `run.failed.error` uses the same shape as the HTTP error object:
  `{ "code": "...", "message": "..." }`. `code` values include `provider_error`,
  `provider_auth`, `provider_rate_limit`, `context_overflow`,
  `tool_error`, `internal_error`.
- A run ends with exactly one of `run.completed`, `run.failed`, or
  `run.cancelled`.
- Pending approvals appear in the replay stream as `approval.requested` without
  a matching `approval.resolved`. A reconnecting client can answer one using
  its `approval_id`.

## 7. Run lifecycle

```
POST /v1/sessions/{id}/messages
        |
        v
  user.message -> run.started
        |
        +--> message.delta* -> message.completed (text only, finish_reason=stop)
        |
        +--> message.delta* -> message.completed (finish_reason=tool_calls)
        |         -> tool.call
        |         -> [approval.requested -> approval.resolved]   (write/execute/dangerous)
        |         -> tool.result
        |         -> run.started? no: next step repeats with same run_id
        |
        +--> usage -> run.completed
```

Only one run may be active per session. Cancelling emits `run.cancelled` after
all pending work has stopped and all tool processes are killed.

## 8. Example event stream

Session `sess_1` receives the user message `این خطا را رفع کن`, and the model
streams a short reply, edits a file (which needs approval), runs nothing else,
then answers.

Request:

```http
POST /v1/sessions/sess_1/messages
Authorization: Bearer <token>
Content-Type: application/json

{ "text": "این خطا را رفع کن" }
```

Response: `202 Accepted`

```json
{ "run_id": "run_1", "message_id": "msg_u1" }
```

Then on `GET /v1/sessions/sess_1/events` (SSE):

```
retry: 2000

id: 1
event: user.message
data: {"v":1,"seq":1,"ts":"2026-12-16T10:03:00Z","type":"user.message","data":{"message_id":"msg_u1","text":"این خطا را رفع کن"}}

id: 2
event: run.started
data: {"v":1,"seq":2,"ts":"2026-12-16T10:03:00Z","type":"run.started","data":{"run_id":"run_1","assistant_message_id":"msg_a1"}}

id: 3
event: message.delta
data: {"v":1,"seq":3,"ts":"2026-12-16T10:03:01Z","type":"message.delta","data":{"run_id":"run_1","message_id":"msg_a1","delta":"فایل "}}

id: 4
event: message.delta
data: {"v":1,"seq":4,"ts":"2026-12-16T10:03:01Z","type":"message.delta","data":{"run_id":"run_1","message_id":"msg_a1","delta":"را بررسی می‌کنم."}}

id: 5
event: message.completed
data: {"v":1,"seq":5,"ts":"2026-12-16T10:03:01Z","type":"message.completed","data":{"run_id":"run_1","message_id":"msg_a1","finish_reason":"tool_calls"}}

id: 6
event: tool.call
data: {"v":1,"seq":6,"ts":"2026-12-16T10:03:01Z","type":"tool.call","data":{"run_id":"run_1","call_id":"call_1","name":"edit_file","arguments":{"path":"main.go","old":"fmt.Println(\"hi\")","new":"fmt.Println(\"hello\")"}}}

id: 7
event: approval.requested
data: {"v":1,"seq":7,"ts":"2026-12-16T10:03:01Z","type":"approval.requested","data":{"run_id":"run_1","approval_id":"apr_1","call_id":"call_1","tool":"edit_file","permission_class":"write","summary":"Edit main.go","preview":{"kind":"diff","text":"--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-fmt.Println(\"hi\")\n+fmt.Println(\"hello\")\n"}}}

: ping

id: 8
event: approval.resolved
data: {"v":1,"seq":8,"ts":"2026-12-16T10:03:04Z","type":"approval.resolved","data":{"run_id":"run_1","approval_id":"apr_1","decision":"allow","scope":"once","by":"user"}}

id: 9
event: tool.result
data: {"v":1,"seq":9,"ts":"2026-12-16T10:03:04Z","type":"tool.result","data":{"run_id":"run_1","call_id":"call_1","name":"edit_file","status":"ok","output":"edited main.go (1 replacement)","truncated":false,"diff":"--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-fmt.Println(\"hi\")\n+fmt.Println(\"hello\")\n"}}

id: 10
event: message.delta
data: {"v":1,"seq":10,"ts":"2026-12-16T10:03:05Z","type":"message.delta","data":{"run_id":"run_1","message_id":"msg_a2","delta":"تغییر اعمال شد."}}

id: 11
event: message.completed
data: {"v":1,"seq":11,"ts":"2026-12-16T10:03:05Z","type":"message.completed","data":{"run_id":"run_1","message_id":"msg_a2","finish_reason":"stop"}}

id: 12
event: usage
data: {"v":1,"seq":12,"ts":"2026-12-16T10:03:05Z","type":"usage","data":{"run_id":"run_1","input_tokens":812,"output_tokens":64,"estimated":false,"cost_usd":null}}

id: 13
event: run.completed
data: {"v":1,"seq":13,"ts":"2026-12-16T10:03:05Z","type":"run.completed","data":{"run_id":"run_1","finish_reason":"stop"}}
```

The approval in this example would be sent as:

```http
POST /v1/sessions/sess_1/approvals/apr_1
Authorization: Bearer <token>
Content-Type: application/json

{ "decision": "allow", "scope": "once" }
```

## 9. Security notes for client authors

- Never send the token to any host other than `127.0.0.1` on the server port.
- Do not expose the local server through a proxy, tunnel, or port forward.
- Treat every event's text, tool arguments, and tool output as untrusted data.
  Render text; never execute or interpret it as HTML or instructions. The web UI
  must escape model output before inserting it into the DOM.
- The server may add new event types and fields within `/v1`. Ignore what you do
  not recognize.

## 10. Resolved protocol questions

These were decided in ADR 0001 before M1 started:

1. Pending approvals are found by replaying the event stream. v1 has no
   separate pending-approvals list endpoint.
2. Session deletion is deferred until after M2.
3. The server uses an ephemeral port per run by default. The optional `port`
   setting in config can fix the port when a user needs it.
