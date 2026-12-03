#!/usr/bin/env python3
"""Report operation-step duration by platform for one run directory."""
import json
import math
from collections import defaultdict
from pathlib import Path
import sys


def device_platforms(run):
    app_platform = (run.get("app") or {}).get("platform")
    devices = run.get("devices") or []
    if isinstance(devices, dict):
        devices = [{"deviceId": key, **value} for key, value in devices.items() if isinstance(value, dict)]
    result = {}
    for device in devices:
        if isinstance(device, str):
            result[device] = app_platform
        elif isinstance(device, dict) and isinstance(device.get("deviceId"), str):
            result[device["deviceId"]] = device.get("platform", app_platform)
    return result


def is_operation(action):
    return not action.startswith(("check.", "agent.", "artifact.", "fixture.", "net.", "debug.")) and action not in {
        "wait", "observe", "resolve", "backend", "native.read", "web.targets", "web.bind", "web.inspect",
    }


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: speed.py runs/<runId>")
    run_dir = Path(sys.argv[1]).resolve()
    run = json.loads((run_dir / "run.json").read_text())
    platforms = device_platforms(run)
    durations = defaultdict(list)
    for steps_path in run_dir.glob("*/*/steps.jsonl"):
        platform = platforms.get(steps_path.parent.name) or "unknown"
        for line in steps_path.read_text().splitlines():
            step = json.loads(line)
            if is_operation(step.get("action", "")):
                durations[platform].append(step["durationMs"])
    result = {}
    for platform, values in sorted(durations.items()):
        ordered = sorted(values)
        result[platform] = {
            "steps": len(values),
            "averageDurationMs": round(sum(values) / len(values), 1),
            "p90DurationMs": ordered[math.ceil(len(ordered) * 0.9) - 1],
        }
    print(json.dumps({"runId": run.get("runId", run_dir.name), "platforms": result}, indent=2))


if __name__ == "__main__":
    main()
