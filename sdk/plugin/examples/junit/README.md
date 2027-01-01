# JUnit report consumer example

This executable converts one controlled Vilox `RunReport` JSON object into
JUnit XML. Its input is the versioned report view returned by `run.report`.

## Build and invoke

Build from the repository root:

```sh
GOWORK=off go build -o "$HOME/.local/bin/vilox-junit" ./sdk/plugin/examples/junit
vilox --workspace WORKSPACE run report --run-id RUN_ID | vilox-junit > report.xml
```

Run without installing a binary:

```sh
vilox --workspace WORKSPACE run report --run-id RUN_ID | GOWORK=off go run ./sdk/plugin/examples/junit > report.xml
```

The program reads `sdk/types.RunReport` (`version: 1`) from standard input.
Standard input may also be a captured `report.json`:

```sh
vilox-junit < report.json > report.xml
```

## Permissions and trust boundary

The program reads standard input and writes JUnit XML to standard output and
diagnostics to standard error. Evidence strings from the report are treated
as opaque references and copied into XML. The code performs no run-directory
opening, evidence-file reading, or network access.

It depends only on the Go standard library and
`github.com/vilox-io/vilox/sdk/types`. It runs with the same OS-user
permissions as other local processes, so its trust boundary is the I/O
behavior implemented in `main.go`.

## XML mapping

The output is one `<testsuites>` document with one `<testsuite>` named after
`runId`. The suite has `<properties>` containing `runId` and, for an imported
run, `sourceRunId`. Each selected report cell becomes one `<testcase>` in
report order.

`<testsuites>` and `<testsuite>` expose `tests`, `failures`, `errors`,
`skipped`, and `time` attributes. `time` is seconds with millisecond
precision. Suite time is the sum of cell `durationMs`.

Every `<testcase>` exposes:

- `classname`: stable test identity `[appId/]caseId[#testId]`. The `#testId`
  suffix is added only when `caseId` does not already end with it.
- `name`: `title` (falling back to `testId`, then `caseId`) followed by
  ` [platform/deviceId]` (or ` [deviceId]` when `platform` is absent).
  Same-titled cases and matrix cells stay distinct through the
  `(classname, name)` pair.
- `time`: cell `durationMs` in seconds.
- `status`: the original Vilox cell status, unchanged.
- `attempts`: number of attempts in the cell, including `0`.
- `<properties>`:
  - identity and timing: `caseId`, optional `testId`, `title`, `appId`,
    `platform`, `deviceId`, exact `durationMs`, optional `errorCode`, and
    `evidenceIncomplete` (`true`/`false`)
  - cleanup: each cleanup error as `cleanupError.N` (1-based, input order)
  - attempts: for each attempt `N` (1-based position in `cell.attempts`), or
    none when the cell has zero attempts: `attempt.N.number` (the raw
    `attempt` value, including an explicit `0`), `attempt.N.status`
    (original attempt status), `attempt.N.durationMs`, optional
    `attempt.N.errorCode`, `attempt.N.evidenceIncomplete` (`true`/`false`),
    `attempt.N.evidenceCount`, and each evidence reference as
    `attempt.N.evidence.M` (1-based, input order). An attempt with no evidence
    keeps `attempt.N.evidenceCount=0` and has no evidence properties.
  - When an attempt includes `evidenceGaps`, the converter records
    `attempt.N.step.S.evidenceError` and the missing artifact kinds in
    `attempt.N.step.S.missing`. The step number S comes from the original trace.
    The business status stays visible even when missing evidence produces a JUnit error.

### Outcome classification

Each testcase has zero or one outcome child element. Classification scans the
aggregate cell and every attempt. A cell with multiple facts uses one primary
outcome with priority `error` > `failure` > `skipped` for suite/root counts and
never rewrites the original aggregate `status` attribute:

| Priority | First matching facts on the cell or any attempt | JUnit child | Primary count |
| --- | --- | --- | --- |
| 1 | `blocked`, `interrupted`, or `unverified` (cell first, then attempts in order) | `<error type="<status>">` | error |
| 2 | `evidenceIncomplete` | `<error type="evidence_incomplete">` | error |
| 3 | `cleanupErrors` present | `<error type="cleanup_error">` | error |
| 4 | `failed` or `unstable` (cell first, then attempts in order) | `<failure type="<status>">` | failure |
| 5 | `skipped` or `cancelled` (cell first, then attempts in order) | `<skipped type="<status>" message="status=<cell status>">` | skipped |
| 6 | `passed` with complete evidence and no cleanup errors | none | passed |

When a cell has several facts, all facts remain in its `<properties>` and in
the `<failure>`/`<error>` detail text. For example, a `failed` cell with
`evidenceIncomplete: true` and a cleanup error keeps `status="failed"`, emits
one `<error>` (counted once under `errors`), and retains the failure status,
missing evidence, cleanup errors, every attempt, and every evidence reference.
`skipped` and `cancelled` remain distinguishable through the original status
properties and the outcome type. `<failure>` and `<error>` body text lists all
attempts, evidence references, flags, and cleanup errors for human readers.

## Failure feedback

The command exits `0` only after one complete XML document is written. Invalid
input, an unsupported version, or an output error writes
`vilox-junit: <CODE>: <detail>` to standard error and exits `1`. Input and
version failures write nothing to standard output because the report is fully
validated and the XML is assembled in memory before the single output write.

| Code | Meaning |
| --- | --- |
| `REPORT_INPUT_INVALID` | Input is not one strict JSON object, exceeds the report size limit, contains unknown fields or `null` values, omits required fields, has negative durations or attempt numbers, or uses an unknown/non-terminal status |
| `REPORT_VERSION_UNSUPPORTED` | `version` is not `1` |
| `REPORT_OUTPUT_FAILED` | XML encoding or writing to standard output failed |

Required identifiers `runId`, `caseId`, and `deviceId` must be non-empty.
Version 1 requires `durationMs` on each cell and attempt, and `attempt` on
each attempt. All three fields must be present, non-null integers of at
least `0`. For example, if the first attempt has `"attempt": 0`, the XML
property `attempt.1.number` has value `0`.
Accepted cell and attempt statuses are `passed`, `failed`, `unstable`,
`blocked`, `interrupted`, `unverified`, `skipped`, and `cancelled`.

## Compact example

Input:

```json
{
  "version": 1,
  "runId": "20261230-120000-abcd",
  "sourceRunId": "20261229-090000-1234",
  "cells": [
    {
      "caseId": "cases/smoke.vilox.ts#login",
      "testId": "login",
      "title": "Login & open home",
      "appId": "demo",
      "platform": "android",
      "deviceId": "emulator-5554",
      "status": "failed",
      "durationMs": 1820,
      "errorCode": "ASSERTION_FAILED",
      "evidenceIncomplete": true,
      "cleanupErrors": ["CAPTURE_CLOSE_FAILED"],
      "attempts": [
        {
          "attempt": 1,
          "status": "failed",
          "durationMs": 900,
          "errorCode": "ASSERTION_FAILED",
          "evidence": ["attempts/001/shot.png", "attempts/001/tree.json"]
        },
        {
          "attempt": 2,
          "status": "failed",
          "durationMs": 920,
          "errorCode": "ASSERTION_FAILED",
          "evidenceIncomplete": true,
          "evidence": []
        }
      ]
    },
    {
      "caseId": "cases/smoke.vilox.ts#logout",
      "title": "Logout",
      "deviceId": "emulator-5554",
      "status": "skipped",
      "durationMs": 0,
      "attempts": []
    }
  ]
}
```

Output (properties and detail text abridged):

```xml
<?xml version="1.0" encoding="UTF-8"?>
<testsuites name="vilox" tests="2" failures="0" errors="1" skipped="1" time="1.820">
  <testsuite name="20261230-120000-abcd" tests="2" failures="0" errors="1" skipped="1" time="1.820">
    <properties>
      <property name="runId" value="20261230-120000-abcd"></property>
      <property name="sourceRunId" value="20261229-090000-1234"></property>
    </properties>
    <testcase name="Login &amp; open home [android/emulator-5554]" classname="demo/cases/smoke.vilox.ts#login" time="1.820" status="failed" attempts="2">
      <error type="evidence_incomplete" message="status=failed errorCode=ASSERTION_FAILED evidenceIncomplete=true cleanupErrors=1">...</error>
      <properties>
        <property name="caseId" value="cases/smoke.vilox.ts#login"></property>
        <property name="cleanupError.1" value="CAPTURE_CLOSE_FAILED"></property>
        <property name="attempt.1.evidence.1" value="attempts/001/shot.png"></property>
        <property name="attempt.2.evidenceCount" value="0"></property>
        ...
      </properties>
    </testcase>
    <testcase name="Logout [emulator-5554]" classname="cases/smoke.vilox.ts#logout" time="0.000" status="skipped" attempts="0">
      <skipped message="status=skipped"></skipped>
      <properties>
        <property name="caseId" value="cases/smoke.vilox.ts#logout"></property>
        <property name="deviceId" value="emulator-5554"></property>
        <property name="evidenceIncomplete" value="false"></property>
        ...
      </properties>
    </testcase>
  </testsuite>
</testsuites>
```
