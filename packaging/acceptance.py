"""Produce, check, and audit the public evidence from a release candidate's Lab run."""
import argparse
from collections import Counter
from datetime import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import select
import subprocess
import sys
import tempfile
from urllib.parse import urlsplit

from lab_plan import ALL_CASES, GROUPS, build_plan, validate_plan

AUDIT_THRESHOLDS = {"attemptMs": 30000, "automationActionMs": 5000}


def inventory_digest(cases):
    return hashlib.sha256(json.dumps(sorted(cases), separators=(",", ":")).encode()).hexdigest()


def collect(runtime, lab):
    """Freeze the Lab selection with the same Worker that ships in the candidate."""
    lab = lab.resolve()
    manifest = json.loads((runtime / "manifest.json").read_text())
    top = subprocess.check_output(["git", "-C", lab, "rev-parse", "--show-toplevel"], text=True).strip()
    if Path(top).resolve() != lab:
        raise SystemExit("Collect from the root of the independent Lab checkout")
    revision = subprocess.check_output(["git", "-C", lab, "rev-parse", "HEAD"], text=True).strip()
    untracked = subprocess.check_output(
        ["git", "-C", lab, "ls-files", "--others", "-z", "--", "tests/*.vilox.ts"], text=True
    ).strip("\0")
    if untracked:
        raise SystemExit("Collect from a Lab checkout without untracked test files")
    if subprocess.check_output(["git", "-C", lab, "status", "--porcelain", "--untracked-files=all"]):
        raise SystemExit("Collect from a clean Lab revision")
    files = subprocess.check_output(
        ["git", "-C", lab, "ls-files", "-z", "--", "tests/*.vilox.ts"], text=True
    ).strip("\0").split("\0")
    if not files or not files[0]:
        raise SystemExit("No tracked Lab cases in the supplied checkout")
    with tempfile.TemporaryDirectory() as directory:
        request = Path(directory) / "input.json"
        request.write_text(json.dumps({"root": str(lab), "entryPoints": sorted(files)}))
        output = subprocess.check_output([
            runtime / "node/bin/node", runtime / "worker/dist/runner.js",
            "collect", request, Path(directory) / "snapshot.json",
        ])
    tests = json.loads(output)["manifest"]
    inventory = {"buildId": manifest["buildId"], "labRevision": revision,
                 "cases": sorted(f'{test["file"]}#{test["testId"]}' for test in tests)}
    if inventory["cases"] != ALL_CASES:
        raise SystemExit("Worker inventory differs from the reviewed Lab catalog")
    return inventory


def distribution(samples):
    if not samples:
        return {"count": 0}
    values = sorted(samples)
    return {"count": len(values), "p50Ms": values[(len(values)-1)//2],
            "p95Ms": values[(95*len(values)-1)//100], "maxMs": values[-1]}


def audit_json(path):
    try:
        value = json.loads(path.read_text())
    except (OSError, UnicodeError, json.JSONDecodeError):
        raise SystemExit("Lab audit input is not readable JSON")
    if not isinstance(value, dict):
        raise SystemExit("Lab audit input must contain a JSON object")
    return value


def audit_path(root, *parts):
    path = (root / Path(*parts)).resolve()
    if root.resolve() not in path.parents:
        raise SystemExit("Lab run evidence contains an unsafe path")
    return path


def audit_devices(run):
    rows = (run.get("snapshot") or {}).get("devices")
    if not isinstance(rows, list):
        raise SystemExit("Lab run snapshot has no devices")
    devices = {}
    for row in rows:
        if not isinstance(row, dict) or not all(isinstance(row.get(key), str) and row[key]
                                                  for key in ("deviceId", "platform", "kind")):
            raise SystemExit("Lab run snapshot contains an invalid device")
        role = f'{row["platform"]}/{row["kind"]}'
        if row["deviceId"] in devices or role in devices.values():
            raise SystemExit("Lab run snapshot contains duplicate device roles")
        devices[row["deviceId"]] = role
    return devices


def audit_cell_key(cell):
    if not isinstance(cell, dict) or not isinstance(cell.get("caseId"), str) or not cell["caseId"]:
        raise SystemExit("Lab result contains an invalid cell")
    if not isinstance(cell.get("deviceId"), str) or not isinstance(cell.get("attempt"), int) or cell["attempt"] < 1:
        raise SystemExit("Lab result cell has no attempt identity")
    return cell["caseId"], cell["deviceId"], cell["attempt"]


def audit_error_code(value):
    if not isinstance(value, str):
        return None
    try:
        value = json.loads(value) if value.startswith('"') else value
    except json.JSONDecodeError:
        pass
    match = re.match(r"[A-Z][A-Z0-9_]{2,}", value.strip()) if isinstance(value, str) else None
    return match.group(0) if match else None


def audit_automation_type(step):
    native = step.get("nativeAction")
    if isinstance(native, str) and native:
        return native
    action = step.get("action")
    return action if isinstance(action, str) and action else None


def audit_step_ms(step):
    duration = step.get("durationMs")
    if not isinstance(duration, int) or duration < 0:
        return None
    review = step.get("review") if isinstance(step.get("review"), dict) else {}
    evidence = step.get("evidenceTiming") if isinstance(step.get("evidenceTiming"), dict) else {}
    model_ms = review.get("durationMs") if isinstance(review.get("durationMs"), int) and review["durationMs"] >= 0 else 0
    evidence_ms = evidence.get("durationMs") if isinstance(evidence.get("durationMs"), int) and evidence["durationMs"] >= 0 else 0
    automation_ms = max(duration - model_ms, 0)
    return automation_ms, max(automation_ms - evidence_ms, 0), model_ms, evidence_ms


def audit_steps(run_dir, cell):
    path = audit_path(run_dir, cell["caseId"], cell["deviceId"], "attempts", f'{cell["attempt"]:03d}', "steps.jsonl")
    steps, issues = [], []
    try:
        lines = path.read_text().splitlines()
    except FileNotFoundError:
        lines = []
        issues.append({"kind": "missingSteps"})
    except (OSError, UnicodeError):
        lines = []
        issues.append({"kind": "unreadableSteps"})
    for line_number, line in enumerate(lines, 1):
        if not line.strip():
            continue
        try:
            step = json.loads(line)
            if not isinstance(step, dict):
                raise ValueError
            steps.append(step)
        except (json.JSONDecodeError, ValueError):
            issues.append({"kind": "invalidStep", "line": line_number})

    if not steps and not issues:
        issues.append({"kind": "emptySteps"})
    failed = {step["index"]: step for step in steps
              if isinstance(step.get("index"), int) and (step.get("status") != "passed" or step.get("error"))}
    paired = {}
    for step in steps:
        assertion = step.get("assertion")
        if not isinstance(assertion, dict) or assertion.get("kind") != "rejection" or step.get("status") != "passed":
            continue
        rejected = assertion.get("rejectedStep")
        original = failed.get(rejected)
        expected, actual = audit_error_code(assertion.get("expected")), audit_error_code(assertion.get("actual"))
        error = audit_error_code(original.get("error")) if original else None
        if (original and original.get("status") == "failed" and rejected < step["index"]
                and original.get("attempt") == step.get("attempt") == cell["attempt"]
                and expected and expected == actual == error):
            paired[rejected] = {"stepIndex": step.get("index"), "assertionId": assertion.get("id")}
    errors = [{
        "stepIndex": index, "operation": step.get("action"), "actionType": audit_automation_type(step),
        "errorCode": audit_error_code(step.get("error")) or "UNCLASSIFIED_ERROR",
        "classification": "expectedRejection" if index in paired else "unexpectedError",
        "rejectedBy": paired.get(index),
    } for index, step in sorted(failed.items())]

    automation_ms, operation_ms, slow, excluded, maximum = [], [], [], [], None
    total_model_ms, total_evidence_ms = 0, 0
    errors_by_index = {error["stepIndex"]: error for error in errors}
    for step in steps:
        action_type, measured = audit_automation_type(step), audit_step_ms(step)
        review = step.get("review")
        if isinstance(review, dict) and isinstance(review.get("durationMs"), int) and review["durationMs"] >= 0:
            total_model_ms += review["durationMs"]
        evidence = step.get("evidenceTiming")
        if isinstance(evidence, dict) and isinstance(evidence.get("durationMs"), int) and evidence["durationMs"] >= 0:
            total_evidence_ms += evidence["durationMs"]
        if action_type is None or measured is None:
            continue
        step_automation_ms, step_operation_ms, step_model_ms, step_evidence_ms = measured
        row = {"stepIndex": step.get("index"), "operation": step.get("action"), "actionType": action_type,
               "automationMs": step_automation_ms, "operationMs": step_operation_ms,
               "modelMs": step_model_ms, "evidenceMs": step_evidence_ms}
        error = errors_by_index.get(step.get("index"))
        if error:
            error.update({"automationMs": step_automation_ms, "operationMs": step_operation_ms,
                          "modelMs": step_model_ms, "evidenceMs": step_evidence_ms})
        if error and error["classification"] == "expectedRejection":
            excluded.append(row)
            continue
        automation_ms.append(step_automation_ms)
        operation_ms.append(step_operation_ms)
        if maximum is None or step_automation_ms > maximum["automationMs"]:
            maximum = row
        if step_automation_ms > AUDIT_THRESHOLDS["automationActionMs"]:
            slow.append(row)
    return {
        "count": len(steps), "issues": issues,
        "actions": {"automationMs": distribution(automation_ms), "operationMs": distribution(operation_ms)},
        "slowActions": slow, "excludedExpectedRejectionActions": excluded, "maxAction": maximum,
        "errors": errors, "modelMs": total_model_ms, "evidenceMs": total_evidence_ms,
    }


def audit_log(run_dir, cell):
    path = audit_path(run_dir, cell["caseId"], cell["deviceId"], "attempts", f'{cell["attempt"]:03d}', "device-log-status.json")
    if not path.is_file():
        return {"status": "missing"}
    try:
        value = json.loads(path.read_text())
    except (OSError, UnicodeError, json.JSONDecodeError):
        return {"status": "invalid"}
    if not isinstance(value, dict) or not isinstance(value.get("status"), str):
        return {"status": "invalid"}
    if value["status"] == "recorded":
        archives = (audit_path(run_dir, path.parent.relative_to(run_dir.resolve()), name)
                    for name in ("device.log", "device.log.gz"))
        if not any(archive.is_file() and archive.stat().st_size for archive in archives):
            return {"status": "missing"}
    return {"status": value["status"], "reason": audit_error_code(value.get("reason"))}


def audit_attempt(run_dir, cell):
    steps = audit_steps(run_dir, cell)
    duration, automation = cell.get("durationMs"), cell.get("automationMs")
    if not isinstance(automation, int) and isinstance(duration, int):
        ai = cell.get("aiTiming")
        model_ms = ai.get("durationMs") if isinstance(ai, dict) else None
        if not isinstance(model_ms, int):
            model_ms = steps.get("modelMs", 0)
        automation = max(duration - model_ms, 0)
    # Evidence from one step can overlap another operation. Only split it at step scope.
    return {"attempt": cell["attempt"], "status": cell.get("status"), "durationMs": duration,
            "automationMs": automation, **steps, "log": audit_log(run_dir, cell)}


def audit_timings(run_dir, devices):
    path = audit_path(run_dir, "timings.json")
    if not path.is_file():
        return {}
    try:
        rows = json.loads(path.read_text())
    except (OSError, UnicodeError, json.JSONDecodeError):
        return {}
    if not isinstance(rows, list):
        return {}
    phases = {role: {} for role in devices.values()}
    for row in rows:
        if not isinstance(row, dict) or row.get("deviceId") not in devices or not isinstance(row.get("phase"), str):
            continue
        raw_samples = row.get("samplesMs")
        samples = [sample for sample in raw_samples if isinstance(sample, int) and sample >= 0] \
            if isinstance(raw_samples, list) else []
        stats = distribution(samples)
        if isinstance(row.get("durationMs"), int):
            stats["totalMs"] = row["durationMs"]
        phases[devices[row["deviceId"]]][row["phase"]] = stats
    return phases


def audit_change(current, baseline):
    current_ms, baseline_ms = current.get("maxMs"), (baseline or {}).get("maxMs")
    if not isinstance(current_ms, int) or not isinstance(baseline_ms, int):
        return {"comparable": False}
    delta = current_ms - baseline_ms
    return {"comparable": True, "baselineMaxMs": baseline_ms, "deltaMaxMs": delta,
            "changePercent": round(delta * 100 / baseline_ms, 2) if baseline_ms else None}


def audit_cells(run_dir, cells, devices, matrix=None):
    groups = {}
    for cell in cells:
        case_id, device_id, _ = audit_cell_key(cell)
        if device_id not in devices:
            raise SystemExit("Lab result cell refers to an unknown device")
        groups.setdefault((case_id, devices[device_id], device_id), []).append(audit_attempt(run_dir, cell))
    result = []
    for (case_id, role, device_id), attempts in groups.items():
        durations = [attempt["durationMs"] for attempt in attempts if isinstance(attempt["durationMs"], int)]
        automation = [attempt["automationMs"] for attempt in attempts if isinstance(attempt["automationMs"], int)]
        info = matrix.get((case_id, device_id), {}) if matrix is not None else {}
        statuses = Counter(attempt["status"] for attempt in attempts if isinstance(attempt["status"], str))
        maximum = max((attempt["maxAction"] for attempt in attempts if attempt["maxAction"]),
                      key=lambda item: item["automationMs"], default=None)
        result.append({
            "caseId": case_id, "deviceRole": role,
            "status": info.get("status") or (statuses.most_common(1)[0][0] if statuses else None),
            "attemptsPlanned": info.get("attempts"), "passedAttempts": info.get("passedAttempts"),
            "evidenceIncomplete": bool(info.get("evidenceIncomplete")),
            "durationMs": distribution(durations), "automationMs": distribution(automation),
            "maxAction": maximum, "attempts": attempts,
        })
    return result


def audit_run(args):
    report = audit_json(args.report)
    run, result, matrix = report.get("run"), report.get("result"), report.get("matrix")
    if not isinstance(run, dict) or not isinstance(result, dict) or not isinstance(matrix, list):
        raise SystemExit("Lab report must contain run, result, and matrix")
    raw_run = audit_json(args.run_dir / "run.json")
    raw_result = audit_json(args.run_dir / "result.json")
    run_ids = {run.get("runId"), result.get("runId"), raw_run.get("runId"), raw_result.get("runId")}
    if len(run_ids) != 1 or not isinstance(next(iter(run_ids)), str):
        raise SystemExit("Lab report and raw run have different run IDs")
    devices = audit_devices(run)
    if devices != audit_devices(raw_run):
        raise SystemExit("Lab report and raw run disagree on device roles")
    cells, raw_cells = result.get("cells"), raw_result.get("cells")
    if not isinstance(cells, list) or not isinstance(raw_cells, list):
        raise SystemExit("Lab result has no attempt cells")
    raw_by_key = {audit_cell_key(cell): cell for cell in raw_cells}
    if len(raw_by_key) != len(raw_cells):
        raise SystemExit("Raw result contains duplicate attempt cells")
    if len(cells) != len(raw_cells) or {audit_cell_key(cell) for cell in cells} != set(raw_by_key):
        raise SystemExit("Lab report and raw run cover different attempts")
    for cell in cells:
        raw = raw_by_key.get(audit_cell_key(cell))
        if not raw or (cell.get("status"), cell.get("durationMs")) != (raw.get("status"), raw.get("durationMs")):
            raise SystemExit("Lab report and raw run disagree on an attempt")
    if not all(isinstance(cell, dict) for cell in matrix):
        raise SystemExit("Lab matrix contains an invalid cell")
    matrix = {(cell.get("caseId"), cell.get("deviceId")): cell for cell in matrix}
    if len(matrix) != len(report["matrix"]) or \
            set(matrix) != {(cell["caseId"], cell["deviceId"]) for cell in cells}:
        raise SystemExit("Lab matrix does not cover the report attempts")

    current = audit_cells(args.run_dir, cells, devices, matrix)
    current_phases = audit_timings(args.run_dir, devices)
    changed_devices = []
    baseline = baseline_groups = baseline_phases = None
    if args.baseline:
        baseline = audit_json(args.baseline / "run.json")
        baseline_result = audit_json(args.baseline / "result.json")
        if baseline.get("runId") != baseline_result.get("runId") or not isinstance(baseline_result.get("cells"), list):
            raise SystemExit("Baseline raw run has no matching result")
        baseline_devices = audit_devices(baseline)
        changed_devices = sorted(role for device_id, role in devices.items()
                                 if role in baseline_devices.values() and baseline_devices.get(device_id) != role)
        baseline_groups = audit_cells(args.baseline, baseline_result["cells"], baseline_devices)
        baseline_phases = audit_timings(args.baseline, baseline_devices)
        baseline_by_key = {(row["caseId"], row["deviceRole"]): row for row in baseline_groups}
        for row in current:
            reference = None if row["deviceRole"] in changed_devices else baseline_by_key.get((row["caseId"], row["deviceRole"]))
            row["baseline"] = reference and {
                "durationMs": reference["durationMs"], "automationMs": reference["automationMs"],
                "maxAction": reference["maxAction"],
            }
            row["change"] = {
                "durationMs": audit_change(row["durationMs"], reference and reference["durationMs"]),
                "automationMs": audit_change(row["automationMs"], reference and reference["automationMs"]),
            }
    else:
        for row in current:
            row["baseline"], row["change"] = None, None

    roles = {}
    for role in sorted(set(devices.values())):
        rows = [row for row in current if row["deviceRole"] == role]
        attempts = [attempt for row in rows for attempt in row["attempts"]]
        stats = {
            "cells": len(rows), "attempts": len(attempts),
            "durationMs": distribution([attempt["durationMs"] for attempt in attempts if isinstance(attempt["durationMs"], int)]),
            "automationMs": distribution([attempt["automationMs"] for attempt in attempts if isinstance(attempt["automationMs"], int)]),
            "maxAction": max((row["maxAction"] for row in rows if row["maxAction"]),
                             key=lambda item: item["automationMs"], default=None),
            "phases": current_phases.get(role, {}),
            "logs": dict(Counter(attempt["log"]["status"] for attempt in attempts)),
        }
        if baseline_groups is not None and role not in changed_devices:
            base_rows = [row for row in baseline_groups if row["deviceRole"] == role]
            base_attempts = [attempt for row in base_rows for attempt in row["attempts"]]
            reference = {
                "durationMs": distribution([attempt["durationMs"] for attempt in base_attempts
                                            if isinstance(attempt["durationMs"], int)]),
                "automationMs": distribution([attempt["automationMs"] for attempt in base_attempts
                                              if isinstance(attempt["automationMs"], int)]),
                "maxAction": max((row["maxAction"] for row in base_rows if row["maxAction"]),
                                 key=lambda item: item["automationMs"], default=None),
                "phases": (baseline_phases or {}).get(role, {}),
                "logs": dict(Counter(attempt["log"]["status"] for attempt in base_attempts)),
            }
            stats["baseline"] = reference
            stats["change"] = {
                "durationMs": audit_change(stats["durationMs"], reference["durationMs"]),
                "automationMs": audit_change(stats["automationMs"], reference["automationMs"]),
            }
        else:
            stats["baseline"] = stats["change"] = None
        roles[role] = stats

    hotspots, matched = [], 0
    expected_errors = 0
    for row in current:
        if row["baseline"]:
            matched += 1
        for attempt in row["attempts"]:
            expected_errors += sum(error["classification"] == "expectedRejection" for error in attempt["errors"])
            if isinstance(attempt["durationMs"], int) and attempt["durationMs"] > AUDIT_THRESHOLDS["attemptMs"]:
                hotspots.append({"kind": "attemptDuration", "blocking": False, "caseId": row["caseId"],
                                 "deviceRole": row["deviceRole"], "attempt": attempt["attempt"],
                                 "durationMs": attempt["durationMs"]})
            for action in attempt["slowActions"]:
                hotspots.append({"kind": "automationAction", "blocking": False, "caseId": row["caseId"],
                                 "deviceRole": row["deviceRole"], "attempt": attempt["attempt"], **action})
    hotspots.sort(key=lambda item: item.get("automationMs", item.get("durationMs", 0)), reverse=True)
    return {
        "schemaVersion": 1, "mode": "advisory", "runId": run.get("runId"),
        "baselineRunId": baseline.get("runId") if baseline else None, "status": result.get("status"),
        "thresholds": {**AUDIT_THRESHOLDS, "automationIncludesEvidence": True,
                       "operationExcludesEvidence": True, "blocking": False}, "roles": roles,
        "cells": sorted(current, key=lambda row: (row["caseId"], row["deviceRole"])), "hotspots": hotspots,
        "summary": {
            "cells": len(current), "attempts": len(cells),
            "stepIssues": sum(len(attempt["issues"]) for row in current for attempt in row["attempts"]),
            "slowAttempts": sum(item["kind"] == "attemptDuration" for item in hotspots),
            "logs": dict(Counter(attempt["log"]["status"] for row in current for attempt in row["attempts"])),
            "slowAutomationActions": sum(len(attempt["slowActions"]) for row in current for attempt in row["attempts"]),
            "expectedRejections": expected_errors,
            "unexpectedStepErrors": sum(error["classification"] == "unexpectedError"
                                        for row in current for attempt in row["attempts"] for error in attempt["errors"]),
            "baselineMatchedCells": matched if baseline else None,
            "changedDeviceRoles": changed_devices,
        },
    }


def verify_lab_inputs(lab, run_dir, suite, run_id):
    """Compare the archived execution inputs to the independent checkout at collection time."""
    revision = suite["labRevision"]
    if not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise SystemExit("Invalid Lab revision")
    record = audit_json(run_dir / "run.json")
    if record.get("snapshot", {}).get("runtime", {}).get("buildId") != suite["buildId"]:
        raise SystemExit("Raw run and Lab inventory belong to different builds")
    if record.get("runId") != run_id:
        raise SystemExit("The input archive belongs to another run")
    inputs = run_dir / "inputs"
    tests = audit_json(inputs / "snapshot.json")["manifest"]
    identities = sorted(f'{test["file"]}#{test["testId"]}' for test in tests)
    # A case-ID selection freezes the registrations of every sibling in its file.
    files = {case.split("#")[0] for case in suite["cases"]}
    if identities != [case for case in ALL_CASES if case.split("#")[0] in files]:
        raise SystemExit("Archived Worker selection differs from the collected Lab cases")
    seen = set()
    for entry in audit_json(inputs / "manifest.json")["files"]:
        path = entry["path"]
        if path in seen:
            raise SystemExit(f"Duplicate Lab input: {path}")
        seen.add(path)
        archived = audit_path(inputs / "files", path).read_bytes()
        expected = subprocess.check_output(["git", "-C", lab, "cat-file", "blob", f"{revision}:{path}"])
        if archived != expected or hashlib.sha256(archived).hexdigest() != entry["sha256"]:
            raise SystemExit(f"Archived input differs from the collected Lab revision: {path}")
    if not {test["file"] for test in tests}.issubset(seen):
        raise SystemExit("Lab input archive is missing test sources")


def summarize(report, candidate, plan):
    run = report["run"]
    result = report["result"]
    snapshot = run["snapshot"]
    cases, roles = plan["cases"], set(plan["roles"])
    if any(record["status"] != "passed" or record.get("cleanupErrors") or record.get("evidenceIncomplete")
           for record in (run, result)):
        raise SystemExit("Lab requires a passing run with complete evidence and successful cleanup")
    if run["runId"] != result["runId"] or run["kind"] != "run" or run.get("rerunOf"):
        raise SystemExit("Use one complete Lab run for acceptance")
    devices = {d["deviceId"]: f'{d["platform"]}/{d["kind"]}' for d in snapshot["devices"]}
    if set(devices.values()) != roles or len(devices) != len(roles) or set(run["devices"]) != devices.keys():
        raise SystemExit("Lab devices differ from the candidate plan")
    if sorted(case["caseId"] for case in run["cases"]) != cases or any(
            case["caseId"] != f'{case["path"]}#{case["testId"]}' for case in run["cases"]):
        raise SystemExit("Run the exact Lab cases collected from the candidate")

    def key(cell):
        if cell["caseId"] != f'{cell["casePath"]}#{cell["testId"]}':
            raise SystemExit("Lab cell identity differs from the collected test")
        if cell["status"] != "passed" or cell.get("evidenceIncomplete") or cell.get("cleanupErrors"):
            raise SystemExit("Lab requires complete, passing cells and attempts")
        return cell["caseId"], cell["deviceId"]

    repeat = run["repeat"]
    expected = {(case, device) for case in cases for device in devices}
    matrix = report["matrix"]
    if len(matrix) != len(expected) or {key(cell) for cell in matrix} != expected or any(
            cell["passedAttempts"] != repeat or cell["attempts"] != repeat for cell in matrix):
        raise SystemExit("The Lab matrix must cover every case and device exactly once")
    attempts = result["cells"]
    if repeat < 1 or len(attempts) != len(expected) * repeat:
        raise SystemExit("The Lab report has an incomplete attempt count")
    remaining = {(pair, number) for pair in expected for number in range(1, repeat + 1)}
    starts, ends = {}, {}
    automation = {role: [] for role in roles}
    reviews = {role: [] for role in roles}
    for cell in attempts:
        attempt = key(cell), cell["attempt"]
        if attempt not in remaining:
            raise SystemExit("Unexpected or duplicate Lab attempt")
        remaining.remove(attempt)
        device = cell["deviceId"]
        ai = cell.get("aiTiming")
        net = cell.get("automationMs")
        if not ai or not isinstance(net, int) or net < 0 or net + ai["durationMs"] != cell["durationMs"]:
            raise SystemExit("Missing or inconsistent attempt timing")
        samples = ai.get("samplesMs", [])
        if ai["failures"] or ai["requests"] != len(samples):
            raise SystemExit("Missing or failed AI reviews")
        if cell["caseId"] in GROUPS["vision"] and not samples:
            raise SystemExit("Missing model review for a selected vision check")
        role = devices[device]
        automation[role].append(net)
        reviews[role].extend(samples)
        start = datetime.fromisoformat(cell["startedAt"])
        end = datetime.fromisoformat(cell["finishedAt"])
        if end < start:
            raise SystemExit("Lab attempt finished before it started")
        starts[device] = min(starts.get(device, start), start)
        ends[device] = max(ends.get(device, end), end)
    if len(devices) > 1 and max(starts.values()) >= min(ends.values()):
        raise SystemExit("Device execution windows must overlap")
    return {"runId": run["runId"], "buildId": snapshot["runtime"]["buildId"], "mode": plan["mode"],
            "sha256": candidate["sha256"], "roles": sorted(devices.values()),
            "cases": len(cases), "passed": len(matrix), "repeat": repeat,
            "automation": {role: distribution(automation[role]) for role in sorted(roles)},
            "ai": {role: distribution(reviews[role]) for role in sorted(roles)}}


def plan_digest(plan):
    return hashlib.sha256(json.dumps(plan, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def check(receipt, candidate, plan):
    validate_plan(plan)
    if receipt.get("planSha256") != plan_digest(plan) or receipt.get("mode") != plan["mode"]:
        raise SystemExit("Acceptance belongs to another release plan")
    if receipt.get("buildId") != candidate["buildId"] or receipt.get("sha256") != candidate["sha256"]:
        raise SystemExit("Lab acceptance belongs to a different build or archive")
    cases, roles = plan["cases"], plan["roles"]
    if (receipt.get("inventorySha256") != inventory_digest(cases) or receipt.get("roles") != roles
            or receipt.get("cases") != len(cases) or receipt.get("passed") != len(cases) * len(roles)):
        raise SystemExit("Incomplete or substituted Lab selection")
    if not re.fullmatch(r"[a-f0-9]{40}", receipt.get("labRevision", "")):
        raise SystemExit("Missing Lab checkout revision")
    if receipt.get("hostChecks") != host_checks(plan):
        raise SystemExit("Missing candidate host checks")
    if not cases:
        if receipt.get("runId"):
            raise SystemExit("Unexpected Lab run for host-only verification")
        return
    if not re.fullmatch(r"[0-9]{8}-[0-9]{6}-[a-f0-9]{6}", receipt.get("runId", "")):
        raise SystemExit("A Lab run ID is required")
    repeat = receipt.get("repeat", 0)
    if type(repeat) is not int or repeat < 1:
        raise SystemExit("Missing Lab repeat count")
    expected = len(cases) * len(roles) * repeat
    if receipt.get("recordedLogs") != expected or receipt.get("evidenceIssues") != 0:
        raise SystemExit("Missing or incomplete Lab evidence")
    if receipt.get("performance") not in ("recorded", "compared", "investigate"):
        raise SystemExit("Missing performance assessment or confirmed severe slowdown")
    for role in roles:
        stats = receipt["automation"][role]
        ai = receipt["ai"][role]
        if stats["count"] != len(cases) * repeat or ai["count"] < len(set(cases) & set(GROUPS["vision"])) * repeat:
            raise SystemExit(f"{role}: incomplete automation or AI measurements")
        for group in (stats, ai):
            if group["count"] and not 0 <= group["p50Ms"] <= group["p95Ms"] <= group["maxMs"]:
                raise SystemExit(f"{role}: invalid latency distribution")


def previous_baseline(lab, run, tag):
    """Use a prior passing run of the published version on the same simulators."""
    devices = audit_devices(run)
    selected = {case["caseId"] for case in run["cases"]}
    for path in sorted((lab / "runs").glob("*/run.json"), reverse=True):
        if path.parent.name >= run["runId"]:
            continue
        prior = audit_json(path)
        if (prior.get("status") != "passed" or prior.get("snapshot", {}).get("runtime", {}).get("version") != tag[1:]
                or not (path.parent / "result.json").is_file()):
            continue
        previous = audit_devices(prior)
        if (all(previous.get(device) == role for device, role in devices.items())
                and any(case["caseId"] in selected for case in prior["cases"])):
            return path.parent
    return None


def performance(audit, confirmation, run_dir):
    """Compare identical cases on the same device. Require independent reproduction to block."""
    if not audit["baselineRunId"]:
        if confirmation:
            raise SystemExit("Supply --baseline with --confirmation")
        return "recorded"
    severe = {}
    for row in audit["cells"]:
        comparison = row["change"]["automationMs"]
        if comparison["comparable"] and comparison["deltaMaxMs"] >= 5000 and (comparison["changePercent"] or 0) >= 100:
            severe[row["caseId"], row["deviceRole"]] = comparison["baselineMaxMs"]
    audit["severeSlowdowns"] = [{"caseId": key[0], "role": key[1]} for key in severe]
    if not severe:
        return "compared" if audit["summary"]["baselineMatchedCells"] else "recorded"
    if not confirmation:
        return "investigate"
    rerun = audit_json(confirmation / "run.json")
    result = audit_json(confirmation / "result.json")
    current = audit_json(run_dir / "run.json")
    if (rerun["runId"] == current["runId"] or rerun["runId"] != result["runId"]
            or rerun["status"] != "passed" or rerun.get("cleanupErrors") or result.get("cleanupErrors")
            or rerun.get("evidenceIncomplete") or result.get("evidenceIncomplete")
            or rerun["snapshot"]["runtime"]["buildId"] != current["snapshot"]["runtime"]["buildId"]
            or result["status"] != "passed"):
        raise SystemExit("Performance confirmation requires another passing run of the same candidate")
    devices = audit_devices(current)
    audit["confirmationRunId"] = rerun["runId"]
    repeated = set()
    for cell in result["cells"]:
        key = cell["caseId"], devices.get(cell["deviceId"])
        if key in severe and cell["status"] == "passed":
            repeated.add(key)
            baseline = severe[key]
            if cell["automationMs"] >= max(2 * baseline, baseline + 5000):
                return "regression"
    if repeated != set(severe):
        raise SystemExit("Confirmation must cover every flagged case on its original simulator")
    return "compared"


def checked_summary(candidate, suite, report, lab, run_dir, plan, baseline=None, confirmation=None):
    if suite["buildId"] != candidate["buildId"] or suite["cases"] != plan["cases"]:
        raise SystemExit("Lab suite differs from the candidate plan")
    data = audit_json(report)
    receipt = summarize(data, candidate, plan)
    verify_lab_inputs(lab, run_dir, suite, receipt["runId"])
    if baseline is None:
        baseline = previous_baseline(lab, data["run"], plan["base"])
    if baseline:
        prior = audit_json(baseline / "run.json")
        if (prior["status"] != "passed" or prior["runId"] == receipt["runId"]
                or prior["snapshot"]["runtime"]["version"] != plan["base"][1:]):
            raise SystemExit("Expected a passing baseline from the planned release tag")
    audit = audit_run(argparse.Namespace(report=report, run_dir=run_dir, baseline=baseline))
    summary = audit["summary"]
    receipt.update(hostChecks=suite["hostChecks"], inventorySha256=inventory_digest(suite["cases"]),
                   labRevision=suite["labRevision"], baselineRunId=audit["baselineRunId"],
                   planSha256=plan_digest(plan), recordedLogs=summary["logs"].get("recorded", 0),
                   evidenceIssues=summary["stepIssues"] + summary["unexpectedStepErrors"],
                   performance=performance(audit, confirmation, run_dir))
    audit["performance"] = receipt["performance"]
    if "confirmationRunId" in audit:
        receipt["confirmationRunId"] = audit["confirmationRunId"]
    return receipt, audit


def host_checks(plan):
    checks = ["runtime"]
    if any(path.startswith("studio/") for path in plan["paths"]):
        checks.append("studio")
    if any("mcp" in path or path.startswith(("engine/cmd/vilox/", "contracts/")) for path in plan["paths"]):
        checks.append("mcp")
    return checks


def check_studio(cli):
    status = json.loads(subprocess.check_output([cli, "engine", "status"]))
    url = status["webURL"]
    if urlsplit(url).hostname not in ("127.0.0.1", "::1", "localhost"):
        raise SystemExit("Expected Studio on the local candidate")
    browser = os.environ.get("VILOX_CHROME", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    with tempfile.TemporaryDirectory() as profile:
        html = subprocess.check_output([
            browser, "--headless", "--no-first-run", "--disable-background-networking",
            "--disable-sync", "--disable-extensions", "--user-data-dir=" + profile,
            "--dump-dom", url,
        ], text=True, timeout=45)
    if "<main" not in html or 'class="shell-main"' not in html:
        raise SystemExit("Studio did not render its application shell")


def check_mcp(cli):
    requests = [
        {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
            "protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "release", "version": "1"}}},
        {"jsonrpc": "2.0", "method": "notifications/initialized"},
        {"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {}},
    ]
    replies = {}
    with subprocess.Popen([cli, "mcp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
        try:
            for message in requests:
                proc.stdin.write(json.dumps(message) + "\n")
                proc.stdin.flush()
                if "id" not in message:
                    continue
                if not select.select([proc.stdout], [], [], 30)[0]:
                    raise SystemExit("Candidate MCP did not respond")
                reply = json.loads(proc.stdout.readline())
                if reply.get("id") != message["id"] or "result" not in reply:
                    raise SystemExit("Invalid candidate MCP response")
                replies[message["id"]] = reply["result"]
        finally:
            proc.stdin.close()
            if proc.poll() is None:
                proc.terminate()
    tools = {item["name"] for item in replies.get(2, {}).get("tools", [])}
    if not replies.get(1, {}).get("serverInfo") or not {"vilox_run", "vilox_case"} <= tools:
        raise SystemExit("Candidate MCP discovery failed")


def verify_installation(args, candidate, plan):
    if not (args.runtime and args.vilox):
        raise SystemExit("Supply the installed candidate --runtime and --vilox")
    runtime = args.runtime.resolve()
    manifest = audit_json(runtime / "manifest.json")
    cli = args.vilox.resolve()
    version = json.loads(subprocess.check_output([cli, "version"]))
    selected = version.get("runtime", {})
    daemon = version.get("daemon", {})
    for record in (manifest, selected, daemon):
        if (record.get("buildId"), record.get("version")) != (candidate["buildId"], candidate["version"]):
            raise SystemExit("Runtime, selected installation and running Engine must match the verified candidate")
    if (daemon.get("phase") != "ready" or version.get("version") != candidate["version"]
            or not manifest.get("installationId") or manifest["installationId"] != selected.get("installationId")
            or version.get("schemaHash") != daemon.get("schemaHash")
            or version.get("protocolVersion") != daemon.get("protocolVersion")):
        raise SystemExit("Start the verified candidate with its own CLI and isolated Engine before acceptance")

    checks = host_checks(plan)
    if "studio" in checks:
        check_studio(cli)
    if "mcp" in checks:
        check_mcp(cli)
    return dict(collect(runtime, args.lab), hostChecks=checks)


def run_candidate(args, candidate, inventory, report, plan):
    if not args.workspace or not args.device:
        raise SystemExit("Supply a Lab workspace and the simulators listed by the plan")
    suite = verify_installation(args, candidate, plan)
    suite.update(cases=plan["cases"], planSha256=plan_digest(plan))
    roles = set(plan["roles"])
    cli = args.vilox.resolve()
    workspaces = json.loads(subprocess.check_output([cli, "workspace", "list"]))
    if not any(w["workspaceId"] == args.workspace and Path(w["root"]).resolve() == args.lab.resolve()
               for w in workspaces):
        raise SystemExit("--workspace must point to the supplied Lab checkout")
    listing = json.loads(subprocess.check_output([cli, "device", "list"]))
    devices = {d["deviceId"]: d for d in listing["devices"]}
    targets = [devices.get(key, {}) for key in args.device]
    if len(targets) != len(roles) or {f'{d.get("platform")}/{d.get("kind")}' for d in targets} != roles:
        raise SystemExit("Select one device per required role: " + ", ".join(sorted(roles)))
    if any(d.get("state") != "idle" or not d.get("ready") for d in targets):
        raise SystemExit("Prepare the selected devices and wait for them to be idle before acceptance")

    command = [sys.executable, "run.py", "--vilox", cli, "--workspace", args.workspace,
               "--state", args.stage / "lab-backend", "--output", report]
    for device in args.device:
        command.extend(["--device", device])
    for case in suite["cases"]:
        command.extend(["--case", case])
    if args.no_build:
        command.append("--no-build")

    # Leave the inventory in place after interruption to prevent resubmission.
    with inventory.open("x") as stream:
        json.dump(suite, stream, indent=2)
    with (args.stage / "lab.log").open("x") as log:
        result = subprocess.run(command, cwd=args.lab, stdout=log, stderr=subprocess.STDOUT)
    if result.returncode and not report.is_file():
        raise SystemExit(f"Lab exited with status {result.returncode}. Inspect {args.stage / 'lab.log'}")
    return result.returncode


def qualify(args):
    """Qualify one signed archive and retain its independent, replayable evidence."""
    args.stage = args.stage.resolve()
    candidate = audit_json(args.stage / "verify.json")
    verified = subprocess.check_output([sys.executable, Path(__file__).with_name("release.py"),
                                        "verify", "--assets", args.stage / "release"])
    if json.loads(verified) != candidate:
        raise SystemExit("Release assets differ from the pinned verification")
    plan = audit_json(args.stage / "lab-plan.json")
    validate_plan(plan)
    inventory = args.stage / "lab-cases.json"
    saved = args.stage / "lab-report.json"
    accepted = args.stage / "acceptance.json"
    report = args.report or saved
    previous = audit_json(accepted) if accepted.exists() else None
    prior_assessment = args.stage / "initial-assessment.json"
    if prior_assessment.exists() and not previous:
        raise SystemExit("Review the recorded performance confirmation before using another stage")
    if not plan["cases"]:
        if args.device or args.report or args.run_dir or args.baseline or args.confirmation:
            raise SystemExit("Host-only plan does not take Lab devices or reports")
        if previous:
            check(previous, candidate, plan)
        else:
            suite = verify_installation(args, candidate, plan)
            receipt = dict(buildId=candidate["buildId"], sha256=candidate["sha256"], mode=plan["mode"],
                           planSha256=plan_digest(plan), inventorySha256=inventory_digest([]),
                           roles=[], cases=0, passed=0, labRevision=suite["labRevision"], hostChecks=suite["hostChecks"])
            check(receipt, candidate, plan)
            save_json(accepted, receipt)
        print("Verified signed installation and Lab collection. No simulator selected.")
        return
    runner_status = 0
    if args.report is None and not report.exists():
        if args.run_dir or inventory.exists() or accepted.exists() or (args.stage / "lab.log").exists():
            raise SystemExit("Check the earlier run and supply its existing report with --report")
        runner_status = run_candidate(args, candidate, inventory, report, plan)
    suite = audit_json(inventory)
    if suite.get("planSha256") != plan_digest(plan):
        raise SystemExit("Lab selection belongs to another candidate plan")
    data = audit_json(report)
    run_id = (data.get("run") or {}).get("runId")
    if not isinstance(run_id, str) or not re.fullmatch(r"[0-9]{8}-[0-9]{6}-[a-f0-9]{6}", run_id):
        raise SystemExit("Invalid Lab run ID")
    if args.report and saved.exists() and data != audit_json(saved):
        raise SystemExit("This stage already contains a different Lab report")
    if previous and previous.get("runId") != run_id:
        raise SystemExit("This stage already accepted a different Lab run")
    run_dir = args.run_dir or args.lab / "runs" / run_id
    if runner_status or data["result"]["status"] != "passed":
        audit = audit_run(argparse.Namespace(report=report, run_dir=run_dir, baseline=args.baseline))
        save_json(args.stage / "quality.json", audit)
        raise SystemExit("Lab did not pass. Inspect quality.json and the raw run.")
    if previous and previous.get("baselineRunId") and not args.baseline:
        args.baseline = args.lab / "runs" / previous["baselineRunId"]
    if previous and previous.get("confirmationRunId") and not args.confirmation:
        args.confirmation = args.lab / "runs" / previous["confirmationRunId"]
    receipt, audit = checked_summary(candidate, suite, report, args.lab, run_dir, plan, args.baseline, args.confirmation)
    save_json(args.stage / "quality.json", audit)
    if previous and previous.get("performance") == "investigate" and args.confirmation:
        initial = dict(receipt, performance="investigate")
        initial.pop("confirmationRunId", None)
        if initial == previous:
            accepted.replace(prior_assessment)
            previous = None
    check(receipt, candidate, plan)
    if receipt["performance"] == "investigate":
        print("Review severeSlowdowns in quality.json. Supply --confirmation with the targeted run directory.")
    if previous is not None and previous != receipt:
        raise SystemExit("Rechecked receipt differs from the accepted result")
    if not saved.exists():
        save_json(saved, data)
    if previous is None:
        save_json(accepted, receipt)
    print(f'Accepted {run_id} for build {receipt["buildId"]}: {receipt["passed"]} passed, performance {receipt["performance"]}')


def save_json(path, data):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as stream:
        json.dump(data, stream, separators=(",", ":"))
        stream.write("\n")
    os.replace(stream.name, path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    qualification = commands.add_parser("qualify", help="Check a release candidate once or reuse its existing report")
    qualification.add_argument("--stage", type=Path, required=True, help="Directory containing release/ and verify.json")
    qualification.add_argument("--lab", type=Path, required=True, help="Independent Lab checkout")
    selection = commands.add_parser("plan", help="Print the release selection from the last published tag")
    selection.add_argument("--full", action="store_true", help="Explicitly request the entire simulator matrix")
    qualification.add_argument("--baseline", type=Path, help="Prior raw Lab run for per-case timing comparison")
    qualification.add_argument("--confirmation", type=Path, help="Independent targeted run for flagged timings")
    qualification.add_argument("--runtime", type=Path, help="Installed candidate runtime")
    qualification.add_argument("--vilox", type=Path, help="CLI launcher for the isolated Engine")
    qualification.add_argument("--workspace", help="Lab workspace ID")
    qualification.add_argument("--device", action="append", help="One prepared device ID per required role")
    qualification.add_argument("--no-build", action="store_true", help="Use already verified Lab fixture builds")
    qualification.add_argument("--report", type=Path, help="Check this existing report offline, without starting Lab")
    qualification.add_argument("--run-dir", type=Path, help="Archived raw run directory for an existing report")
    inventory = commands.add_parser("collect")
    inventory.add_argument("--runtime", type=Path, required=True)
    inventory.add_argument("--lab", type=Path, required=True, help="Independent Lab checkout")
    audit = commands.add_parser("audit")
    audit.add_argument("--report", type=Path, required=True, help="Lab run JSON output")
    audit.add_argument("--run-dir", type=Path, required=True, help="raw run directory")
    audit.add_argument("--baseline", type=Path, help="optional raw baseline run directory")
    summary = commands.add_parser("summary")
    summary.add_argument("--report", type=Path, required=True, help="Vilox Lab run report")
    summary.add_argument("--lab", type=Path, required=True, help="Independent Lab checkout")
    summary.add_argument("--run-dir", type=Path, required=True, help="Raw run with frozen inputs")
    summary.add_argument("--suite", type=Path, required=True, help="Collected acceptance inventory")
    for command in (summary, commands.add_parser("check")):
        command.add_argument("--verify", type=Path, required=True, help="release.py verify output")
        command.add_argument("--plan", type=Path, required=True, help="lab-plan.json from the candidate artifact")
    args = parser.parse_args()
    if args.command == "plan":
        plan = build_plan(args.full)
        validate_plan(plan)
        print(json.dumps(plan, indent=2))
        return
    if args.command == "qualify":
        with (args.stage / "verify.json").open() as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise SystemExit("Qualification is already running in this stage")
            qualify(args)
        return
    if args.command == "collect":
        print(json.dumps(collect(args.runtime, args.lab), indent=2))
        return
    if args.command == "audit":
        print(json.dumps(audit_run(args), indent=2, sort_keys=True))
        return
    candidate = audit_json(args.verify)
    plan = audit_json(args.plan)
    validate_plan(plan)
    if args.command == "check":
        if not os.environ.get("VILOX_ACCEPTANCE"):
            parser.error("Supply the device acceptance summary for this candidate")
        receipt = json.loads(os.environ["VILOX_ACCEPTANCE"])
        if os.environ.get("GITHUB_SHA") and os.environ["GITHUB_SHA"] != plan["source"]:
            raise SystemExit("Release plan and candidate source differ")
    else:
        receipt, _ = checked_summary(candidate, audit_json(args.suite), args.report, args.lab, args.run_dir, plan)
    check(receipt, candidate, plan)
    if args.command == "summary":
        print(json.dumps(receipt, separators=(",", ":")))
        return
    if receipt.get("performance") == "investigate":
        print("Inspect the flagged case timings in the local quality report.")
    print(f'Lab {plan["mode"]} · {receipt.get("runId", "host checks")} · {receipt["passed"]} passed · '
          f'build {candidate["buildId"]} · SHA-256 {candidate["sha256"]}')


if __name__ == "__main__":
    main()
