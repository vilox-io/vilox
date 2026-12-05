#!/usr/bin/env python3
"""Start the desktop Vite development server on 127.0.0.1:5123."""
import json
import os
from pathlib import Path
import signal
import subprocess
import time

ROOT = Path(__file__).resolve().parent.parent
children = []
def stop(_signal, _frame):
    raise KeyboardInterrupt
signal.signal(signal.SIGTERM, stop)
try:
    vite = subprocess.Popen(['npm', 'run', 'dev'], cwd=ROOT / 'desktop',
                            env=os.environ, start_new_session=True)
    children.append(vite)
    print(json.dumps({'ui': 'http://127.0.0.1:5123', 'engineStarted': False}), flush=True)
    while all(child.poll() is None for child in children):
        time.sleep(1)
except KeyboardInterrupt:
    pass
finally:
    for child in reversed(children):
        if child.poll() is None:
            os.killpg(child.pid, signal.SIGTERM)
            try:
                child.wait(timeout=10)
            except subprocess.TimeoutExpired:
                os.killpg(child.pid, signal.SIGKILL)
                child.wait()
