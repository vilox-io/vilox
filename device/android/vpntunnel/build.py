#!/usr/bin/env python3
"""Build or verify the owned c-shared JNI library using installed tools only."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess

ROOT = Path(__file__).resolve().parents[3]
MODULE = ROOT / "engine/internal/vpntunnel"
NDK_VERSION = "27.2.12479018"
ABI = {"arm64-v8a": ("arm64", "aarch64-linux-android24-clang"), "x86_64": ("amd64", "x86_64-linux-android24-clang")}
JNI_EXPORTS = ("start", "stop", "waitForRetirement", "release")


def source_hash():
    files = sorted(p for p in MODULE.rglob("*") if p.is_file() and (p.suffix in {".go", ".c", ".h"} or p.name in {"go.mod", "go.sum"}) and not p.name.endswith("_test.go"))
    digest = hashlib.sha256()
    for path in files:
        digest.update(str(path.relative_to(MODULE)).encode() + b"\0" + hashlib.sha256(path.read_bytes()).digest())
    return digest.hexdigest()


def fingerprint(path):
    return {"path": str(path), "sha256": hashlib.sha256(path.read_bytes()).hexdigest(), "bytes": path.stat().st_size}


def inspect_android(destination, prebuilt, compiler):
    compiler_version = subprocess.check_output([str(compiler), "--version"], text=True).splitlines()[0]
    elf = subprocess.check_output([str(prebuilt / "bin/llvm-readelf"), "-h", "-l", str(destination)], text=True)
    alignments = [int(line.split()[-1], 16) for line in elf.splitlines() if line.strip().startswith("LOAD ")]
    if not alignments or any(value < 16384 for value in alignments):
        raise RuntimeError(f"16 KiB ELF load alignment missing: {alignments}")
    symbols = subprocess.check_output([str(prebuilt / "bin/llvm-readelf"), "--dyn-syms", str(destination)], text=True)
    for name in JNI_EXPORTS:
        if f"Java_dev_vilox_mobile_vpn_NativeTunnel_{name}" not in symbols:
            raise RuntimeError(f"JNI export missing: {name}")
    return {"compiler": compiler_version, "elfLoadAlignments": alignments}, elf


def verify_receipt(receipt_path, expected):
    actual = json.loads(receipt_path.read_text())
    if actual != expected:
        raise RuntimeError(f"VPN native receipt does not match current sources/tools/libraries: {receipt_path}")
    print(f"VPN native receipt verified: {receipt_path}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sdk", default=os.environ.get("ANDROID_HOME"))
    parser.add_argument("--abis", nargs="+", choices=ABI, default=list(ABI))
    parser.add_argument("--host", action="store_true")
    parser.add_argument("--verify-only", action="store_true", help="Verify every receipt field and current binary without compiling")
    parser.add_argument("--output", type=Path, default=Path(__file__).parent / "build")
    args = parser.parse_args()
    output = args.output.resolve()
    environment = dict(os.environ, GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off", CGO_ENABLED="1", GOFLAGS="-mod=readonly")
    version = subprocess.check_output(["go", "version"], env=environment, text=True).strip()
    receipts = []
    before = source_hash()
    if args.host:
        java = Path(os.environ["JAVA_HOME"]) if "JAVA_HOME" in os.environ else Path(subprocess.check_output(["/usr/libexec/java_home", "-v", "17"], text=True).strip())
        system = "darwin" if platform.system() == "Darwin" else "linux"
        environment.update(CGO_CFLAGS=f"-I{java / 'include'} -I{java / 'include' / system}")
        destination = output / "host" / ("libvilox_vpntunnel.dylib" if system == "darwin" else "libvilox_vpntunnel.so")
        if not args.verify_only:
            destination.parent.mkdir(parents=True, exist_ok=True)
            subprocess.run(["go", "build", "-buildmode=c-shared", "-o", str(destination), "./cmd/vilox-vpntunnel"], cwd=MODULE, env=environment, check=True)
        receipts.append({"abi": "host", **fingerprint(destination)})
    else:
        if not args.sdk:
            parser.error("--sdk or ANDROID_HOME must identify the existing SDK")
        ndk = Path(args.sdk) / "ndk" / NDK_VERSION
        if not (ndk / "source.properties").is_file() or f"Pkg.Revision = {NDK_VERSION}" not in (ndk / "source.properties").read_text():
            parser.error(f"exact local NDK {NDK_VERSION} is required")
        prebuilt = ndk / "toolchains/llvm/prebuilt" / ("darwin-x86_64" if platform.system() == "Darwin" else "linux-x86_64")
        for abi in args.abis:
            arch, compiler_name = ABI[abi]
            compiler = prebuilt / "bin" / compiler_name
            destination = output / "jniLibs" / abi / "libvilox_vpntunnel.so"
            if not args.verify_only:
                environment.update(GOOS="android", GOARCH=arch, CC=str(compiler), CGO_CFLAGS="", CGO_LDFLAGS="-Wl,-z,max-page-size=16384")
                destination.parent.mkdir(parents=True, exist_ok=True)
                subprocess.run(["go", "build", "-buildmode=c-shared", "-o", str(destination), "./cmd/vilox-vpntunnel"], cwd=MODULE, env=environment, check=True)
            metadata, elf = inspect_android(destination, prebuilt, compiler)
            if not args.verify_only:
                (destination.parent / "elf.txt").write_text(elf)
            receipts.append({"abi": abi, **fingerprint(destination), **metadata})
    if source_hash() != before:
        raise RuntimeError("native sources changed during build/verification; no receipt issued")
    receipt = {"sourceHash": before, "go": version, "ndk": None if args.host else NDK_VERSION, "libraries": receipts}
    receipt_path = output / ("host-receipt.json" if args.host else "build-receipt.json")
    if args.verify_only:
        verify_receipt(receipt_path, receipt)
    else:
        output.mkdir(parents=True, exist_ok=True)
        receipt_path.write_text(json.dumps(receipt, indent=2) + "\n")
        print(json.dumps(receipt, indent=2))


if __name__ == "__main__":
    main()
