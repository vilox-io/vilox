#!/usr/bin/env python3
"""Build one optional Bilibili CLI package using the existing Go module."""

from pathlib import Path
import argparse
import importlib.util
import json
import os
import shutil
import subprocess
import tempfile


def build(output: Path):
    source = Path(__file__).resolve().parent
    repository = source.parents[1]
    output = output.resolve()
    if output.exists():
        raise FileExistsError(output)
    # Keep native binaries outside source control and the shared Vilox runtime.
    with tempfile.TemporaryDirectory(prefix="vilox-bilibili-build-") as temporary:
        package = Path(temporary) / "package"
        package.mkdir()
        for name in ("vilox-plugin.json", "package.json", "README.md", "flow.schema.json", "flow.ts", "sdk.schema.json", "context.schema.json", "business.ts"):
            shutil.copyfile(source / name, package / name)
        shutil.copytree(source / "examples", package / "examples")
        subprocess.run(
            ["go", "build", "-trimpath", "-o", str(package / "vilox-bilibili"),
             "./internal/netplane/bilibili/cmd/vilox-bilibili"],
            cwd=repository / "engine", check=True,
            env={**os.environ, "CGO_ENABLED": "0"},
        )
        spec = importlib.util.spec_from_file_location(
            "vilox_extension_pack", repository / "packaging/extension.py"
        )
        packager = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(packager)
        return packager.pack(package, output)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(build(args.output), ensure_ascii=False))


if __name__ == "__main__":
    main()
