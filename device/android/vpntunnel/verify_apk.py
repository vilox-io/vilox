#!/usr/bin/env python3
"""Verify packaged VPN binaries/classes, manifest and generated Android identity."""
import argparse
from collections import Counter
import hashlib
import json
import os
import platform
from pathlib import Path
import re
import subprocess
import tempfile
import xml.etree.ElementTree as ET
import zipfile

from build import ABI, MODULE, NDK_VERSION, ROOT, inspect_android

HERE = Path(__file__).resolve().parent
ANDROID = "{http://schemas.android.com/apk/res/android}"


def manifest_nodes(raw):
    nodes, stack = [], []
    for line in raw.splitlines():
        element = re.match(r"(\s*)E: ([^ (]+)", line)
        if element:
            indent = len(element[1])
            while stack and stack[-1][0] >= indent:
                stack.pop()
            node = {"tag": element[2], "attributes": {}, "children": []}
            if stack:
                stack[-1][1]["children"].append(node)
            nodes.append(node)
            stack.append((indent, node))
        attribute = re.match(r"\s*A: (?:http://schemas.android.com/apk/res/android:)?([^ (=]+)(?:\([^)]*\))?=(.*)", line)
        if attribute:
            value = attribute[2]
            if value.startswith('"'):
                value = json.JSONDecoder().raw_decode(value)[0]
            stack[-1][1]["attributes"][attribute[1]] = value
    return nodes


def only(nodes, tag, name):
    matches = [n for n in nodes if n["tag"] == tag and n["attributes"].get("name") == name]
    assert len(matches) == 1, f"expected one {tag} {name}: {matches}"
    return matches[0]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sdk", default=os.environ.get("ANDROID_HOME"), required="ANDROID_HOME" not in os.environ)
    parser.add_argument("--apk", type=Path, default=HERE.parent / "app/build/outputs/apk/debug/app-debug.apk")
    args = parser.parse_args()
    sdk, apk = Path(args.sdk), args.apk.resolve()
    tools = sdk / "build-tools/36.0.0"
    frozen = json.loads((ROOT / "contracts/generated/native-source-manifest.json").read_text())["android"]
    hashes = {entry["path"]: entry["sha256"] for entry in frozen["files"]}
    required = [ROOT / "device/android/app/build.gradle.kts", ROOT / "device/android/app/src/main/AndroidManifest.xml", HERE / "build.py"]
    required += list((HERE.parent / "app/src/main/java/dev/vilox/mobile/vpn").glob("*"))
    required += [p for p in MODULE.rglob("*") if p.is_file() and (p.suffix in {".go", ".c", ".h"} or p.name in {"go.mod", "go.sum"}) and not p.name.endswith("_test.go")]
    for path in required:
        assert str(path.relative_to(ROOT)) in hashes, f"generated Android identity omits {path}"
    for path, digest in hashes.items():
        assert hashlib.sha256((ROOT / path).read_bytes()).hexdigest() == digest, f"source changed after identity generation: {path}"
    identity_source = (HERE.parent / "app/src/main/java/dev/vilox/mobile/NativeIdentity.kt").read_text()
    identity = {key: re.search(rf'{key}="([0-9a-f]+)"', identity_source)[1] for key in ("schemaHash", "sourceHash")}
    generated = json.loads((ROOT / "contracts/generated/manifest.json").read_text())
    assert identity["sourceHash"] == frozen["sourceHash"]
    assert identity["schemaHash"] == generated["nativeSchemaHash"]
    raw_manifest = subprocess.check_output([str(tools / "aapt2"), "dump", "xmltree", "--file", "AndroidManifest.xml", str(apk)], text=True)
    nodes = manifest_nodes(raw_manifest)
    service = only(nodes, "service", "dev.vilox.mobile.vpn.VpnCaptureService")
    assert service["attributes"]["permission"] == "android.permission.BIND_VPN_SERVICE"
    assert service["attributes"]["exported"] == "false"
    assert service["attributes"]["foregroundServiceType"] == "0x00000400"
    assert only(service["children"], "meta-data", "android.net.VpnService.SUPPORTS_ALWAYS_ON")["attributes"]["value"] == "false"
    actions = [c for child in service["children"] for c in child["children"] if c["tag"] == "action"]
    assert only(actions, "action", "android.net.VpnService")["attributes"]["name"] == "android.net.VpnService"
    assert only(nodes, "activity", "dev.vilox.mobile.vpn.VpnConsentActivity")["attributes"]["exported"] == "false"
    runtime = only(nodes, "service", "dev.vilox.mobile.RuntimeService")["attributes"]
    assert runtime["exported"] == "false" and runtime["foregroundServiceType"] == "0x40000000"
    assert only(nodes, "instrumentation", ".ViloxInstrumentation")["attributes"]["targetPackage"] == "dev.vilox.mobile"
    bootstrap = only(nodes, "provider", "dev.vilox.mobile.BootstrapProvider")["attributes"]
    assert bootstrap["permission"] == "android.permission.DUMP" and bootstrap["exported"] == "true"
    source_manifest = ET.parse(HERE.parent / "app/src/main/AndroidManifest.xml").getroot()
    source_permissions = {p.get(ANDROID + "name") for p in source_manifest.findall("uses-permission")}
    packaged_permissions = {n["attributes"]["name"] for n in nodes if n["tag"] == "uses-permission"}
    assert source_permissions <= packaged_permissions
    application = next(n for n in nodes if n["tag"] == "application")
    assert application["attributes"]["label"] == source_manifest.find("application").get(ANDROID + "label")
    libraries, classes, identity_block = [], Counter(), None
    prebuilt = sdk / f"ndk/{NDK_VERSION}/toolchains/llvm/prebuilt" / ("darwin-x86_64" if platform.system() == "Darwin" else "linux-x86_64")
    with zipfile.ZipFile(apk) as package, tempfile.TemporaryDirectory(prefix="vilox-apk-check-") as temp:
        expected_libs = {f"lib/{abi}/libvilox_vpntunnel.so" for abi in ABI}
        assert {n for n in package.namelist() if n.endswith("/libvilox_vpntunnel.so")} == expected_libs
        assert hashlib.sha256(package.read("assets/schema.json")).hexdigest() == identity["schemaHash"]
        for abi in ABI:
            name = f"lib/{abi}/libvilox_vpntunnel.so"
            raw = package.read(name)
            assert package.getinfo(name).compress_type == zipfile.ZIP_STORED, "JNI must remain mmap eligible"
            current = HERE.parent / f"app/build/intermediates/stripped_native_libs/debug/stripDebugDebugSymbols/out/lib/{abi}/libvilox_vpntunnel.so"
            assert raw == current.read_bytes(), f"APK has stale {abi} JNI"
            extracted = Path(temp) / f"{abi}.so"
            extracted.write_bytes(raw)
            metadata, _ = inspect_android(extracted, prebuilt, prebuilt / "bin" / ABI[abi][1])
            libraries.append({"abi": abi, "bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest(), **metadata})
        for name in package.namelist():
            if not re.fullmatch(r"classes\d*\.dex", name):
                continue
            extracted = Path(temp) / name
            extracted.write_bytes(package.read(name))
            # dexdump prints DEX string bytes, including modified UTF-8.
            # Keep them exact; the descriptors and hashes checked here are ASCII.
            raw = subprocess.check_output([str(tools / "dexdump"), "-h", str(extracted)])
            for descriptor, body in re.findall(rb"Class descriptor\s*:\s*'([^']+)'\s*\n(.*?)(?=\nClass #|\Z)", raw, re.S):
                classes[descriptor] += 1
                if descriptor == b"Ldev/vilox/mobile/NativeIdentity;":
                    identity_block = body
        assert identity_block is not None, "packaged NativeIdentity absent"
        for key, value in identity.items():
            pattern = rf"name\s*:\s*'{key}'\s*\n.*?value\s*:\s*\"([^\"]+)\"".encode("ascii")
            actual = re.search(pattern, identity_block, re.S)
            assert actual and actual[1] == value.encode("ascii"), f"packaged {key} differs from generated identity"
        for name in ("NativeTunnel", "NativeTunnel$Callbacks", "NativeTunnel$StartFailure", "VpnCapturePlan", "VpnCaptureController", "VpnCaptureService", "VpnConsentActivity"):
            assert classes[f"Ldev/vilox/mobile/vpn/{name};".encode("ascii")] == 1, f"missing/duplicate VPN class: {name}"
        for name in ("NativeIdentity", "NativeNetworkCapture", "CaptureRecord", "CaptureStore"):
            assert classes[f"Ldev/vilox/mobile/{name};".encode("ascii")] == 1, f"missing/duplicate capture boundary class: {name}"
    subprocess.run([str(tools / "zipalign"), "-c", "-P", "16", "4", str(apk)], check=True)
    receipt = {"apk": str(apk), "bytes": apk.stat().st_size, "sha256": hashlib.sha256(apk.read_bytes()).hexdigest(), "identity": identity, "libraries": libraries}
    output = HERE.parent / "app/build/reports/vpntunnel/apk-receipt.json"
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(receipt, indent=2) + "\n")
    print(json.dumps(receipt, indent=2))


if __name__ == "__main__":
    main()
