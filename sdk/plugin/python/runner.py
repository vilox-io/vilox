"""Isolated plugin entry. The adapter owns inference, the SDK owns framing."""
import contextlib
import json
import os
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parent
sys.path[:0] = [str(ROOT), str(ROOT / "site"), str(ROOT / "runtime" / "site")]
os.environ["OMP_NUM_THREADS"] = "1"
os.environ["OPENBLAS_NUM_THREADS"] = "1"
os.environ["OPENCV_FOR_THREADS_NUM"] = "1"


def emit(result):
    print(json.dumps(result, allow_nan=False, separators=(",", ":")), flush=True)


def main():
    with contextlib.redirect_stdout(sys.stderr):
        import adapter
        adapter.initialize(ROOT)
    if sys.argv[1:] == ["check"]:
        emit({"ok": True})
        return
    if sys.argv[1:] == ["infer"]:
        with contextlib.redirect_stdout(sys.stderr):
            result = adapter.infer(json.load(sys.stdin))
        emit(result)
        return
    if sys.argv[1:] != ["infer", "--stdio-v1"]:
        raise ValueError("PLUGIN_COMMAND_INVALID")
    for line in sys.stdin:
        request = json.loads(line)
        with contextlib.redirect_stdout(sys.stderr):
            result = adapter.infer(request["input"])
        emit({"id": request["id"], "result": result})


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        code = str(error)
        if not code.isascii() or not code.isupper() or not code.replace("_", "").isalnum():
            code = "PLUGIN_INFERENCE_FAILED"
        print("VILOX_PLUGIN_ERROR=" + code, file=sys.stderr)
        sys.exit(1)
