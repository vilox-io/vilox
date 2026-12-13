"""Produce and check the public summary of a release candidate's Lab run."""
import argparse
from datetime import datetime
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


ROLES = {f"{platform}/{kind}" for platform in ("android", "harmony", "ios")
         for kind in ("physical", "simulator")}
LAB = Path(__file__).resolve().parents[1] / "lab"


def collect(runtime):
    """Freeze the Lab selection with the same Worker that ships in the candidate."""
    files = sorted(str(path.relative_to(LAB)) for path in (LAB / "tests").rglob("*.vilox.ts"))
    with tempfile.TemporaryDirectory() as directory:
        request = Path(directory) / "input.json"
        request.write_text(json.dumps({"root": str(LAB), "entryPoints": files}))
        output = subprocess.check_output([
            runtime / "node/bin/node", runtime / "worker/dist/runner.js",
            "collect", request, Path(directory) / "snapshot.json",
        ])
    tests = json.loads(output)["manifest"]
    return {"buildId": json.loads((runtime / "manifest.json").read_text())["buildId"],
            "cases": sorted(f'{test["file"]}#{test["testId"]}' for test in tests)}


def summarize(report, candidate, cases):
    run = report["run"]
    result = report["result"]
    snapshot = run["snapshot"]
    if any(record["status"] != "passed" or record.get("cleanupErrors") or record.get("evidenceIncomplete")
           for record in (run, result)):
        raise SystemExit("Lab requires a passing run with complete evidence and successful cleanup")
    if run["runId"] != result["runId"] or run["kind"] != "run" or run.get("rerunOf"):
        raise SystemExit("Use one complete Lab run for acceptance")
    devices = {d["deviceId"]: f'{d["platform"]}/{d["kind"]}' for d in snapshot["devices"]}
    if set(devices.values()) != ROLES or len(devices) != len(ROLES) or set(run["devices"]) != devices.keys():
        raise SystemExit("Run Lab on one simulator and one physical device per platform")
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
    for cell in attempts:
        attempt = key(cell), cell["attempt"]
        if attempt not in remaining:
            raise SystemExit("Unexpected or duplicate Lab attempt")
        remaining.remove(attempt)
        device = cell["deviceId"]
        start = datetime.fromisoformat(cell["startedAt"])
        end = datetime.fromisoformat(cell["finishedAt"])
        if end < start:
            raise SystemExit("Lab attempt finished before it started")
        starts[device] = min(starts.get(device, start), start)
        ends[device] = max(ends.get(device, end), end)
    if max(starts.values()) >= min(ends.values()):
        raise SystemExit("Device execution windows must overlap")
    return {"runId": run["runId"], "buildId": snapshot["runtime"]["buildId"],
            "sha256": candidate["sha256"], "roles": sorted(devices.values()),
            "cases": len(cases), "passed": len(matrix)}


def check(receipt, candidate, cases):
    if receipt["buildId"] != candidate["buildId"] or receipt["sha256"] != candidate["sha256"]:
        raise SystemExit("Lab acceptance belongs to a different build or archive")
    if not re.fullmatch(r"[0-9]{8}-[0-9]{6}-[a-f0-9]{6}", receipt["runId"]):
        raise SystemExit("A Lab run ID is required")
    if receipt["roles"] != sorted(ROLES) or receipt["cases"] != len(cases) or receipt["passed"] != len(ROLES) * len(cases):
        raise SystemExit("Expected the complete six-device Lab matrix")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("collect").add_argument("--runtime", type=Path, required=True)
    summary = commands.add_parser("summary")
    summary.add_argument("--report", type=Path, required=True, help="lab/run.py output")
    for command in (summary, commands.add_parser("check")):
        command.add_argument("--verify", type=Path, required=True, help="release.py verify output")
        command.add_argument("--suite", type=Path, required=True, help="candidate Lab inventory")
    args = parser.parse_args()
    if args.command == "collect":
        print(json.dumps(collect(args.runtime), indent=2))
        return
    candidate = json.loads(args.verify.read_text())
    suite = json.loads(args.suite.read_text())
    cases = suite["cases"]
    if suite["buildId"] != candidate["buildId"] or not cases or len(cases) != len(set(cases)):
        raise SystemExit("Expected a unique Lab case list from this candidate")
    if args.command == "check":
        if not os.environ.get("VILOX_ACCEPTANCE"):
            parser.error("Supply the device acceptance summary for this candidate")
        receipt = json.loads(os.environ["VILOX_ACCEPTANCE"])
    else:
        receipt = summarize(json.loads(args.report.read_text()), candidate, cases)
    check(receipt, candidate, cases)
    if args.command == "check":
        print(f'Lab `{receipt["runId"]}` · {receipt["passed"]} passed · build `{candidate["buildId"]}` · SHA-256 `{candidate["sha256"]}`')
    else:
        print(json.dumps(receipt, separators=(",", ":")))


if __name__ == "__main__":
    main()
