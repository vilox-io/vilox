#!/usr/bin/env python3
"""Run Lab cases against a backend owned by the test invocation."""
import argparse
import json
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
from urllib.parse import urlsplit


def configure_network(cli, ready, environment):
    host = urlsplit(ready["deviceOrigin"]).hostname
    control_host = urlsplit(ready["controlOrigin"]).hostname
    environment.update(hostsOverrides={**(environment.get("hostsOverrides") or {}), host: control_host},
                       upstreamCAs=[ready["upstreamCA"]])
    subprocess.run([*cli, "workspace", "update", "--environment", json.dumps(environment)], check=True,
                   stdout=subprocess.DEVNULL)
    subprocess.run([*cli, "env", "hosts", "--hosts", json.dumps([host])], check=True, stdout=subprocess.DEVNULL)


def run(args, output):
    root = Path(__file__).resolve().parent
    workspaces = json.loads(subprocess.check_output([args.vilox, "workspace", "list"], text=True))
    workspace = next((item for item in workspaces if item["workspaceId"] == args.workspace), None)
    if workspace is None or Path(workspace["root"]).resolve() != root:
        raise RuntimeError(f"--workspace must refer to the workspace rooted at {root}")
    environment = workspace.get("networkEnvironment") or {}
    state = args.state.resolve()
    state.mkdir(mode=0o700, parents=True, exist_ok=True)
    executable = state / "lab-server"
    subprocess.run(["go", "-C", str(root / "server"), "build", "-o", str(executable), "."], check=True)
    cli = [args.vilox, "--workspace", args.workspace]
    command = [*cli, "run", "start", "--wait",
               "--cases", json.dumps(args.cases), "--device-ids", json.dumps(args.devices)]
    if args.scene:
        command += ["--scene", args.scene]

    with subprocess.Popen([executable, "--fixture-tls-directory", state / "tls"],
                          stdout=subprocess.PIPE, text=True) as backend:
        try:
            if not select.select([backend.stdout], [], [], 15)[0]:
                raise RuntimeError("Lab backend did not report readiness")
            line = backend.stdout.readline()
            if not line:
                raise RuntimeError("Lab backend exited before reporting readiness")
            configure_network(cli, json.loads(line), environment)
            completed = subprocess.run(command, stdout=subprocess.PIPE, text=True)
            if completed.stdout:
                output.write_text(completed.stdout)
                sys.stdout.write(completed.stdout)
            if completed.returncode:
                return completed.returncode
            return 0 if json.loads(completed.stdout)["result"]["status"] == "passed" else 1
        finally:
            if backend.poll() is None:
                backend.terminate()
            backend.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vilox", default=os.environ.get("VILOX_CLI", "vilox"))
    parser.add_argument("--workspace", default=os.environ.get("VILOX_WORKSPACE"),
                        help="Workspace rooted at this repository (default: $VILOX_WORKSPACE)")
    parser.add_argument("--device", dest="devices", action="append", required=True,
                        help="Device ID; repeat for each device")
    parser.add_argument("--case", dest="cases", action="append", required=True,
                        help="Case path relative to the workspace root; repeat for each file")
    parser.add_argument("--scene", help="Mock scene name")
    parser.add_argument("--state", type=Path, default=Path.home() / ".vilox" / "lab",
                        help="Persistent local backend directory (default: ~/.vilox/lab)")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if not args.workspace:
        parser.error("--workspace is required when VILOX_WORKSPACE is unset")
    output = args.output.resolve()
    if output.exists():
        parser.error("--output must not exist")
    try:
        return run(args, output)
    except KeyboardInterrupt:
        return 130
    except (OSError, subprocess.CalledProcessError, RuntimeError, ValueError) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    raise SystemExit(main())
