#!/usr/bin/env python3
"""Open the local development UI against an already running authenticated Engine.

Starts only its own bridge and Vite. It does not start an Engine, discover or
prepare devices, seed workspaces, submit tasks, or change existing services.
"""
import argparse
import json
import os
from pathlib import Path
import signal
import subprocess
import time

ROOT = Path(__file__).resolve().parent.parent
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--state', type=Path, default=Path.home() / 'Library/Application Support/dev.vilox.studio')
args = parser.parse_args()
children = []
def stop(_signal, _frame):
    raise KeyboardInterrupt
signal.signal(signal.SIGTERM, stop)
try:
    bridge = subprocess.Popen([str(ROOT / 'dist/vilox-dev-bridge'), '--state', str(args.state)],
                              stdout=subprocess.PIPE, text=True)
    children.append(bridge)
    url = bridge.stdout.readline().strip()
    if not url.startswith('http://127.0.0.1:'):
        raise RuntimeError('Authenticated Engine bridge did not become ready')
    vite = subprocess.Popen(['npm', 'run', 'dev'], cwd=ROOT / 'desktop',
                            env={**os.environ, 'VILOX_DEV_BRIDGE': url}, start_new_session=True)
    children.append(vite)
    print(json.dumps({'ui': 'http://127.0.0.1:5123', 'bridge': url,
                      'state': str(args.state), 'engineStarted': False, 'tasksSubmitted': False}), flush=True)
    while all(child.poll() is None for child in children):
        time.sleep(1)
except KeyboardInterrupt:
    pass
finally:
    for child in reversed(children):
        if child.poll() is None:
            if child is children[-1] and len(children) == 2:
                os.killpg(child.pid, signal.SIGTERM)
            else:
                child.terminate()
            try:
                child.wait(timeout=10)
            except subprocess.TimeoutExpired:
                if child is children[-1] and len(children) == 2:
                    os.killpg(child.pid, signal.SIGKILL)
                else:
                    child.kill()
                child.wait()
