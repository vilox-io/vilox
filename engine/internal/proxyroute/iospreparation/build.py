#!/usr/bin/env python3
"""Build the macOS preferences/QR component. Never runs its system-write command."""
import argparse
import hashlib
import json
import pathlib
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=pathlib.Path)
    args = parser.parse_args()
    source = pathlib.Path(__file__).with_name("ProxyPreferences.swift")
    output = args.output.resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="vilox-proxy-component-build-") as temporary:
        slices = []
        for arch in ("arm64", "x86_64"):
            binary = pathlib.Path(temporary) / arch
            subprocess.run(["/usr/bin/xcrun", "swiftc", "-O", "-target", f"{arch}-apple-macos13.0", str(source), "-o", str(binary)], check=True)
            slices.append(str(binary))
        subprocess.run(["/usr/bin/lipo", "-create", *slices, "-output", str(output)], check=True)
    subprocess.run(["/usr/bin/codesign", "--force", "--sign", "-", str(output)], check=True)
    subprocess.run(["/usr/bin/codesign", "--verify", "--strict", str(output)], check=True)
    architectures = subprocess.check_output(["/usr/bin/lipo", "-archs", str(output)], text=True).strip().split()
    if set(architectures) != {"arm64", "x86_64"}:
        raise RuntimeError(f"Unexpected component architectures: {architectures}")
    print(json.dumps({"path": str(output), "sha256": hashlib.sha256(output.read_bytes()).hexdigest(), "sourceSha256": hashlib.sha256(source.read_bytes()).hexdigest(), "architectures": architectures, "minimumMacOS": "13.0", "signature": "ad-hoc", "systemWriteExecuted": False}, indent=2))


if __name__ == "__main__":
    main()
