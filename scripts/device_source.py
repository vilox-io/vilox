"""Resolve the Device source from the same module graph as the Engine."""
import subprocess
import json
from pathlib import Path


def device_root():
    engine = Path(__file__).resolve().parents[1] / "engine"
    module = "github.com/vilox-io/vilox-device"
    info = json.loads(subprocess.check_output(
        ["go", "list", "-m", "-json", module], cwd=engine, text=True
    ))
    if not info.get("Dir"):
        info = json.loads(subprocess.check_output(
            ["go", "mod", "download", "-json", module], cwd=engine, text=True
        ))
    root = Path(info["Dir"])
    version = (root / "VERSION").read_text().strip()
    if not (info.get("Main") or info.get("Replace")) and info["Version"] != "v" + version:
        raise SystemExit("Device tag and Runtime version differ")
    return root
