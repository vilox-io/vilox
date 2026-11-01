#!/usr/bin/env python3
"""Check the actual AAR payload; this is packaging evidence, not device acceptance."""
import hashlib
import io
import json
from pathlib import Path
import zipfile
import xml.etree.ElementTree as ET

HERE = Path(__file__).resolve().parent
archive = HERE / "build/outputs/aar/vilox-vpntunnel-debug.aar"
android = "{http://schemas.android.com/apk/res/android}"
receipts = []
with zipfile.ZipFile(archive) as package:
    manifest = ET.fromstring(package.read("AndroidManifest.xml"))
    application = manifest.find("application")
    services = application.findall("service")
    assert len(services) == 1
    service = services[0]
    assert service.get(android + "name") == "dev.vilox.mobile.vpn.VpnCaptureService"
    assert service.get(android + "permission") == "android.permission.BIND_VPN_SERVICE"
    assert service.get(android + "exported") == "false"
    assert service.get(android + "foregroundServiceType") == "systemExempted"
    activities = application.findall("activity")
    assert len(activities) == 1 and activities[0].get(android + "name") == "dev.vilox.mobile.vpn.VpnConsentActivity"
    assert activities[0].get(android + "exported") == "false"
    permissions = {p.get(android + "name") for p in manifest.findall("uses-permission")}
    assert {"android.permission.QUERY_ALL_PACKAGES", "android.permission.FOREGROUND_SERVICE_SYSTEM_EXEMPTED"} <= permissions
    with zipfile.ZipFile(io.BytesIO(package.read("classes.jar"))) as classes:
        names = classes.namelist()
        for name in ("NativeTunnel", "NativeTunnel$StartFailure", "VpnCaptureController", "VpnCaptureService", "VpnConsentActivity", "VpnCapturePlan"):
            assert f"dev/vilox/mobile/vpn/{name}.class" in names, name
        assert not any("Test" in name or "Smoke" in name for name in names), "test classes leaked into AAR"
    for abi in ("arm64-v8a", "x86_64"):
        name = f"jni/{abi}/libvilox_vpntunnel.so"
        raw = package.read(name)
        # AGP strips debug sections; compare to its exact post-strip artifact.
        actual = HERE / f"build/intermediates/stripped_native_libs/debug/stripDebugDebugSymbols/out/lib/{abi}/libvilox_vpntunnel.so"
        assert raw == actual.read_bytes(), f"AAR does not contain current stripped {abi} library"
        receipts.append({"abi": abi, "bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest()})
receipt = {"path": str(archive), "bytes": archive.stat().st_size, "sha256": hashlib.sha256(archive.read_bytes()).hexdigest(), "libraries": receipts}
(HERE / "build/package-receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
print(json.dumps(receipt, indent=2))
