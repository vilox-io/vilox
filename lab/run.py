#!/usr/bin/env python3
"""Run Lab cases against a backend owned by the test invocation.

Builds the fixture App each target device runs from the current sources
before starting the run, so a run never executes a stale build. Pass
--no-build to reuse the artifacts already on disk."""
import argparse
import json
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
from urllib.parse import urlsplit


ARTIFACTS = {
    "android": "app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk",
    "harmony": "app/harmony/entry/build/default/outputs/default/entry-default-unsigned.hap",
    "ios": ".checks/ios/Build/Products/Debug-iphonesimulator/ViloxLab.app",
}


def configure_network(cli, ready, environment):
    host = urlsplit(ready["deviceOrigin"]).hostname
    control_host = urlsplit(ready["controlOrigin"]).hostname
    environment.update(hostsOverrides={**(environment.get("hostsOverrides") or {}), host: control_host},
                       upstreamCAs=[ready["upstreamCA"]])
    subprocess.run([*cli, "workspace", "update", "--environment", json.dumps(environment)], check=True,
                   stdout=subprocess.DEVNULL)
    subprocess.run([*cli, "env", "hosts", "--hosts", json.dumps([host])], check=True, stdout=subprocess.DEVNULL)


def build_fixture(label, command, cwd):
    print(f"Building {label}", file=sys.stderr)
    try:
        completed = subprocess.run(command, cwd=cwd)
    except OSError as error:
        raise RuntimeError(f"{label} build could not start: {error}") from error
    if completed.returncode:
        raise RuntimeError(f"{label} build failed with exit status {completed.returncode}")


def resolve_targets(cli, device_ids):
    listing = json.loads(subprocess.check_output([*cli, "device", "list"], text=True))
    devices = {device["deviceId"]: device for device in listing["devices"]}
    missing = [device_id for device_id in device_ids if device_id not in devices]
    if missing:
        raise RuntimeError(f"unknown device IDs: {', '.join(missing)}")
    return [devices[device_id] for device_id in device_ids]


def build_fixtures(args, root, targets):
    # freshness aligns the installed App with the artifact declared in
    # vilox.config.ts without asking which side is newer, so an artifact left
    # over from an earlier build would replace a device's newer App with stale
    # code. Build every platform this run touches; --no-build is the opt-out
    # for callers that just verified the artifacts themselves.
    kinds = {(target["platform"], target["kind"]) for target in targets}
    built = set()
    if any(platform == "android" for platform, _ in kinds):
        build_fixture("Android fixture",
                      ["gradle", "-p", "app/android", ":app:assembleWebviewAcceptance", "--no-daemon"],
                      root)
        built.add("android")
    if any(platform == "harmony" for platform, _ in kinds):
        command = [sys.executable, "app/harmony/build.py"]
        if args.harmony_sdk:
            command += ["--sdk", str(args.harmony_sdk)]
        build_fixture("Harmony fixture", command, root)
        built.add("harmony")
    if ("ios", "simulator") in kinds:
        build_fixture("iOS simulator fixture",
                      ["xcodegen", "generate", "--spec", "app/ios/project.yml"], root)
        build_fixture("iOS simulator fixture",
                      ["xcodebuild", "-project", "app/ios/ViloxLab.xcodeproj", "-scheme", "ViloxLab",
                       "-sdk", "iphonesimulator", "-destination", "generic/platform=iOS Simulator",
                       "-derivedDataPath", ".checks/ios", "CODE_SIGN_IDENTITY=-", "DEVELOPMENT_TEAM=",
                       "build"], root)
        built.add("ios")
    if ("ios", "physical") in kinds:
        print("Skipping the iOS physical fixture build: there is no physical IPA build chain; "
              "the App already installed on the device is used as-is", file=sys.stderr)
    for platform in built:
        if not (root / ARTIFACTS[platform]).exists():
            raise RuntimeError(f"{platform} fixture build did not produce {ARTIFACTS[platform]}")


def run(args, output):
    root = Path(__file__).resolve().parent
    workspaces = json.loads(subprocess.check_output([args.vilox, "workspace", "list"], text=True))
    workspace = next((item for item in workspaces if item["workspaceId"] == args.workspace), None)
    if workspace is None or Path(workspace["root"]).resolve() != root:
        raise RuntimeError(f"--workspace must refer to the workspace rooted at {root}")
    environment = workspace.get("networkEnvironment") or {}
    if not args.no_build:
        build_fixtures(args, root, resolve_targets([args.vilox], args.devices))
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
            response = json.loads(completed.stdout)
            run = response.get("run") or {}
            result = response.get("result") or {}
            status = result.get("status")
            matrix = response.get("matrix") or []
            cleanup_errors = result.get("cleanupErrors") or run.get("cleanupErrors") or []
            incomplete = result.get("evidenceIncomplete") or run.get("evidenceIncomplete")
            accepted = (
                status == "passed"
                and run.get("status") == status
                and bool(matrix)
                and all(
                    cell["status"] == "passed"
                    and cell["passedAttempts"] == run["repeat"]
                    and not cell.get("evidenceIncomplete")
                    for cell in matrix
                )
                and not incomplete
                and not cleanup_errors
            )
            if not accepted:
                print(json.dumps({"accepted": False, "status": status,
                                  "evidenceIncomplete": bool(incomplete), "cleanupErrors": cleanup_errors}), file=sys.stderr)
                return 1
            return 0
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
    parser.add_argument("--no-build", action="store_true",
                        help="Skip building the fixture Apps; use only when the declared artifacts are current")
    parser.add_argument("--harmony-sdk", type=Path,
                        help="HarmonyOS SDK root for the Harmony fixture build "
                             "(default: build.py's environment and local SDK discovery)")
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
