#!/usr/bin/env python3
"""Report operation-step duration by platform across attempt directories."""
from collections import defaultdict
import json
import math
from pathlib import Path
import sys


def is_operation(action):
    return not action.startswith(("check.", "agent.", "artifact.", "fixture.", "net.", "debug.")) and action not in {
        "wait", "observe", "resolve", "backend", "native.read", "web.targets", "web.bind", "web.inspect",
    }


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: speed.py runs/<runId>")
    run_dir = Path(sys.argv[1]).resolve()
    run = json.loads((run_dir / "run.json").read_text())
    cells = json.loads((run_dir / "result.json").read_text())["cells"]
    platforms = {device["deviceId"]: device["platform"] for device in run["snapshot"]["devices"]}
    durations = defaultdict(list)
    attempts = 0
    repeated = defaultdict(int)
    for cell in cells:
        attempt = cell["attempt"]
        attempt_dir = run_dir / cell["caseId"] / cell["deviceId"] / "attempts" / f"{attempt:03d}"
        steps_path = attempt_dir / "steps.jsonl"
        if not steps_path.is_file():
            continue
        attempts += 1
        repeated[(cell["caseId"], cell["deviceId"])] += 1
        platform = platforms[cell["deviceId"]]
        for line in steps_path.read_text().splitlines():
            step = json.loads(line)
            if is_operation(step.get("action", "")):
                durations[platform].append(step["durationMs"])
    report = {}
    for platform, values in sorted(durations.items()):
        ordered = sorted(values)
        report[platform] = {
            "steps": len(values),
            "averageDurationMs": round(sum(values) / len(values), 1),
            "p90DurationMs": ordered[math.ceil(len(ordered) * 0.9) - 1],
        }
    print(json.dumps({
        "runId": run.get("runId", run_dir.name),
        "attempts": attempts,
        "repeatedCells": sum(count > 1 for count in repeated.values()),
        "platforms": report,
    }, indent=2))


if __name__ == "__main__":
    main()
