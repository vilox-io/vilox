"""Build a deterministic, offline host ZIP and its catalog manifest."""
import argparse
import hashlib
import json
from pathlib import Path
import platform
import sys
import zipfile


def files(root):
    for path in sorted(root.rglob("*")):
        if path.is_symlink():
            raise ValueError("Materialize symlinks before packaging: " + str(path))
        if path.is_file() and "__pycache__" not in path.parts and path.suffix != ".pyc":
            yield path.relative_to(root).as_posix(), path


def digest(path):
    sha = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            sha.update(chunk)
    return sha.hexdigest()


def encoded(value):
    return (json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n").encode()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--site", required=True, type=Path)
    parser.add_argument("--runtime", type=Path, required=True, help="Relocatable Python tree containing bin/python3")
    parser.add_argument("--models", type=Path)
    parser.add_argument("--url", help="Release URL of the ZIP, omitted for offline staging")
    args = parser.parse_args()
    manifest = json.loads((args.source / "plugin.json").read_bytes())
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine(), platform.machine())
    host = sys.platform + "-" + arch
    if not args.site.is_dir():
        parser.error("Supply a locked site-packages tree")
    if not (args.runtime / "bin/python3").is_file():
        parser.error("Runtime must include bin/python3")
    interpreter = '"$root/runtime/bin/python3"'
    launcher = ('#!/bin/sh\nroot="${0%/*}"\nexec ' + interpreter + ' -IBS "$root/runner.py" "$@"\n').encode()
    payload = {"adapter.py": args.source / "adapter.py", "runner.py": Path(__file__).with_name("runner.py")}
    for prefix, tree in [("site", args.site), ("runtime", args.runtime), ("models", args.models)]:
        if tree:
            payload.update({prefix + "/" + name: path for name, path in files(tree)})
    weights = {name: digest(path) for name, path in payload.items() if name.startswith("models/")}
    for action in manifest["actions"]:
        offer = action["provides"]
        if offer["id"] == "vision.ocr":
            if not weights:
                parser.error("A verified local model bundle is required")
            offer["modelDigest"] = hashlib.sha256(encoded(weights)).hexdigest()
    isolation = {"host": host, "selfCheck": "check", "files": weights}
    args.output.mkdir(parents=True, exist_ok=True)
    archive = args.output / f'{manifest["id"]}-{manifest["version"]}-{host}.zip'
    with zipfile.ZipFile(archive, "w") as package:
        def add(name, data, executable=False):
            info = zipfile.ZipInfo(name)
            info.external_attr = (0o100755 if executable else 0o100644) << 16
            package.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=1)
        add("plugin.json", encoded(dict(manifest, isolation=isolation)))
        add("launch", launcher, True)
        for name, path in sorted(payload.items()):
            add(name, path.read_bytes(), bool(path.stat().st_mode & 0o111))
    artifact = {"sha256": digest(archive)}
    if args.url:
        artifact["url"] = args.url
    catalog = args.output / "plugins" / manifest["id"]
    catalog.mkdir(parents=True, exist_ok=True)
    (catalog / "plugin.json").write_bytes(encoded(dict(manifest, artifacts={host: artifact})))
    print(archive, artifact["sha256"])


if __name__ == "__main__":
    main()
