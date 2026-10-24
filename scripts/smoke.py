#!/usr/bin/env python3
"""Run isolated Go integration checks; no test platform or fake mode ships in Vilox.

Uses the actual Engine UDS API and Node author runtime with internal Android
test doubles. This is not physical-device acceptance.
"""
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
result = subprocess.run(['go', 'test', './cmd/vilox', '-run', '^(TestBlackBoxEngineWorkerAndFencing|TestProgramExecUsesScopedRevocableCredential)$', '-count=1', '-v'], cwd=ROOT / 'engine')
sys.exit(result.returncode)
