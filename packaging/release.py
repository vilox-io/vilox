#!/usr/bin/env python3
"""Build and sign the update descriptor for one GitHub release."""
from pathlib import Path
import argparse
import base64
import gzip
import hashlib
import json
import re
import stat
import subprocess
import tarfile
import tempfile
import urllib.parse

ROOT = Path(__file__).resolve().parent.parent
SIGNER = ROOT / "packaging" / "release_sign.go"


def read_json(path):
    return json.loads(path.read_text())


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def release_key(path):
    try:
        path = path.expanduser().resolve(strict=True)
    except FileNotFoundError as error:
        raise SystemExit("Release signing key does not exist: " + str(path)) from error
    if path.is_relative_to(ROOT):
        raise SystemExit("Release signing key must not live inside the repository")
    if stat.S_IMODE(path.stat().st_mode) & 0o077:
        raise SystemExit("Release signing key must not be readable by group or others")
    return path


def signer(arguments):
    result = subprocess.run(
        ["go", "run", str(SIGNER), *arguments],
        capture_output=True, text=True,
    )
    if result.returncode:
        raise SystemExit(result.stderr.strip() or "release signer failed")
    return result.stdout


def public_key(path):
    return json.loads(signer(["public-key", "--key", str(path)]))


def write_archive(runtime, archive):
    files = sorted(
        path for path in runtime.rglob("*")
        if path.is_file() and path.name != ".DS_Store"
    )
    with archive.open("wb") as raw:
        with gzip.GzipFile(fileobj=raw, mode="wb", mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode="w", format=tarfile.PAX_FORMAT) as tar:
                for path in files:
                    if path.is_symlink():
                        raise SystemExit("Runtime payload contains a symlink: " + str(path))
                    info = tar.gettarinfo(str(path), arcname=path.relative_to(runtime).as_posix())
                    info.mtime = 0
                    info.uid = info.gid = 0
                    info.uname = info.gname = ""
                    with path.open("rb") as stream:
                        tar.addfile(info, stream)


def validate_runtime(runtime, manifest):
    files = manifest.get("files")
    if not isinstance(files, dict) or not files:
        raise SystemExit("Runtime manifest has no file inventory")
    if manifest.get("missing"):
        raise SystemExit("Runtime manifest reports missing files")
    observed = {}
    for path in runtime.rglob("*"):
        if path.is_symlink():
            raise SystemExit("Runtime payload contains a symlink: " + str(path))
        if path.is_file() and path.name != ".DS_Store":
            relative = path.relative_to(runtime).as_posix()
            if relative != "manifest.json":
                observed[relative] = path.stat().st_size
    expected = {}
    for name, entry in files.items():
        if not isinstance(name, str) or not isinstance(entry, dict) or not isinstance(entry.get("size"), int):
            raise SystemExit("Runtime manifest contains an invalid file entry")
        relative = Path(name)
        if relative.is_absolute() or ".." in relative.parts:
            raise SystemExit("Runtime manifest contains an escaping path: " + name)
        expected[name] = entry["size"]
    if observed != expected:
        raise SystemExit("Runtime file inventory differs from its manifest")


def sign(key, message, signature):
    with tempfile.TemporaryDirectory(prefix="vilox-release-sign-") as temporary:
        directory = Path(temporary)
        message_path = directory / "message"
        message_path.write_bytes(message)
        signer(["sign", "--key", str(key), "--message", str(message_path),
                "--signature", str(signature)])


def sign_release(args):
    runtime = args.runtime.resolve(strict=True)
    manifest = read_json(runtime / "manifest.json")
    validate_runtime(runtime, manifest)
    if manifest.get("version") != args.version:
        raise SystemExit("Runtime manifest version differs from the release tag")
    if manifest.get("installationId"):
        raise SystemExit("A release payload must not carry an installation identity")
    if not re.fullmatch(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?", args.version):
        raise SystemExit("Release version is not semver")
    if args.tag != "v" + args.version:
        raise SystemExit("Release tag must be v followed by the runtime version")
    if not re.fullmatch(r"[A-Za-z0-9._-]+", args.platform):
        raise SystemExit("Release platform is not a plain asset suffix")
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", args.repository):
        raise SystemExit("Release repository must be owner/name")
    key = release_key(args.signing_key)
    identity = public_key(key)
    output = args.output.resolve()
    try:
        output.mkdir(parents=True, exist_ok=False)
    except FileExistsError as error:
        raise SystemExit("Release output already exists; choose a fresh directory") from error
    archive = output / ("vilox-" + args.version + "-" + args.platform + ".tar.gz")
    write_archive(runtime, archive)
    archive_digest = digest(archive)
    sums = archive_digest + "  " + archive.name + "\n"
    sums_bytes = sums.encode("ascii")
    (output / "SHA256SUMS").write_bytes(sums_bytes)
    signature_path = output / "SHA256SUMS.sig"
    message = ("vilox release " + args.version + "\n").encode("ascii") + sums_bytes
    sign(key, message, signature_path)
    signature = base64.b64encode(signature_path.read_bytes()).decode()
    url = ("https://github.com/" + args.repository + "/releases/download/" +
           urllib.parse.quote(args.tag, safe="+.-_") + "/" +
           urllib.parse.quote(archive.name, safe="+.-_"))
    descriptor = {
        "version": args.version,
        "notes": args.notes or "Vilox " + args.version,
        "asset": {
            "url": url,
            "size": archive.stat().st_size,
            "sha256": archive_digest,
        },
        "signed": {
            "sums": sums,
            "sig": signature,
        },
    }
    (output / "update.json").write_text(json.dumps(descriptor, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps({
        "version": args.version,
        "tag": args.tag,
        "archive": str(archive),
        "size": archive.stat().st_size,
        "sha256": archive_digest,
        "update": str(output / "update.json"),
        "publicKey": identity["publicKey"],
        "fingerprint": identity["fingerprint"],
    }))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    item = sub.add_parser("sign")
    item.add_argument("--runtime", type=Path, required=True)
    item.add_argument("--version", required=True)
    item.add_argument("--tag", required=True)
    item.add_argument("--output", type=Path, required=True)
    item.add_argument("--signing-key", type=Path, required=True)
    item.add_argument("--repository", default="vilox-io/vilox")
    item.add_argument("--platform", default="darwin-arm64")
    item.add_argument("--notes", default="")
    item = sub.add_parser("public-key")
    item.add_argument("--key", type=Path, required=True)
    args = parser.parse_args()
    if args.action == "sign":
        sign_release(args)
    else:
        print(json.dumps(public_key(release_key(args.key))))


if __name__ == "__main__":
    main()
