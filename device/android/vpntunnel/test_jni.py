#!/usr/bin/env python3
"""Load the actual host c-shared library in a real JVM, without Android/device input."""
import os
from pathlib import Path
import platform
import subprocess

HERE = Path(__file__).resolve().parent
java = Path(os.environ["JAVA_HOME"]) if "JAVA_HOME" in os.environ else Path(subprocess.check_output(["/usr/libexec/java_home", "-v", "17"], text=True).strip())
output = HERE / "build/host"
output.mkdir(parents=True, exist_ok=True)
system = "darwin" if platform.system() == "Darwin" else "linux"
library = output / ("libvilox_vpn_smoke_io.dylib" if system == "darwin" else "libvilox_vpn_smoke_io.so")
subprocess.run(["cc", "-shared", "-fPIC", "-Wall", "-Werror", f"-I{java / 'include'}", f"-I{java / 'include' / system}", str(HERE / "test/smoke_io.c"), "-o", str(library)], check=True)
source = HERE.parent / "app/src/main/java/dev/vilox/mobile/vpn/NativeTunnel.java"
subprocess.run([str(java / "bin/javac"), "-d", str(output), str(source), str(HERE / "test/VpnTunnelSmoke.java")], check=True)
result = subprocess.run([str(java / "bin/java"), "-Xcheck:jni", f"-Djava.library.path={output}", "-cp", str(output), "VpnTunnelSmoke"], text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30)
log = output / "jni-smoke.log"
log.write_text(result.stdout)
print(result.stdout.splitlines()[-1] if result.stdout else "JVM produced no output")
print(f"Full -Xcheck:jni output: {log}")
print(f"HotSpot/Go signal handler warnings: {result.stdout.count('handler modified!')}")
if result.returncode != 0:
    print(result.stdout)
result.check_returncode()
