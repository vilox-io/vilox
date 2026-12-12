#!/usr/bin/env python3
"""Package the offline Lab workspace for Android, iOS and HarmonyOS simulators."""

import argparse
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import tempfile
import zipfile

from run import ARTIFACTS, build_fixtures


LAB = Path(__file__).resolve().parent
APP_ID = "dev.vilox.lab"
CASE = "cases/first-run.vilox.ts"


def verify_android(apk):
    sdk = Path(os.environ.get("ANDROID_HOME", Path.home() / "Android/sdk"))
    tools = sdk / "build-tools/36.0.0"
    badging = subprocess.check_output([tools / "aapt2", "dump", "badging", apk], text=True)
    package = re.search(r"^package: name='([^']+)' versionCode='([1-9][0-9]*)'", badging, re.MULTILINE)
    if not package or package[1] != APP_ID or "application-debuggable" not in badging.splitlines():
        raise ValueError("Expected the debuggable Lab webviewAcceptance APK with a positive versionCode")
    subprocess.run([tools / "apksigner", "verify", apk], check=True)


def verify_harmony(hap):
    if b"<hap sign block>" in hap.read_bytes():
        raise ValueError("Expected an unsigned Lab simulator HAP")
    with zipfile.ZipFile(hap) as archive:
        manifest = json.loads(archive.read("module.json"))
        package = json.loads(archive.read("pack.info"))["summary"]["app"]
        corrupt = archive.testzip()
        if corrupt:
            raise ValueError(f"Corrupt HAP entry {corrupt}")
    app = manifest["app"]
    module = manifest["module"]
    if (app["bundleName"] != APP_ID or package["bundleName"] != APP_ID
            or app["versionCode"] < 1 or app["versionCode"] != package["version"]["code"]
            or module["name"] != "entry" or module["mainElement"] != "EntryAbility"):
        raise ValueError("Invalid Lab HAP identity, versionCode or entry ability")


def verify_ios(bundle):
    info = plistlib.loads((bundle / "Info.plist").read_bytes())
    if (info["CFBundleIdentifier"] != APP_ID or not info["CFBundleVersion"]
            or info["CFBundleSupportedPlatforms"] != ["iPhoneSimulator"]
            or (bundle / "embedded.mobileprovision").exists()):
        raise ValueError("Expected a versioned Lab simulator app without a provisioning profile")
    executable = bundle / info["CFBundleExecutable"]
    if not executable.is_file() or not os.access(executable, os.X_OK):
        raise ValueError(f"Missing or non-executable iOS app binary {executable}")
    subprocess.run(["codesign", "--verify", "--deep", "--strict", bundle], check=True)
    signature = subprocess.check_output(["codesign", "-dv", bundle], stderr=subprocess.STDOUT, text=True)
    if "Signature=adhoc" not in signature.splitlines():
        raise ValueError("Expected ad hoc signing for the Lab simulator app")


def package(workspace):
    apps = workspace / "apps"
    apps.mkdir(parents=True)
    artifacts = {platform: LAB / path for platform, path in ARTIFACTS.items()}
    apk = shutil.copy2(artifacts["android"], apps)
    verify_android(apk)
    hap = shutil.copy2(artifacts["harmony"], apps)
    verify_harmony(Path(hap))
    bundle = artifacts["ios"]
    verify_ios(shutil.copytree(bundle, apps / bundle.name))

    (workspace / "cases").mkdir()
    shutil.copyfile(LAB / "example/first-run.ts", workspace / CASE)
    shutil.copyfile(LAB / "example/vilox.config.ts", workspace / "vilox.config.ts")
    manifest = {"name": "Lab", "case": CASE, "apps": {platform: APP_ID for platform in artifacts}}
    (workspace / "example.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True, help="New or empty workspace directory")
    parser.add_argument("--skip-build", action="store_true", help="Reuse existing local simulator builds")
    parser.set_defaults(harmony_sdk=None)
    args = parser.parse_args()
    output = args.output.resolve()
    if output.exists() and (not output.is_dir() or any(output.iterdir())):
        parser.error("--output must be a new or empty directory")
    if not args.skip_build:
        targets = [{"platform": platform, "kind": "simulator"} for platform in ARTIFACTS]
        build_fixtures(args, LAB, targets)
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as staging:
        workspace = Path(staging) / "Lab"
        package(workspace)
        workspace.rename(output)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, subprocess.CalledProcessError, zipfile.BadZipFile) as error:
        raise SystemExit(str(error)) from error
