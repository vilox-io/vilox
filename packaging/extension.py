#!/usr/bin/env python3
"""Package one CLI/testing extension; never vendors it into the public runtime."""

from pathlib import Path
import argparse
import json
import zipfile


def pack(source: Path, output: Path):
    source = source.resolve()
    output = output.resolve()
    if output.is_relative_to(source):
        raise ValueError("Write the archive outside its source directory")
    manifest = json.loads((source / "vilox-plugin.json").read_text())
    if manifest.get("schemaVersion") != 1 or manifest.get("kind") not in {
        "cli",
        "testing",
    }:
        raise ValueError("Expected one Vilox CLI or testing extension")
    # Installation is the authoritative manifest/path/runtime validation.
    # Packing copies ordinary source material and excludes local test/cache state.
    target = output.open("xb")
    try:
        with (
            target,
            zipfile.ZipFile(target, "w", compression=zipfile.ZIP_DEFLATED) as archive,
        ):
            for path in sorted(source.rglob("*")):
                relative = path.relative_to(source)
                if any(
                    part
                    in {
                        ".git",
                        ".checks",
                        ".DS_Store",
                        "__pycache__",
                        "tests",
                        "node_modules",
                        "dist",
                    }
                    for part in relative.parts
                ):
                    continue
                if path.is_symlink():
                    raise ValueError(
                        "Extension payload cannot contain a symlink: " + str(relative)
                    )
                if path.is_file():
                    archive.write(path, relative.as_posix())
    except BaseException:
        output.unlink()
        raise
    return {
        "id": manifest["id"],
        "version": manifest["version"],
        "kind": manifest["kind"],
        "path": str(output.resolve()),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(pack(args.source, args.output), ensure_ascii=False))


if __name__ == "__main__":
    main()
