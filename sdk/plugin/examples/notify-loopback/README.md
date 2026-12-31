# Loopback notification example

This example shows a controlled notification with external side effects. It
uses the existing `plugin.invoke` action path and the manifest `guard: "confirm"`
contract. It sends only to an explicit literal loopback HTTP address used by a
local test double.

The example is intentionally narrow. It does not add a notification framework,
does not discover targets, and rejects every non-loopback destination.

## Files

- `plugin.json` declares two actions, their JSON Schemas, the Studio form, and
  the required secret environment dependency.
- `main.go` implements the single-object command protocol with only the Go
  standard library.
- `go.mod.example` pins the Go version and needs no third-party modules or vendor tree.

## Permissions and guarantees

The manifest requires `NOTIFY_LOOPBACK_CREDENTIAL` through `requires.env`. Mark it
as `secret: true` when setting the workspace variable. Both preview and send check the configured origin and port before the first request. The Engine injects only
this declared value into the plugin process and keeps it out of environment
read APIs.

Set the value before building or invoking the plugin. Workspace variable names
with the reserved `VILOX_` prefix are rejected.

```sh
vilox --workspace WORKSPACE_ID env vars set --json '{
  "values": {
    "NOTIFY_LOOPBACK_CREDENTIAL": {
      "value": "{\"origin\": \"http://127.0.0.1:4318\", \"token\": \"local-test-secret\"}",
      "secret": true
    }
  }
}'
```

The plugin applies these rules on every invocation:

- The target must be an `http` URL with a literal IPv4 or IPv6 loopback IP and
  an explicit port. Host names such as `localhost`, external IPs, user info,
  paths, queries, fragments, proxies, and redirects are rejected.
- `notify.preview` is a read action. It reads `GET /target`, then returns the
  exact target identity, target revision, recipient list, full content, and
  content digest. It never calls the delivery endpoint.
- `notify.send` is an `execute` action with `guard: "confirm"`. The host rejects
  calls without top-level `confirm: true` before starting the plugin. Passing
  `expectedVersion` also rejects a changed installed version before startup.
- Before delivery, `notify.send` reads `GET /target` again and compares the
  target ID, revision, and recipient list with the reviewed plan. Any change
  returns `NOTIFY_TARGET_CHANGED` with zero delivery requests.
- `notify.send` has one 115-second work budget derived from the existing
  2-minute `plugin.invoke` RPC client budget, leaving a 5-second return window
  before that client cancellation. If the command is called with a context that
  already has an earlier deadline, the send deadline is that deadline minus 5
  seconds. The budget starts before `GET /target` and covers the target recheck
  and every sequential delivery attempt. After the last attempt or budget
  cutoff, the plugin uses the reserved window to classify outcomes, serialize
  all obtained receipts, and exit.
- Every HTTP request keeps the existing 15-second client timeout, 5-second dial
  timeout, and 10-second response-header timeout. Each per-request context
  inherits the remaining send deadline, so it can only be shorter than 15
  seconds and never extends the caller or platform deadline. If the command
  context has fewer than 5 seconds before its deadline at the start of
  `notify.send`, the command returns `NOTIFY_SEND_BUDGET_INSUFFICIENT` before
  any HTTP request.
- The plugin posts to each reviewed recipient at most once. It never retries a
  rejected, unknown, or unsent delivery. When the total budget or caller
  context ends, an in-flight request is recorded as `unknown`, and every
  recipient not yet dispatched is recorded with `NOTIFY_NOT_SENT`. The reserved
  return window lets the command return all receipts already obtained instead
  of being killed at the RPC deadline. All 32 recipients share the same budget,
  so slow requests can leave later recipients unsent.
- The manifest's commands are one-shot rather than `stdio: true`, so they do
  not hit the 90-second resident command limit. The Engine cancels a child with
  SIGTERM and allows a 250 ms wait delay after cancellation. The RPC client
  deadline is not propagated as a context deadline to the plugin process, so
  the plugin's 115-second self-budget is what returns results 5 seconds before
  that cancellation.
- The HTTP transport uses a fresh connection per request, disables proxies,
  ignores redirects, and does not provide a replayable request body.
- The configured token appears only in the outbound `Authorization` header to
  the loopback test double. Responses replace any occurrence of the token with
  `[REDACTED]`. Content or plan fields containing the token return
  `NOTIFY_CREDENTIAL_IN_INPUT`, and non-sensitive error codes are written to
  standard error without raw error text.

The plugin is an ordinary process running with the same operating-system user
permissions as other plugins. Process isolation does not restrict arbitrary
file access by the same user. This example keeps its own behavior within the
loopback contract.

## Local test-double contract

Start a loopback HTTP server on `127.0.0.1` or `[::1]`. It must require
`Authorization: Bearer <NOTIFY_LOOPBACK_CREDENTIAL>` on every endpoint.

`GET /target` returns the current target snapshot. All fields are required and
unknown fields are rejected.

```json
{
  "targetId": "local-demo",
  "revision": "rev-1",
  "recipients": ["alpha", "beta"]
}
```

`POST /deliver` receives one request per recipient.

```json
{
  "recipient": "alpha",
  "content": "Build 42 finished",
  "targetId": "local-demo",
  "targetRevision": "rev-1"
}
```

Return one of these reply forms:

| Reply | Meaning |
| --- | --- |
| `2xx` with `{"receipt":"receipt-alpha"}` | Confirmed delivery |
| Any status with `{"accepted":false,"errorCode":"RECIPIENT_UNAVAILABLE"}` | Known rejection |
| `2xx` with `{}` or a non-JSON body | Receipt missing, recorded as `unknown` |
| Closed connection after the request body | Receipt lost, recorded as `unknown` |
| Any other non-2xx response | Uncertain outcome, recorded as `unknown` |

## Build, install, and invoke

From the repository root, check and build the example with the existing plugin
author commands.

```sh
mkdir -p .checks/notify-loopback
cp sdk/plugin/examples/notify-loopback/main.go sdk/plugin/examples/notify-loopback/plugin.json .checks/notify-loopback/
cp sdk/plugin/examples/notify-loopback/go.mod.example .checks/notify-loopback/go.mod
vilox plugin check .checks/notify-loopback
vilox plugin build .checks/notify-loopback
vilox --workspace WORKSPACE_ID plugin install --source /absolute/path/to/printed-package
```

`plugin build` prints the installable package path. `plugin check` validates the
action schemas, command references, SDK requirement, and protocol
compatibility. The installed version must match `expectedVersion` during
invocation.

Create a review plan without delivering anything.

```sh
vilox --workspace WORKSPACE_ID plugin invoke --json '{
  "pluginId": "example.notify-loopback",
  "action": "notify.preview",
  "expectedVersion": "1.0.0",
  "input": {
    "target": "http://127.0.0.1:4318",
    "content": "Build 42 finished"
  }
}'
```

The response contains a human-readable `preview` and the exact `plan` object.

```json
{
  "plan": {
    "version": 1,
    "target": "http://127.0.0.1:4318",
    "targetId": "local-demo",
    "targetRevision": "rev-1",
    "recipients": ["alpha", "beta"],
    "content": "Build 42 finished",
    "contentDigest": "sha256:0b9ce1edf2487c27fa957bd87ed78022d89933fad32569d9c463d26a29046962"
  },
  "preview": "Target: http://127.0.0.1:4318\nTarget ID: local-demo\nTarget revision: rev-1\nRecipients: alpha, beta\nContent digest: sha256:0b9ce1edf2487c27fa957bd87ed78022d89933fad32569d9c463d26a29046962\nContent:\nBuild 42 finished"
}
```

The digest above matches the sample content. Always pass back the exact plan
returned by `notify.preview`.

After the operator inspects the exact target and content, send that plan with
explicit confirmation. In Studio, the action form prepares the same parameters
and adds the operator approval before calling `plugin.invoke`. The projected
CLI form accepts `--confirm --expected-version 1.0.0` before `--json`.

```sh
vilox --workspace WORKSPACE_ID plugin invoke --json '{
  "pluginId": "example.notify-loopback",
  "action": "notify.send",
  "expectedVersion": "1.0.0",
  "confirm": true,
  "input": {
    "plan": {
      "version": 1,
      "target": "http://127.0.0.1:4318",
      "targetId": "local-demo",
      "targetRevision": "rev-1",
      "recipients": ["alpha", "beta"],
      "content": "Build 42 finished",
      "contentDigest": "sha256:0b9ce1edf2487c27fa957bd87ed78022d89933fad32569d9c463d26a29046962"
    }
  }
}'
```

## Results and failure feedback

Every accepted delivery attempt returns a structured result. The `status`
field summarizes the complete invocation while preserving each recipient.

```json
{
  "status": "partial",
  "confirmed": [
    {
      "recipient": "alpha",
      "receipt": "receipt-alpha"
    }
  ],
  "failed": [
    {
      "recipient": "beta",
      "code": "RECIPIENT_UNAVAILABLE"
    }
  ],
  "unknown": [],
  "summary": "status=partial; confirmed alpha=receipt-alpha; failed beta=RECIPIENT_UNAVAILABLE"
}
```

The possible outcomes are:

| Status | Meaning |
| --- | --- |
| `sent` | Every planned recipient returned a receipt |
| `partial` | At least one recipient was confirmed and at least one failed or was not sent |
| `failed` | No recipient was confirmed or unknown, and at least one was rejected or not sent |
| `unknown` | At least one recipient had a missing, lost, or uncertain receipt |

The manifest output schema has no separate unsent list. `failed` therefore
contains two distinguishable cases: an explicit rejection carries its sanitized
server error code, while a recipient never attempted because the send budget or
caller context ended carries the reserved code `NOTIFY_NOT_SENT`. A
server-supplied `NOTIFY_NOT_SENT` is mapped to `NOTIFY_REJECTED`, so a rejection
cannot be mistaken for an unsent recipient. Every planned recipient appears
exactly once across `confirmed`, `unknown`, and `failed`, and `summary` labels
the reserved code as `not-sent`.

An unknown or unsent result is terminal for that invocation. The plugin does
not resend it. Inspect the local test double and any target state before
deciding whether a new operator-reviewed plan is appropriate.

Pre-effect failures return stable plugin error codes through `VILOX_PLUGIN_ERROR`.
The host surfaces errors such as `PLUGIN_ACTION_CONFIRMATION_REQUIRED`,
`PLUGIN_ACTION_VERSION_CHANGED`, `PLUGIN_COMMAND_EXECUTION_FAILED: NOTIFY_TARGET_CHANGED`,
and `PLUGIN_COMMAND_EXECUTION_FAILED: NOTIFY_CREDENTIAL_IN_INPUT` without
including submitted content or credential values.

## Verification record

The local verification for this example uses an in-process loopback test double
and the real plugin build and installation path. It checks these observations:

- Installation succeeds, the built executable is present, and `plugin.list`
  returns the enabled plugin.
- `notify.preview` contains the target, revision, recipients, and complete
  content with zero delivery POST requests.
- Missing `confirm`, changed `expectedVersion`, a non-loopback target, and a
  target changed after preview all perform zero delivery writes.
- Approved delivery posts once per recipient.
- A partial rejection returns `partial`, while missing and lost receipts return
  `unknown` with exactly one attempt per recipient.
- A 32-recipient budget probe verifies the 115-second send budget, 5-second
  return reserve, 15-second per-request cap, and shorter caller deadlines are
  never extended.
- At the budget and cancellation boundaries, confirmed receipts are returned,
  the in-flight recipient is recorded as `unknown`, later recipients are
  recorded as `NOTIFY_NOT_SENT`, and no recipient is attempted more than once.
- Credential headers reach only the loopback double, and token values never
  appear in preview, delivery, status, or error output.
