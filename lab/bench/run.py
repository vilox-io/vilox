#!/usr/bin/env python3
"""Freeze one explicit benchmark plan and run it through Lab's owned lifecycle."""
import argparse
import base64
import hashlib
import importlib.util
import json
import math
from pathlib import Path
import signal
import uuid

DIRECTORY = Path(__file__).resolve().parent
LAB = DIRECTORY.parent
METRICS = ('tap', 'type20', 'visible', 'tree')


def load_module(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


prepare = load_module('vilox_lab_prepare', LAB / 'prepare.py')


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


def execute(args, engine):
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=False)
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
    prepare.write_receipt(output / 'metadata.json', metadata)
    generated = DIRECTORY / '.checks' / uuid.uuid4().hex
    generated.mkdir(parents=True)
    entry = generated / 'native.vilox.ts'
    entry.write_text(entry_source(selected), encoding='utf-8')
    metadata['entrySource'] = file_proof(entry)
    metadata['benchmarkSource'] = file_proof(DIRECTORY / 'native.ts')
    metadata['labHelper'] = file_proof(LAB / 'tests' / 'lab.ts')
    metadata['driverSource'] = file_proof(Path(__file__))
    metadata['routeDriverSource'] = file_proof(LAB / 'prepare.py')
    metadata['analyzerSource'] = file_proof(DIRECTORY / 'analyze.py')
    prepare.write_receipt(output / 'metadata.json', metadata)

    def consume(path, config, receipt):
        config['nativeBenchmark'] = selected
        config['app'] = {'android': {'id': 'dev.vilox.lab'}, 'ios': {'id': 'dev.vilox.lab'},
                         'harmony': {'id': 'dev.vilox.lab', 'abilityName': 'EntryAbility',
                                     'launchType': 'singleton', 'webviewPort': 9222}}
        config['run'] = {'retry': {'max': 0}}
        prepare.write_receipt(path, receipt)
        return prepare.collect_and_run(engine, [str(entry.relative_to(LAB))], device_ids, path, config, receipt)

    receipt_path = output / 'lifecycle.json'
    exit_code = prepare.prepared(engine, args.host_origin, device_ids,
                                prepare.assignments(args.lan_origin, prepare.lan_origin),
                                prepare.assignments(args.device_port, int), receipt_path, consume,
                                settle_timeout=args.settle_timeout)
    receipt = json.loads(receipt_path.read_text())
    run_id = receipt['lifecycle']['run']['runId']
    report = engine.call('report.get', {'runId': run_id})
    if (not report.get('sealedAt') or report.get('run', {}).get('runId') != run_id
            or report.get('workspaceId') != engine.workspace):
        raise ValueError('benchmark report is not the exact sealed owned run')
    prepare.write_receipt(output / 'report.json', report)
    evidence_directory = output / 'samples'
    evidence_directory.mkdir()
    metadata['sampleEvidence'] = export_samples(engine, report, evidence_directory)
    metadata['devicesAfter'] = [engine.call('device.diagnostics', {'deviceId': device_id}) for device_id in device_ids]
    metadata['engineAfter'] = engine.call('engine.status', {})
    prepare.write_receipt(output / 'metadata.json', metadata)
    analyze = load_module('vilox_bench_analyze', DIRECTORY / 'analyze.py')
    prepare.write_receipt(output / 'summary.json', analyze.analyze(output))
    return exit_code


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for flag in ('engine-socket', 'workspace', 'host-origin', 'label'):
        parser.add_argument('--' + flag, required=True)
    parser.add_argument('--device', required=True, help='one exact device per invocation; never auto-selects another device')
    parser.add_argument('--lan-origin', action='append', default=[], metavar='DEVICE_ID=ORIGIN|auto')
    parser.add_argument('--device-port', action='append', default=[], metavar='DEVICE_ID=PORT')
    parser.add_argument('--metric', action='append', choices=METRICS, required=True)
    parser.add_argument('--iterations', type=int, required=True)
    parser.add_argument('--warmup', type=int, required=True)
    parser.add_argument('--case-timeout-ms', type=int, required=True)
    for flag in ('cli', 'native-proof'):
        parser.add_argument('--' + flag, type=Path, required=True)
    parser.add_argument('--app-package', type=Path, required=True)
    parser.add_argument('--attribution-receipt', type=Path, action='append', required=True,
                        help='original preparation/install receipts; supplied file hashes do not prove installation')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--settle-timeout', type=float, default=30)
    args = parser.parse_args()
    if not math.isfinite(args.settle_timeout) or args.settle_timeout <= 0:
        parser.error('--settle-timeout must be positive')
    if not args.label.strip():
        parser.error('select a nonempty label')
    def interrupted(_signum, _frame):
        raise InterruptedError('BENCH_CANCELLED')
    previous = signal.signal(signal.SIGTERM, interrupted)
    try:
        return execute(args, prepare.Engine(args.engine_socket, args.workspace))
    except (ValueError, prepare.RPCError, RuntimeError, OSError) as error:
        parser.exit(1, str(error) + '\n')
    finally:
        signal.signal(signal.SIGTERM, previous)


if __name__ == '__main__':
    raise SystemExit(main())
