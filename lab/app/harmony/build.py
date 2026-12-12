#!/usr/bin/env python3
"""Build the Lab app with the installed DevEco Studio toolchain and a usable HarmonyOS SDK."""

import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time


def sdk_api_dir(path):
    return ((path / "toolchains/hdc").is_file()
            and (path / "native/llvm").is_dir()
            and (path / "ets").is_dir()
            and (path / "js").is_dir())


def sdk_root(candidate):
    candidate = candidate.expanduser().resolve()
    if not candidate.is_dir():
        return None
    if sdk_api_dir(candidate):
        candidate = candidate.parent
        if candidate.name == "default":
            candidate = candidate.parent
    if sdk_api_dir(candidate / "default/openharmony"):
        return candidate
    try:
        versions = sorted((child for child in candidate.iterdir()
                           if child.is_dir() and child.name.replace(".", "").isdigit()),
                          key=lambda child: [int(part) for part in child.name.split(".")], reverse=True)
    except OSError:
        versions = []
    return candidate if any(sdk_api_dir(version) for version in versions) else None


def resolve_sdk(explicit, deveco):
    candidates = []
    if explicit is not None:
        candidates.append(("--sdk", explicit))
    for variable in ("OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME"):
        value = os.environ.get(variable)
        if value:
            candidates.append((variable, Path(value)))
    for label, candidate in candidates:
        root = sdk_root(candidate)
        if root is None:
            raise SystemExit(f"{label} does not contain a usable HarmonyOS SDK: {candidate}")
        return root, label
    for label, candidate in (("DevEco Studio", deveco / "sdk"),
                             ("Huawei SDK directory", Path.home() / "Library/Huawei/Sdk")):
        root = sdk_root(candidate)
        if root is not None:
            return root, label
    raise SystemExit("No usable HarmonyOS SDK found; set OHOS_BASE_SDK_HOME to the SDK root "
                     "(or pass --sdk)")


def stage_macos_toolchains(source, target):
    target.mkdir()
    for tool in source.iterdir():
        if tool.name != "restool":
            (target / tool.name).symlink_to(tool)
    restool = target / "restool"
    shutil.copy(source / "restool", restool)
    subprocess.run(["codesign", "--force", "--sign", "-", "--timestamp=none", restool], check=True)


@contextmanager
def deveco_sdk(sdk, deveco):
    if sdk_api_dir(sdk / "default/openharmony"):
        yield sdk
        return

    official = deveco / "sdk/default"
    descriptor = official / "sdk-pkg.json"
    if not descriptor.is_file() or not (official / "hms").is_dir():
        raise SystemExit(f"DevEco SDK requires sdk-pkg.json and hms under {official}")
    package = json.loads(descriptor.read_text())["data"]
    version = package["platformVersion"]
    api = package["apiVersion"]
    base = sdk / version
    if not sdk_api_dir(base):
        raise SystemExit(f"DevEco requires OpenHarmony {version} (API {api}) under {sdk}")

    with tempfile.TemporaryDirectory(prefix="vilox-lab-sdk-") as directory:
        default = Path(directory) / "default"
        components = default / "openharmony"
        components.mkdir(parents=True)
        (default / "sdk-pkg.json").symlink_to(descriptor)
        (default / "hms").symlink_to(official / "hms")
        for name in ("ets", "js", "native", "previewer", "toolchains"):
            source = base / name if name == "toolchains" else official / "openharmony" / name
            metadata = source / "oh-uni-package.json"
            if not metadata.is_file():
                raise SystemExit(f"Missing OpenHarmony component metadata at {metadata}")
            component = json.loads(metadata.read_text())
            if component.get("platformVersion") != version or component.get("apiVersion") != api:
                raise SystemExit(f"Expected OpenHarmony {version} (API {api}) at {source}, "
                                 f"found {component.get('platformVersion')} (API {component.get('apiVersion')})")
            if name == "toolchains" and sys.platform == "darwin":
                stage_macos_toolchains(source, components / name)
            else:
                (components / name).symlink_to(source)
        print(f"Using DevEco {version} (API {api}) from {official} with {base / 'toolchains'}", file=sys.stderr)
        yield default.parent


def discard_stale_native_cache(project, root):
    root = root.expanduser().resolve()
    cache_root = project / "entry/.cxx"
    for cache in cache_root.glob("**/CMakeCache.txt"):
        lines = cache.read_text(errors="replace").splitlines()
        for line in lines:
            if line.startswith("CMAKE_HOME_DIRECTORY:INTERNAL="):
                source = Path(line.split("=", 1)[1]).expanduser().resolve()
                if source != root and root not in source.parents:
                    print(f"Discarding stale Harmony native cache under {cache_root}", file=sys.stderr)
                    shutil.rmtree(cache_root)
                    return
                break
        build = cache.parent
        if build.parent.name != "dependencies" or build.name not in ("nghttp2", "curl"):
            continue
        if any(line.startswith(("CMAKE_TOOLCHAIN_FILE:", "CMAKE_AR:")) and "/vilox-lab-sdk-" in line
               for line in lines):
            print(f"Discarding temporary SDK configuration under {build}", file=sys.stderr)
            if (build / "CMakeFiles").is_dir():
                shutil.rmtree(build / "CMakeFiles")
            cache.unlink()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--deveco", type=Path, default=Path("/Applications/DevEco-Studio.app/Contents"))
    parser.add_argument("--sdk", type=Path,
                        help="HarmonyOS SDK root or API directory (default: $OHOS_BASE_SDK_HOME, "
                             "$DEVECO_SDK_HOME, then local SDK discovery)")
    parser.add_argument("--version-code", type=int, default=int(time.time()) - 1_700_000_000)
    args = parser.parse_args()

    project = Path(__file__).resolve().parent
    root = project.parents[1]
    deveco = args.deveco.expanduser().resolve()
    node = deveco / "tools/node"
    env = {**os.environ, "NODE_HOME": str(node), "VILOX_LAB_VERSION_CODE": str(args.version_code)}
    env["PATH"] = f"{node / 'bin'}{os.pathsep}{os.environ.get('PATH', '')}"
    sdk, source = resolve_sdk(args.sdk, deveco)
    env["OHOS_BASE_SDK_HOME"] = str(sdk)
    print(f"Using HarmonyOS SDK from {source}: {sdk}", file=sys.stderr)

    with deveco_sdk(sdk, deveco) as harmony:
        env["DEVECO_SDK_HOME"] = str(harmony)
        subprocess.run([deveco / "tools/ohpm/bin/ohpm", "install", "--all"], cwd=project, env=env, check=True)
        discard_stale_native_cache(project, root)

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
