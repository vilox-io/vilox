#!/usr/bin/env python3
"""Run Lab cases through the Vilox CLI."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys


def command(args):
    executable = args.vilox or os.environ.get("VILOX_CLI") or "vilox"
    argv = [executable]
    if args.workspace:
        argv += ["--workspace", args.workspace]
    argv += ["run", "start"]
    cases = [Path(name).as_posix() for name in args.cases]
    argv += ["--cases", json.dumps(cases, separators=(",", ":"))]
    argv += ["--device-ids", json.dumps(args.devices, separators=(",", ":"))]
    if args.scene:
        argv += ["--scene", args.scene]
    argv += ["--wait"]
    return argv


def configure_network(args):
    executable = args.vilox or os.environ.get("VILOX_CLI") or "vilox"

    def run(extra):
        argv = [executable]
        if args.workspace:
            argv += ["--workspace", args.workspace]
        argv += extra
        completed = subprocess.run(argv, text=True, capture_output=True)
        if completed.stderr:
            sys.stderr.write(completed.stderr)
        if completed.returncode != 0:
            if completed.stdout:
                sys.stderr.write(completed.stdout)
            return False
        return True

    if args.upstream_ca:
        paths = [str(Path(path).resolve()) for path in args.upstream_ca]
        if not run(["env", "set", "--upstream-cas", json.dumps(paths, separators=(",", ":"))]):
            return False
    # The iOS simulator shares the Mac-wide proxy entry. Declare only the Lab
    # backend's exact host:port: loopback also carries this Mac's model and
    # control services, and those must never be captured as device traffic.
    if not run(["env", "hosts", "--hosts", json.dumps(["127.0.0.1:9443", "localhost:9443"], separators=(",", ":"))]):
        return False
    return True


def parse_output(text):
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        for line in reversed(text.splitlines()):
            line = line.strip()
            if not line:
                continue
            try:
                return json.loads(line)
            except json.JSONDecodeError:
                continue
    raise ValueError("Vilox CLI did not return JSON")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vilox", help="Vilox executable (default: $VILOX_CLI or vilox)")
    parser.add_argument("--workspace", help="Workspace ID; omit to use the CLI default")
    parser.add_argument("--device", dest="devices", action="append", required=True,
                        help="Device ID; repeat for each device")
    parser.add_argument("--case", dest="cases", action="append", required=True,
                        help="Case path relative to the workspace root, including tests/; repeat for each file")
    parser.add_argument("--scene", help="Mock scene name")
    parser.add_argument("--upstream-ca", action="append", default=[],
                        help="PEM CA path for upstream TLS; repeat as needed")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    output = args.output.resolve()
    if output.exists():
        parser.error("--output must not exist")
    if not configure_network(args):
        return 1
    try:
        completed = subprocess.run(
            command(args),
            text=True,
            capture_output=True,
        )
    except OSError as error:
        print(error, file=sys.stderr)
        return 1
    if completed.stderr:
        sys.stderr.write(completed.stderr)
    if not completed.stdout.strip():
        print("Vilox CLI returned no JSON", file=sys.stderr)
        return 1
    try:
        result = parse_output(completed.stdout)
    except ValueError as error:
        print(error, file=sys.stderr)
        return 1
    sys.stdout.write(completed.stdout)
    output.write_text(json.dumps(result, indent=2) + "\n")
    return completed.returncode


if __name__ == "__main__":
    raise SystemExit(main())
