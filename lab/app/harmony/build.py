#!/usr/bin/env python3
"""Build the Lab app with the installed DevEco Studio toolchain."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--deveco", type=Path, default=Path("/Applications/DevEco-Studio.app/Contents"))
    parser.add_argument("--sdk", type=Path, help="HarmonyOS SDK root")
    parser.add_argument("--version-code", type=int, default=int(time.time()) - 1_700_000_000)
    args = parser.parse_args()

    project = Path(__file__).resolve().parent
    deveco = args.deveco.expanduser().resolve()
    node = deveco / "tools/node"
    env = {**os.environ, "NODE_HOME": str(node), "VILOX_LAB_VERSION_CODE": str(args.version_code)}
    env["PATH"] = f"{node / 'bin'}{os.pathsep}{os.environ.get('PATH', '')}"
    if args.sdk is None:
        env.setdefault("DEVECO_SDK_HOME", str(deveco / "sdk"))
    else:
        env["DEVECO_SDK_HOME"] = str(args.sdk.expanduser().resolve())

    subprocess.run([deveco / "tools/ohpm/bin/ohpm", "install", "--all"], cwd=project, env=env, check=True)

    manifest = project / "AppScope/app.json5"
    original = manifest.read_bytes()
    contents = json.loads(original)
    contents["app"]["versionCode"] = args.version_code
    try:
        manifest.write_text(json.dumps(contents, ensure_ascii=False, indent=2) + "\n")
        return subprocess.run(
            [deveco / "tools/hvigor/bin/hvigorw", "--mode", "module", "-p", "product=default",
             "-p", "module=entry@default", "assembleHap", "--no-incremental", "--no-daemon"],
            cwd=project,
            env=env,
        ).returncode
    finally:
        manifest.write_bytes(original)


if __name__ == "__main__":
    raise SystemExit(main())
