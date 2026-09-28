# Task workspace delivery scope

## Included

- `web/src/task-workspace.tsx` presents the selected task's existing test cases, data variants, attempts, checks, observations and network evidence. Run events and the frozen run inspector are requested independently, so one unavailable artifact does not hide the other. Requests for traffic and an individual flow are on demand; check-linked flow IDs come from the saved check result. Changing case, attempt or check invalidates pending evidence requests, and screenshot rendering is keyed to the selected artifact.
- Network checks can link directly to their recorded request flows. The workspace displays both View and Tianma Feed ad-exposure links, and reports unavailable flow details as errors. When capture was disabled, the network view says requests were not captured rather than presenting that as an observed zero.
- `src/mission-review.ts` keeps readable historical records when referenced suites, runs, scenarios, analyses or frozen packages are missing, and reports those gaps. A saved result with missing or inconsistent scenario attribution is kept as unresolved evidence and cannot silently count as a real-world pass.
- Before a frozen task starts, `src/service.ts` verifies the package contents and its project, source, suite, scenario, network-capture and permission scope against the task. The same binding is checked again when creating a session case.

## Scope and limitations

This is a workspace for reviewing an existing task and its recorded evidence, not a new global task queue or a replacement for task creation. Existing runs are historical evidence; missing artifacts and unknown attribution remain gaps rather than being reconstructed or guessed.

Network flow links establish only the recorded relationship in the local capture and check result. Temporal proximity alone does not establish that an App caused a request. Ad-exposure links and oracles assess captured, locally associated fixture/telemetry evidence; they are not proof of production inventory, live ad delivery, campaign acceptance or real-user behavior. A task with network capture disabled has no basis for a zero-request conclusion.

Automated checks validate code paths and local fixtures only. They do not constitute host-process, device, account, proxy-installation, live-network or external acceptance. Those checks remain with the parent acceptance process.

## Validation

- `npm run check` — passed.
- `npm test` — passed (161 passed, 1 skipped).
- `npm run build:web` — passed.
- `git diff --check` — passed.
- Parent-only acceptance: packaging/build integration and host/device/account/proxy/live-network acceptance were not performed here and remain with the parent.
