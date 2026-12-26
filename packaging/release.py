#!/usr/bin/env python3
"""Build, sign, and verify the assets for a GitHub release."""
from pathlib import Path
import argparse
import base64
import gzip
import hashlib
import json
import os
import re
import shutil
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


def openssl3():
    # Ed25519 verification needs OpenSSL 3: the system openssl on macOS is
    # LibreSSL, whose pkeyutl has no -rawin. Prefer OpenSSL on PATH, then the
    # Homebrew openssl@3 installation that brew intentionally keeps off PATH.
    candidates = [shutil.which("openssl"), "/opt/homebrew/opt/openssl@3/bin/openssl",
                  "/usr/local/opt/openssl@3/bin/openssl"]
    for candidate in candidates:
        if not candidate or not os.access(candidate, os.X_OK):
            continue
        result = subprocess.run([candidate, "pkeyutl", "-help"],
                                capture_output=True, text=True)
        if "-rawin" in (result.stdout + result.stderr):
            return candidate
    raise SystemExit(
        "Ed25519 verification requires OpenSSL 3: install it with 'brew install openssl@3' or put OpenSSL 3 on PATH")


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


def require_release_executors(sizes):
    # Local builds can deliberately omit physical iOS. The GitHub download
    # must include the binaries referenced by both test descriptors.
    required = [
        "native/vilox-device.apk",
        "native/harmony/entry-default-unsigned.hap",
        "native/harmony/entry-ohosTest-unsigned.hap",
    ]
    for target, sdk in (("physical", "iphoneos"), ("simulator", "iphonesimulator")):
        root = f"native/ios-{target}"
        app = f"{root}/Debug-{sdk}/ViloxAutomation-Runner.app"
        required.extend([
            f"{root}/vilox-{target}.xctestrun",
            f"{app}/ViloxAutomation-Runner",
            f"{app}/PlugIns/ViloxAutomation.xctest/ViloxAutomation",
        ])
    missing = [name for name in required if sizes.get(name, 0) <= 0]
    if missing:
        raise SystemExit("Missing or empty release executor files: " + ", ".join(missing))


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
    require_release_executors(observed)


def sign(key, message, signature):
    with tempfile.TemporaryDirectory(prefix="vilox-release-sign-") as temporary:
        directory = Path(temporary)
        message_path = directory / "message"
        message_path.write_bytes(message)
        signer(["sign", "--key", str(key), "--message", str(message_path),
                "--signature", str(signature)])


def release_asset(version, tag, platform, repository):
    if not isinstance(version, str) or not re.fullmatch(
        r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?", version
    ):
        raise SystemExit("Release version is not semver")
    if tag != "v" + version:
        raise SystemExit("Release tag must be v followed by the runtime version")
    if not re.fullmatch(r"[A-Za-z0-9._-]+", platform):
        raise SystemExit("Release platform is not a plain asset suffix")
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repository):
        raise SystemExit("Release repository must be owner/name")
    name = f"vilox-{version}-{platform}.tar.gz"
    url = (f"https://github.com/{repository}/releases/download/"
           + urllib.parse.quote(tag, safe="+.-_") + "/"
           + urllib.parse.quote(name, safe="+.-_"))
    return name, url


def signature_message(version, sums):
    return f"vilox release {version}\n".encode("ascii") + sums


def sign_release(args):
    runtime = args.runtime.resolve(strict=True)
    manifest = read_json(runtime / "manifest.json")
    validate_runtime(runtime, manifest)
    if manifest.get("version") != args.version:
        raise SystemExit("Runtime manifest version differs from the release tag")
    if manifest.get("installationId"):
        raise SystemExit("A release payload must not carry an installation identity")
    name, url = release_asset(args.version, args.tag, args.platform, args.repository)
    key = release_key(args.signing_key)
    identity = public_key(key)
    output = args.output.resolve()
    try:
        output.mkdir(parents=True, exist_ok=False)
    except FileExistsError as error:
        raise SystemExit("Release output already exists; choose a fresh directory") from error
    archive = output / name
    write_archive(runtime, archive)
    archive_digest = digest(archive)
    sums = archive_digest + "  " + archive.name + "\n"
    sums_bytes = sums.encode("ascii")
    (output / "SHA256SUMS").write_bytes(sums_bytes)
    signature_path = output / "SHA256SUMS.sig"
    sign(key, signature_message(args.version, sums_bytes), signature_path)
    signature = base64.b64encode(signature_path.read_bytes()).decode()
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


def verify_signature(version, sums, signature):
    installer = (ROOT / "scripts/install.sh").read_text()
    updater = (ROOT / "engine/internal/selfupdate/signed.go").read_text()
    installer_key = re.search(r"^RELEASE_PUBLIC_KEY='([A-Za-z0-9+/=]+)'$", installer, re.M)
    updater_key = re.search(r'^var signingKey = "([A-Za-z0-9+/=]+)"$', updater, re.M)
    if not installer_key or not updater_key or installer_key[1] != updater_key[1]:
        raise SystemExit("Installer and updater release trust anchors differ")
    public_key = base64.b64decode(installer_key[1], validate=True)
    if len(public_key) != 32:
        raise SystemExit("Release trust anchor is not a raw Ed25519 public key")
    with tempfile.TemporaryDirectory(prefix="vilox-release-verify-") as temporary:
        directory = Path(temporary)
        key = directory / "public.der"
        message = directory / "message"
        key.write_bytes(bytes.fromhex("302a300506032b6570032100") + public_key)
        message.write_bytes(signature_message(version, sums))
        result = subprocess.run(
            [openssl3(), "pkeyutl", "-verify", "-pubin", "-keyform", "DER",
             "-inkey", key, "-rawin", "-in", message, "-sigfile", signature],
            capture_output=True,
        )
        if result.returncode:
            raise SystemExit("Release signature verification failed")


def verify_release(args):
    assets = args.assets.resolve(strict=True)
    files = {file.name: file for file in assets.iterdir()}
    descriptor_file = "update.json"
    checksums_file = "SHA256SUMS"
    signature_file = "SHA256SUMS.sig"
    if any(file.is_symlink() or not file.is_file() for file in files.values()) or descriptor_file not in files:
        raise SystemExit("Release assets must be ordinary files with an update descriptor")
    descriptor = read_json(files[descriptor_file])
    version = descriptor.get("version") if isinstance(descriptor, dict) else None
    tag = f"v{version}"
    name, url = release_asset(version, tag, args.platform, args.repository)
    if set(files) != {name, checksums_file, signature_file, descriptor_file}:
        raise SystemExit("Expected exactly the archive, checksum, signature, and update descriptor")
    archive = files[name]
    sums = files[checksums_file].read_bytes()
    line = re.fullmatch(rb"([a-f0-9]{64})  " + re.escape(name.encode("ascii")) + rb"\n", sums)
    if not line:
        raise SystemExit("SHA256SUMS must contain the expected archive name and checksum")
    sha256 = line[1].decode("ascii")
    signature = files[signature_file]
    encoded_signature = base64.b64encode(signature.read_bytes()).decode("ascii")
    if descriptor.get("signed") != {"sums": sums.decode("ascii"), "sig": encoded_signature}:
        raise SystemExit("Update descriptor differs from the signed checksum files")
    if descriptor.get("asset") != {"url": url, "sha256": sha256, "size": archive.stat().st_size}:
        raise SystemExit("Update descriptor does not name the verified release asset")
    verify_signature(version, sums, signature)
    if digest(archive) != sha256:
        raise SystemExit("Release archive SHA-256 verification failed")
    with tarfile.open(archive, mode="r:gz") as bundle:
        require_release_executors({entry.name: entry.size for entry in bundle if entry.isfile()})
        member = bundle.getmember("manifest.json")
        if not member.isfile():
            raise SystemExit("Release archive has no ordinary runtime manifest")
        with bundle.extractfile(member) as stream:
            manifest = json.load(stream)
    if manifest.get("version") != version or not manifest.get("buildId") or manifest.get("installationId"):
        raise SystemExit("Release archive manifest differs from the verified release")
    print(json.dumps({"version": version, "tag": tag, "archive": name, "sha256": sha256,
                      "buildId": manifest["buildId"]}))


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
    item = sub.add_parser("verify")
    item.add_argument("--assets", type=Path, required=True)
    item.add_argument("--repository", default="vilox-io/vilox")
    item.add_argument("--platform", default="darwin-arm64")
    args = parser.parse_args()
    if args.action == "sign":
        sign_release(args)
    elif args.action == "verify":
        verify_release(args)
    else:
        print(json.dumps(public_key(release_key(args.key))))


if __name__ == "__main__":
    main()
