"""Run one official single-app AndroidWorld task with MTest and its evaluator.

The AndroidWorld checkout and Python environment stay outside the MTest repo.
This is a smoke result, not an AndroidWorld suite score.
"""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import time


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument('--android-world-root', type=Path, required=True)
    parser.add_argument('--mtest-home', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--serial', default='emulator-5554')
    parser.add_argument('--task', default='ClockStopWatchRunning')
    args = parser.parse_args()
    if args.serial != 'emulator-5554':
        parser.error('this smoke is bound to the AndroidWorld AVD at emulator-5554')
    root = args.android_world_root.resolve()
    sys.path.insert(0, str(root))
    from android_world import registry, suite_utils
    from android_world.env import adb_utils, env_launcher

    adb = Path.home() / 'Android/sdk/platform-tools/adb'
    if not adb.is_file():
        parser.error(f'ADB not found: {adb}')
    def adb_call(*parts: str) -> str:
        return subprocess.check_output([str(adb), '-s', args.serial, *parts], text=True).strip()

    if 'package:dev.mtest.helper' not in adb_call('shell', 'pm', 'list', 'packages', 'dev.mtest.helper'):
        parser.error('MTest Device Helper must be installed and approved on the benchmark emulator')
    original_services = adb_call('shell', 'settings', 'get', 'secure', 'enabled_accessibility_services')
    helper_component = 'dev.mtest.helper/dev.mtest.helper.TreeService'
    if helper_component not in original_services:
        parser.error('Enable MTest Device Helper through emulator Accessibility settings before benchmarking')
    checkout = subprocess.check_output(['git', '-C', str(root), 'rev-parse', 'HEAD'], text=True).strip()
    result = {'task': args.task, 'androidWorldCommit': checkout,
              'python': sys.version.split()[0], 'serial': args.serial, 'seed': 30,
              'nTaskCombinations': 1, 'officialRewardBefore': None,
              'officialRewardAfter': None, 'officialScore': None, 'mtest': None,
              'observationSetup': 'MTest helper during execution; AndroidWorld forwarder during scoring',
              'error': None}
    env = None
    task = None
    started = time.monotonic()
    try:
        env = env_launcher.load_and_setup_env(console_port=5554, emulator_setup=False,
                                              adb_path=str(adb))
        task_registry = registry.TaskRegistry().get_registry(registry.TaskRegistry.ANDROID_WORLD_FAMILY)
        suite = suite_utils.create_suite(task_registry, n_task_combinations=1, seed=30,
                                         tasks=[args.task], env=env)
        task = suite[args.task][0]
        if len(task.app_names) != 1:
            raise ValueError(f'{args.task} needs {len(task.app_names)} apps; this runner supports one app')
        activity = adb_utils.get_adb_activity(task.app_names[0])
        if not activity:
            raise ValueError(f'No AndroidWorld activity mapping for {task.app_names[0]}')
        app_id = adb_utils.extract_package_name(activity)
        result['appId'] = app_id
        task.initialize_task(env)
        result['goal'] = task.goal
        result['officialRewardBefore'] = task.is_successful(env)
        # AndroidWorld's initialization owns its forwarder and resets the helper.
        # Rebind the already-approved service without opening its instructional
        # Activity, which would otherwise remain underneath the target App.
        # Running both services together wedged moving Clock UI reads.
        adb_call('shell', 'am', 'force-stop', 'dev.mtest.helper')
        adb_call('shell', 'settings', 'put', 'secure', 'accessibility_enabled', '1')
        adb_call('shell', 'settings', 'put', 'secure', 'enabled_accessibility_services',
                 helper_component)
        expected_text = {'ClockStopWatchRunning': 'Pause', 'ClockStopWatchPausedVerify': 'Start'}.get(args.task)
        if args.task == 'ClockTimerEntry':
            expected_text = f"{task.params['hours']:02d}h {task.params['minutes']:02d}m {task.params['seconds']:02d}s"
        runner = Path(__file__).with_name('androidworld-mtest-case.mjs')
        completed = subprocess.run(
            ['node', str(runner), args.task, task.goal, str(args.mtest_home.resolve()), args.serial, app_id,
             expected_text or ''],
            cwd=Path(__file__).resolve().parent.parent, text=True, capture_output=True,
            timeout=900, check=False, env=os.environ.copy(),
        )
        result['mtestExitCode'] = completed.returncode
        result['mtestStderr'] = completed.stderr[-4000:]
        for line in reversed(completed.stdout.splitlines()):
            try:
                result['mtest'] = json.loads(line)
                break
            except json.JSONDecodeError:
                continue
        adb_call('shell', 'settings', 'put', 'secure', 'enabled_accessibility_services',
                 'com.google.androidenv.accessibilityforwarder/com.google.androidenv.accessibilityforwarder.AccessibilityForwarder')
        env.controller.refresh_env()
        result['officialRewardAfter'] = task.is_successful(env)
        # AndroidWorld counts reward only when the agent completed its episode.
        result['officialScore'] = result['officialRewardAfter'] if result['mtest'] and result['mtest']['status'] == 'completed' else 0.0
        if completed.returncode:
            result['error'] = f'MTest runner exited with code {completed.returncode}'
    except Exception as exc:
        result['error'] = f'{type(exc).__name__}: {exc}'
    finally:
        result['elapsedSeconds'] = round(time.monotonic() - started, 2)
        if task and task.initialized:
            try:
                task.tear_down(env)
            except Exception as exc:
                result['tearDownError'] = f'{type(exc).__name__}: {exc}'
        if env:
            env.close()
        try:
            adb_call('shell', 'settings', 'put', 'secure', 'enabled_accessibility_services', original_services)
        except Exception as exc:
            result['accessibilityRestoreError'] = f'{type(exc).__name__}: {exc}'
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
        print(json.dumps(result, ensure_ascii=False))
    return 0 if result['officialScore'] == 1.0 and not result['error'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
