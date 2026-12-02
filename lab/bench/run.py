#!/usr/bin/env python3
"""Freeze one explicit benchmark plan and run it through lab/run.py."""
import argparse
import base64
import hashlib
import importlib.util
import json
import math
from pathlib import Path
import subprocess
import sys
import uuid

DIRECTORY = Path(__file__).resolve().parent
LAB = DIRECTORY.parent
METRICS = ('tap', 'type20', 'visible', 'tree')


def load_module(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


runner = load_module('vilox_lab_run', LAB / 'run.py')


def write_receipt(path, receipt):
    temporary = path.with_name(path.name + '.next')
    with temporary.open('w', encoding='utf-8') as output:
        json.dump(receipt, output, indent=2)
        output.write('\n')
    temporary.replace(path)


def file_proof(path):
    path = path.resolve(strict=True)
    digest = hashlib.sha256()
    size = 0
    with path.open('rb') as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b''):
            digest.update(chunk)
            size += len(chunk)
    return {'path': str(path), 'sha256': digest.hexdigest(), 'bytes': size}


def plan(iterations, warmup, timeout, metrics):
    for value, minimum in ((iterations, 1), (warmup, 0), (timeout, 1)):
        if not isinstance(value, int) or isinstance(value, bool) or not minimum <= value <= 9007199254740991:
            raise ValueError('benchmark counts/timeouts must be explicit safe integers')
    if iterations + warmup > 9007199254740991 or timeout > 86400000:
        raise ValueError('benchmark plan exceeds the author runtime integer/timeout contract')
    if not metrics or len(set(metrics)) != len(metrics) or set(metrics) - set(METRICS):
        raise ValueError('select each actual metric exactly once')
    return {'version': 'vilox-native-bench-1', 'iterations': iterations, 'warmup': warmup,
            'caseTimeoutMs': timeout, 'metrics': list(metrics)}


def entry_source(frozen_plan):
    declarations = '\n'.join(
        f"test('bench.{metric}', {{ requires: {{ ready: 'ui', correctness: 'value' }}, retry: 0, "
        f"timeoutMs: plan.caseTimeoutMs }}, context => runMetric(context, plan, '{metric}'));"
        .replace("correctness: 'value'", "correctness: 'ui'" if metric == 'visible' else "correctness: 'value'")
        for metric in frozen_plan['metrics'])
    return ("import { test } from '@vilox/test';\n"
            "import { runMetric, type Plan } from '../../native';\n"
            f"const plan: Plan = {json.dumps(frozen_plan, separators=(',', ':'))};\n" + declarations + '\n')


def export_samples(engine, report, output):
    manifest = {item['evidenceId']: item for item in report['evidenceManifest']}
    exported = []
    for attempt in report['attempts']:
        for attachment in attempt.get('attachments', []):
            if not attachment.get('name', '').startswith('bench-v1/'):
                continue
            evidence_id = attachment['evidenceId']
            item = manifest.get(evidence_id)
            if (not item or item['workspaceId'] != engine.workspace or item['availability'] != 'available'
                    or item['truncated'] or attachment['contentType'] != 'application/json'):
                raise ValueError('benchmark sample evidence unavailable/truncated: ' + evidence_id)
            value = engine.call('evidence.read', {'evidenceId': evidence_id})
            raw = base64.b64decode(value['base64'], validate=True)
            if (value.get('item') != item or len(raw) != int(item['size'])
                    or hashlib.sha256(raw).hexdigest() != item['hash']):
                raise ValueError('benchmark sample hash/metadata mismatch: ' + evidence_id)
            path = output / (evidence_id + '.json')
            path.write_bytes(raw)
            exported.append({'attemptId': attempt['attemptId'], 'name': attachment['name'],
                             'evidenceId': evidence_id, 'sha256': item['hash'], 'path': str(path)})
    return exported


def run_command(args, entry, output):
    return [sys.executable, str(LAB / 'run.py'),
            '--engine-socket', args.engine_socket, '--workspace', args.workspace,
            '--device', args.device, '--entry-point', str(entry.relative_to(LAB)),
            '--output', str(output), '--deadline-seconds', str(args.deadline_seconds)]


def execute(args, engine=None, command=subprocess.run):
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=False)
    engine = engine or runner.Engine(args.engine_socket, args.workspace)
    selected = plan(args.iterations, args.warmup, args.case_timeout_ms, args.metric)
    workspaces = engine.call('workspace.list', {})
    workspace = next((item for item in workspaces if item.get('workspaceId') == engine.workspace), None)
    if not workspace or Path(workspace['root']).resolve() != LAB:
        raise ValueError('benchmark workspace root must be the exact lab directory (not lab/tests)')
    if any(workspace.get('apps', {}).get(platform) != 'dev.vilox.lab' for platform in ('android', 'ios', 'harmony')):
        raise ValueError('benchmark workspace must name the same dev.vilox.lab app on all platforms')
    device_ids = [args.device]
    devices = []
    for device_id in device_ids:
        device = engine.call('device.diagnostics', {'deviceId': device_id})
        if (device.get('deviceId') != device_id or device.get('fenced') is not False
                or device.get('readiness', {}).get('program', {}).get('status') != 'ready'):
            raise ValueError('selected benchmark device is fenced/not program-ready: ' + device_id)
        devices.append(device)
    # Files identify the supplied build/materials. The original installation and
    # native preparation receipts remain separate evidence, never inferred here.
    native_identity = json.loads(args.native_proof.read_text()).get('identity')
    if (not isinstance(native_identity, dict) or any(not isinstance(native_identity.get(key), str)
            or len(native_identity[key]) != 64 or any(character not in '0123456789abcdef' for character in native_identity[key])
            for key in ('sourceHash', 'schemaHash'))):
        raise ValueError('native build proof requires identity.sourceHash/schemaHash SHA256 values')
    metadata = {'label': args.label, 'plan': selected, 'workspace': workspace, 'devicesBefore': devices,
                'engineBefore': engine.call('engine.status', {}),
                'cliFile': file_proof(args.cli), 'nativeBuildProof': file_proof(args.native_proof),
                'nativeIdentity': native_identity, 'targetAppId': 'dev.vilox.lab',
                'appPackages': [file_proof(args.app_package)],
                'attributionReceipts': [file_proof(path) for path in args.attribution_receipt],
                'deviceInputPath': 'SDK -> Engine -> native Act; no direct native requests',
                'timingBoundary': 'author monotonic SDK invocation through returned result; excludes later validation and attachment',
                'engineIngressLatencyMeasured': False, 'compactTreeEndpointMeasured': False}
    write_receipt(output / 'metadata.json', metadata)
    generated = DIRECTORY / '.checks' / uuid.uuid4().hex
    generated.mkdir(parents=True)
    entry = generated / 'native.vilox.ts'
    entry.write_text(entry_source(selected), encoding='utf-8')
    metadata['entrySource'] = file_proof(entry)
    metadata['benchmarkSource'] = file_proof(DIRECTORY / 'native.ts')
    metadata['labHelper'] = file_proof(LAB / 'tests' / 'lab.ts')
    metadata['driverSource'] = file_proof(Path(__file__))
    metadata['runDriverSource'] = file_proof(LAB / 'run.py')
    metadata['analyzerSource'] = file_proof(DIRECTORY / 'analyze.py')
    write_receipt(output / 'metadata.json', metadata)

    run_output = output / 'run.json'
    completed = command(run_command(args, entry, run_output), check=False)
    if completed.returncode not in (0, 1) or not run_output.exists():
        raise ValueError('lab/run.py did not produce a completed run result')
    run_result = json.loads(run_output.read_text())
    run_id, definition = run_result.get('runId'), run_result.get('definitionHash')
    verdict = run_result.get('verdict')
    if (not isinstance(run_id, str) or not run_id or not isinstance(definition, str) or not definition
            or not isinstance(verdict, dict)):
        raise ValueError('lab/run.py returned an invalid run result')
    report = engine.call('report.get', {'runId': run_id})
    if (not report.get('sealedAt') or report.get('run', {}).get('runId') != run_id
            or report.get('run', {}).get('definitionHash') != definition
            or report.get('run', {}).get('verdict') != verdict or report.get('workspaceId') != engine.workspace):
        raise ValueError('benchmark report is not the exact sealed owned run')
    write_receipt(output / 'report.json', report)
    write_receipt(output / 'lifecycle.json', {'lifecycle': {
        'state': 'closed', 'run': {'runId': run_id, 'definitionHash': definition}}})
    evidence_directory = output / 'samples'
    evidence_directory.mkdir()
    metadata['sampleEvidence'] = export_samples(engine, report, evidence_directory)
    metadata['devicesAfter'] = [engine.call('device.diagnostics', {'deviceId': device_id}) for device_id in device_ids]
    metadata['engineAfter'] = engine.call('engine.status', {})
    write_receipt(output / 'metadata.json', metadata)
    analyze = load_module('vilox_bench_analyze', DIRECTORY / 'analyze.py')
    write_receipt(output / 'summary.json', analyze.analyze(output))
    return completed.returncode


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for flag in ('engine-socket', 'workspace', 'label'):
        parser.add_argument('--' + flag, required=True)
    parser.add_argument('--device', required=True, help='one exact device per invocation; never auto-selects another device')
    parser.add_argument('--metric', action='append', choices=METRICS, required=True)
    parser.add_argument('--iterations', type=int, required=True)
    parser.add_argument('--warmup', type=int, required=True)
    parser.add_argument('--case-timeout-ms', type=int, required=True)
    for flag in ('cli', 'native-proof'):
        parser.add_argument('--' + flag, type=Path, required=True)
    parser.add_argument('--app-package', type=Path, required=True)
    parser.add_argument('--attribution-receipt', type=Path, action='append', required=True,
                        help='original installation receipts; supplied file hashes do not prove installation')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--deadline-seconds', type=float, default=3600)
    args = parser.parse_args()
    if not math.isfinite(args.deadline_seconds) or args.deadline_seconds <= 0:
        parser.error('--deadline-seconds must be positive')
    if not args.label.strip():
        parser.error('select a nonempty label')
    try:
        return execute(args)
    except (ValueError, runner.RPCError, RuntimeError, OSError, subprocess.SubprocessError) as error:
        parser.exit(1, str(error) + '\n')


if __name__ == '__main__':
    raise SystemExit(main())
