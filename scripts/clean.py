#!/usr/bin/env python3
"""Remove listed build outputs; retain checks, durable test state and local evidence."""
from pathlib import Path
import shutil
ROOT=Path(__file__).resolve().parent.parent
for relative in ['dist','worker/dist','desktop/dist','desktop/src-tauri/target','desktop/src-tauri/resources/runtime','device/android/app/build','device/android/build','device/harmony/entry/build','lab/app/android/app/build','lab/app/android/build','lab/app/harmony/entry/build']:
 path=ROOT/relative
 if not path.resolve().is_relative_to(ROOT):raise SystemExit('Refusing clean path outside build root')
 if path.is_dir():shutil.rmtree(path)
print('Cleaned listed build outputs; source, checks, evidence, data and credentials preserved.')
