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


def model_digest(weights):
    identity = hashlib.sha256()
    for name, checksum in sorted(weights.items()):
        for field in (name, checksum):
            data = field.encode("utf-8")
            identity.update(len(data).to_bytes(8, "big"))
            identity.update(data)
    return identity.hexdigest()


def add(package, name, data, executable=False):
    info = zipfile.ZipInfo(name)
    info.external_attr = (0o100755 if executable else 0o100644) << 16
    package.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=1)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--site", required=True, type=Path)
    parser.add_argument("--runtime", type=Path, required=True, help="Relocatable Python tree containing bin/python3")
    parser.add_argument("--models", type=Path)
    parser.add_argument("--split-models", action="store_true", help="Emit a separate, host-independent model ZIP")
    parser.add_argument("--model-url", help="HTTPS location of the separate model ZIP")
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
            offer["modelDigest"] = model_digest(weights)
    isolation = {"host": host, "selfCheck": "check", "files": weights}
    args.output.mkdir(parents=True, exist_ok=True)
    if args.split_models or args.model_url:
        if not weights:
            parser.error("A split archive requires model files")
        model_path = args.output / f'models-{model_digest(weights)}.zip'
        with zipfile.ZipFile(model_path, "w") as package:
            for name in sorted(weights):
                add(package, name.removeprefix("models/"), payload.pop(name).read_bytes())
        resource = {"sha256": digest(model_path)}
        if args.model_url:
            resource["url"] = args.model_url
        isolation["modelArchive"] = resource
        print(model_path, resource["sha256"])
    archive = args.output / f'{manifest["id"]}-{manifest["version"]}-{host}.zip'
    with zipfile.ZipFile(archive, "w") as package:
        add(package, "plugin.json", encoded(dict(manifest, isolation=isolation)))
        add(package, "launch", launcher, True)
        for name, path in sorted(payload.items()):
            add(package, name, path.read_bytes(), bool(path.stat().st_mode & 0o111))
    artifact = {"sha256": digest(archive)}
    if args.url:
        artifact["url"] = args.url
    catalog = args.output / "plugins" / manifest["id"]
    catalog.mkdir(parents=True, exist_ok=True)
    (catalog / "plugin.json").write_bytes(encoded(dict(manifest, artifacts={host: artifact})))
    print(archive, artifact["sha256"])


if __name__ == "__main__":
    main()
