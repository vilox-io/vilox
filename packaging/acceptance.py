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
import subprocess
import sys
import tempfile


# 0.2.1, 20261214-083123-8647d4. Removing the six model reviews from
# the measured cells leaves all six reference P95 values unchanged.
BASELINE_MS = {
    "android/simulator": 13089, "android/physical": 21224,
    "ios/simulator": 33783, "ios/physical": 45840,
    "harmony/simulator": 40219, "harmony/physical": 60970,
}
ROLES = set(BASELINE_MS)
# The reviewed six-device baseline is independent of any Lab release tag.
BASELINE_CASE_COUNT = 65
BASELINE_CASE_DIGEST = "83408539ac8ea8b35ed13f810c82e3760972548356aaaf860bc79953aba36594"
AUDIT_THRESHOLDS = {"attemptMs": 30000, "automationActionMs": 5000}

# Named, version-bound acceptance scopes. Each scope narrows the device matrix
# for exactly one candidate version. The default (no scope) remains the strict
# six-device matrix: one simulator and one physical device per platform.
ACCEPTANCE_SCOPES = {
    f"simulators-v{version}": {
        "version": version,
        "roles": {"android/simulator", "ios/simulator", "harmony/simulator"},
    }
    for version in ("0.4.0", "0.4.1", "0.4.2", "0.5.0", "0.5.1", "0.6.0", "0.6.1", "0.6.2", "0.6.3", "0.6.4", "0.6.5", "0.6.6", "0.6.7", "0.6.8")
}


def acceptance_scope(name, version):
    """Resolve the declared scope against the candidate version. Scopes are the only
    way to narrow the device matrix, and each is valid for exactly one version."""
    if name is None:
        return None, ROLES
    scope = ACCEPTANCE_SCOPES.get(name)
    if scope is None:
        raise SystemExit(f"Unknown Lab acceptance scope: {name}")
    if version != scope["version"]:
        raise SystemExit(f"Lab acceptance scope {name} is limited to version {scope['version']}, not {version}")
    return name, scope["roles"]


def inventory_digest(cases):
    return hashlib.sha256(json.dumps(sorted(cases), separators=(",", ":")).encode()).hexdigest()


def collect(runtime, lab, scope_name=None):
    """Freeze the Lab selection with the same Worker that ships in the candidate."""
    lab = lab.resolve()
    manifest = json.loads((runtime / "manifest.json").read_text())
    scope, _ = acceptance_scope(scope_name, manifest.get("version"))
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
                 "cases": sorted(f'{test["file"]}#{test["testId"]}' for test in tests),
                 "scope": scope}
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
    if identities != sorted(suite["cases"]):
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


def summarize(report, candidate, cases, scope_name=None):
    run = report["run"]
    result = report["result"]
    snapshot = run["snapshot"]
    scope, roles = acceptance_scope(scope_name, candidate["version"])
    if any(record["status"] != "passed" or record.get("cleanupErrors") or record.get("evidenceIncomplete")
           for record in (run, result)):
        raise SystemExit("Lab requires a passing run with complete evidence and successful cleanup")
    if run["runId"] != result["runId"] or run["kind"] != "run" or run.get("rerunOf"):
        raise SystemExit("Use one complete Lab run for acceptance")
    devices = {d["deviceId"]: f'{d["platform"]}/{d["kind"]}' for d in snapshot["devices"]}
    if set(devices.values()) != roles or len(devices) != len(roles) or set(run["devices"]) != devices.keys():
        if scope is None:
            raise SystemExit("Run Lab on one simulator and one physical device per platform")
        raise SystemExit(f"Run Lab on exactly the devices of acceptance scope {scope}: {', '.join(sorted(roles))}")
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
        role = devices[device]
        automation[role].append(net)
        reviews[role].extend(samples)
        start = datetime.fromisoformat(cell["startedAt"])
        end = datetime.fromisoformat(cell["finishedAt"])
        if end < start:
            raise SystemExit("Lab attempt finished before it started")
        starts[device] = min(starts.get(device, start), start)
        ends[device] = max(ends.get(device, end), end)
    if max(starts.values()) >= min(ends.values()):
        raise SystemExit("Device execution windows must overlap")
    return {"runId": run["runId"], "buildId": snapshot["runtime"]["buildId"], "scope": scope,
            "sha256": candidate["sha256"], "roles": sorted(devices.values()),
            "cases": len(cases), "passed": len(matrix), "repeat": repeat,
            "automation": {role: distribution(automation[role]) for role in sorted(roles)},
            "ai": {role: distribution(reviews[role]) for role in sorted(roles)}}


def check(receipt, candidate):
    if not re.fullmatch(r"[a-f0-9]{40}", receipt.get("labRevision", "")):
        raise SystemExit("Missing Lab checkout revision")
    scope, roles = acceptance_scope(receipt.get("scope"), candidate["version"])
    if receipt.get("inventorySha256") != BASELINE_CASE_DIGEST:
        raise SystemExit("Acceptance inventory differs from the reviewed baseline")
    if receipt["buildId"] != candidate["buildId"] or receipt["sha256"] != candidate["sha256"]:
        raise SystemExit("Lab acceptance belongs to a different build or archive")
    if not re.fullmatch(r"[0-9]{8}-[0-9]{6}-[a-f0-9]{6}", receipt["runId"]):
        raise SystemExit("A Lab run ID is required")
    if receipt["roles"] != sorted(roles) or receipt["cases"] != BASELINE_CASE_COUNT or receipt["passed"] != len(roles) * BASELINE_CASE_COUNT:
        if scope is None:
            raise SystemExit("Expected the complete six-device Lab matrix")
        raise SystemExit(f"Expected the complete Lab matrix of acceptance scope {scope}")
    repeat = receipt.get("repeat", 0)
    if not isinstance(repeat, int) or repeat < 1:
        raise SystemExit("Missing Lab repeat count")
    for role in sorted(roles):
        baseline = BASELINE_MS[role]
        stats = receipt.get("automation", {}).get(role, {})
        ai = receipt.get("ai", {}).get(role, {})
        if stats.get("count") != BASELINE_CASE_COUNT * repeat or ai.get("count", 0) < repeat:
            raise SystemExit(f"{role}: incomplete automation or AI measurements")
        for group in (stats, ai):
            if not 0 <= group["p50Ms"] <= group["p95Ms"] <= group["maxMs"]:
                raise SystemExit(f"{role}: invalid latency distribution")
        limit = baseline * 11 // 10
        if stats["p95Ms"] > limit:
            raise SystemExit(f"{role}: automation P95 {stats['p95Ms']} ms exceeds {limit} ms")


def checked_summary(candidate, suite, report, lab, run_dir):
    cases = suite["cases"]
    if suite["buildId"] != candidate["buildId"] or not cases or len(cases) != len(set(cases)):
        raise SystemExit("Expected a unique Lab case list from this candidate")
    receipt = summarize(report, candidate, cases, suite.get("scope"))
    verify_lab_inputs(lab, run_dir, suite, receipt["runId"])
    receipt["inventorySha256"] = inventory_digest(cases)
    receipt["labRevision"] = suite["labRevision"]
    check(receipt, candidate)
    return receipt


def run_candidate(args, candidate, inventory, report):
    """Check the actual running installation before asking Lab to execute once."""
    if not (args.runtime and args.workspace and args.device and args.vilox):
        raise SystemExit("Missing report. To start Lab supply --runtime, --vilox, --workspace and --device")
    scope, roles = acceptance_scope(args.scope, candidate["version"])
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

    suite = collect(runtime, args.lab, scope)
    if len(suite["cases"]) != BASELINE_CASE_COUNT or inventory_digest(suite["cases"]) != BASELINE_CASE_DIGEST:
        raise SystemExit("Lab selection differs from the reviewed inventory")
    files = sorted({case.rsplit("#", 1)[0] for case in suite["cases"]})
    command = [sys.executable, "run.py", "--vilox", cli, "--workspace", args.workspace,
               "--state", args.stage / "lab-backend", "--output", report]
    for device in args.device:
        command.extend(["--device", device])
    for file in files:
        command.extend(["--case", file])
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
    """Produce the promotion receipt from one report, including offline rechecks."""
    args.stage = args.stage.resolve()
    candidate = audit_json(args.stage / "verify.json")
    verified = subprocess.check_output([sys.executable, Path(__file__).with_name("release.py"),
                                        "verify", "--assets", args.stage / "release"])
    if json.loads(verified) != candidate:
        raise SystemExit("Release assets differ from the pinned verification")
    inventory = args.stage / "lab-cases.json"
    saved = args.stage / "lab-report.json"
    accepted = args.stage / "acceptance.json"
    report = args.report or saved
    runner_status = 0
    if args.report is None and not report.exists():
        if args.run_dir or inventory.exists() or accepted.exists() or (args.stage / "lab.log").exists():
            raise SystemExit("Check the earlier run and supply its existing report with --report")
        if args.scope == "simulators-v0.4.1":
            raise SystemExit("The v0.4.1 preflight scope cannot be promoted")
        runner_status = run_candidate(args, candidate, inventory, report)

    suite = audit_json(inventory)
    if suite.get("scope") == "simulators-v0.4.1":
        raise SystemExit("The v0.4.1 preflight scope cannot be promoted")
    if args.scope and args.scope != suite.get("scope"):
        raise SystemExit("Requested scope differs from the recorded inventory")
    data = audit_json(report)
    run_id = (data.get("run") or {}).get("runId")
    if not isinstance(run_id, str) or not re.fullmatch(r"[0-9]{8}-[0-9]{6}-[a-f0-9]{6}", run_id):
        raise SystemExit("Invalid Lab run ID")
    if args.report and saved.exists() and data != audit_json(saved):
        raise SystemExit("This stage already contains a different Lab report")
    previous = audit_json(accepted) if accepted.exists() else None
    if previous is not None and previous.get("runId") != run_id:
        raise SystemExit("This stage already accepted a different Lab run")
    run_dir = args.run_dir or args.lab / "runs" / run_id
    audit = audit_run(argparse.Namespace(report=report, run_dir=run_dir, baseline=None))
    (args.stage / "quality.json").write_text(json.dumps(audit, indent=2) + "\n")
    if runner_status:
        raise SystemExit(f"Lab exited with status {runner_status}. Inspect {args.stage / 'quality.json'}")
    receipt = checked_summary(candidate, suite, data, args.lab, run_dir)
    if previous is not None and previous != receipt:
        raise SystemExit("Rechecked receipt differs from the accepted result")
    if not saved.exists():
        save_json(saved, data)
    if previous is None:
        save_json(accepted, receipt)
    print(f'Accepted {run_id} for build {receipt["buildId"]}: {receipt["passed"]} passed')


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
    qualification.add_argument("--scope", choices=sorted(ACCEPTANCE_SCOPES))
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
    inventory.add_argument("--scope", choices=sorted(ACCEPTANCE_SCOPES),
                           help="Named, version-bound acceptance scope; omitted keeps the six-device matrix")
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
    args = parser.parse_args()
    if args.command == "qualify":
        with (args.stage / "verify.json").open() as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise SystemExit("Qualification is already running in this stage")
            qualify(args)
        return
    if args.command == "collect":
        print(json.dumps(collect(args.runtime, args.lab, args.scope), indent=2))
        return
    if args.command == "audit":
        print(json.dumps(audit_run(args), indent=2, sort_keys=True))
        return
    candidate = json.loads(args.verify.read_text())
    if args.command == "check":
        if not os.environ.get("VILOX_ACCEPTANCE"):
            parser.error("Supply the device acceptance summary for this candidate")
        receipt = json.loads(os.environ["VILOX_ACCEPTANCE"])
        if receipt.get("scope") == "simulators-v0.4.1":
            raise SystemExit("The v0.4.1 simulator summary is for preflight only. Supply the full Lab run for promotion.")
    else:
        receipt = checked_summary(candidate, audit_json(args.suite), audit_json(args.report), args.lab, args.run_dir)
        print(json.dumps(receipt, separators=(",", ":")))
        return
    check(receipt, candidate)
    print(f'Lab `{receipt["labRevision"]}` · run `{receipt["runId"]}` · {receipt["passed"]} passed · build `{candidate["buildId"]}` · SHA-256 `{candidate["sha256"]}`')


if __name__ == "__main__":
    main()
