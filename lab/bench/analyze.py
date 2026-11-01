#!/usr/bin/env python3
"""Read exact exported sample evidence; never fill missing samples with successes."""
import argparse
import base64
from collections import Counter
import hashlib
import json
import math
from pathlib import Path


def distribution(values):
    ordered = sorted(values)
    if not ordered:
        return {'count': 0, 'p50Ms': None, 'p95Ms': None, 'minMs': None, 'maxMs': None}
    # Nearest-rank quantiles, with no interpolation across unobserved samples.
    return {'count': len(ordered), 'p50Ms': ordered[math.ceil(len(ordered) * .5) - 1],
            'p95Ms': ordered[math.ceil(len(ordered) * .95) - 1], 'minMs': ordered[0], 'maxMs': ordered[-1]}


def analyze(directory):
    directory = Path(directory)
    metadata = json.loads((directory / 'metadata.json').read_text())
    report_path = directory / 'report.json'
    report = json.loads(report_path.read_text())
    lifecycle = json.loads((directory / 'lifecycle.json').read_text())
    owned_run = lifecycle['lifecycle']['run']
    if (not report.get('sealedAt') or report['run']['runId'] != owned_run['runId']
            or report['run']['definitionHash'] != owned_run['definitionHash']
            or report['workspaceId'] != metadata['workspace']['workspaceId']):
        raise ValueError('benchmark report identity/seal does not match lifecycle')
    payload = base64.b64decode(report['sealedPayloadBase64'], validate=True)
    if hashlib.sha256(payload).hexdigest() != report['manifestHash']:
        raise ValueError('benchmark sealed report hash mismatch')
    sealed = json.loads(payload)
    if not isinstance(sealed, dict) or any(report.get(key) != value for key, value in sealed.items()):
        raise ValueError('benchmark report fields do not match sealed payload')
    selected = metadata['plan']
    manifest = {item['evidenceId']: item for item in report['evidenceManifest']}
    attempts = {item['attemptId']: item for item in report['attempts']}
    titles = {item['testId']: item['title'] for item in report['definition']['manifest']}
    samples = []
    identities = set()
    for exported in metadata['sampleEvidence']:
        raw = Path(exported['path']).read_bytes()
        item = manifest.get(exported['evidenceId'])
        if (not item or item.get('truncated') or item.get('availability') != 'available'
                or hashlib.sha256(raw).hexdigest() != exported['sha256'] or item['hash'] != exported['sha256']
                or len(raw) != int(item['size'])):
            raise ValueError('sample evidence bytes are absent/changed/truncated')
        sample = json.loads(raw)
        attempt = attempts[exported['attemptId']]
        if (sample.get('version') != selected['version'] or sample.get('metric') not in selected['metrics']
                or sample.get('deviceId') != attempt['deviceId']
                or titles[attempt['testId']] != 'bench.' + sample['metric']
                or exported['name'] != f"bench-v1/{sample['metric']}/{sample.get('phase')}/{sample.get('index')}.json"
                or not any(attachment.get('evidenceId') == exported['evidenceId'] and attachment.get('name') == exported['name']
                           for attachment in attempt.get('attachments', []))):
            raise ValueError('sample attribution is not the exact benchmark attempt/attachment')
        phase = sample.get('phase')
        limit = selected['warmup'] if phase == 'warmup' else selected['iterations']
        index = sample.get('index')
        if (phase not in ('warmup', 'measured') or not isinstance(index, int) or isinstance(index, bool)
                or not 0 <= index < limit or sample.get('status') not in ('passed', 'failed')
                or sample.get('clock') != 'node:perf_hooks.performance'):
            raise ValueError('sample plan/phase/index/clock is invalid')
        for name in ('startMs', 'operationMs', 'validationMs', 'timeOriginMs'):
            value = sample.get(name)
            if not isinstance(value, (int, float)) or isinstance(value, bool) or not math.isfinite(value) or value < 0:
                raise ValueError('sample has invalid monotonic timing')
        identity = sample['deviceId'], sample['metric'], phase, index
        if identity in identities:
            raise ValueError('duplicate benchmark sample; retries may not inflate this workload')
        identities.add(identity)
        samples.append({**sample, 'attemptId': exported['attemptId'], 'evidenceId': exported['evidenceId']})
    groups = []
    for device in metadata['devicesBefore']:
        for metric in selected['metrics']:
            rows = [row for row in samples if row['deviceId'] == device['deviceId'] and row['metric'] == metric]
            measured = [row for row in rows if row['phase'] == 'measured']
            passed = [row for row in measured if row['status'] == 'passed']
            failed = len(measured) - len(passed)
            relevant = [attempt for attempt in attempts.values() if attempt['deviceId'] == device['deviceId'] and
                        titles[attempt['testId']] == 'bench.' + metric]
            groups.append({'deviceId': device['deviceId'], 'metric': metric,
                           'planned': selected['iterations'], 'observed': len(measured), 'passed': len(passed), 'failed': failed,
                           'missing': selected['iterations'] - len(measured),
                           'failureRateAmongObserved': failed / len(measured) if measured else None,
                           'successfulOperationLatency': distribution([row['operationMs'] for row in passed]),
                           'allObservedOperationLatency': distribution([row['operationMs'] for row in measured]),
                           'validationLatency': distribution([row['validationMs'] for row in measured]),
                           'warmup': {'planned': selected['warmup'], 'observed': sum(row['phase'] == 'warmup' for row in rows),
                                      'failed': sum(row['phase'] == 'warmup' and row['status'] == 'failed' for row in rows)},
                           'attempts': [{'attemptId': item['attemptId'], 'verdict': item['verdict'],
                                         'lifecycle': item.get('lifecycle'), 'checks': item.get('checks', [])} for item in relevant]})
    native = []
    for item in report.get('nativeInputs', []):
        if item.get('operation') != 'act':
            continue
        result = item.get('execution', {}).get('act')
        native.append({'inputId': item['inputId'], 'attemptId': item.get('attemptId'), 'deviceId': item['deviceId'],
                       'sequence': item['sequence'], 'sessionId': item['sessionId'], 'settlement': item.get('settlement'),
                       'action': item.get('payload', {}).get('action'), 'createdAt': item.get('createdAt'),
                       'finishedAt': item.get('finishedAt'), 'nativeResult': result})
    stable = all(metadata['engineBefore'].get(key) == metadata['engineAfter'].get(key)
                 for key in ('runtimeId', 'payloadId', 'schemaHash'))
    return {'version': selected['version'], 'label': metadata['label'], 'plan': selected,
            'runId': owned_run['runId'], 'definitionHash': owned_run['definitionHash'],
            'reportSha256': hashlib.sha256(report_path.read_bytes()).hexdigest(), 'manifestHash': report.get('manifestHash'),
            'verdict': report['run']['verdict'], 'routeLifecycle': lifecycle['lifecycle']['state'],
            'engineStableDuringRun': stable, 'engineBefore': metadata['engineBefore'],
            'nativeIdentity': metadata.get('nativeIdentity'), 'nativeBuildProof': metadata['nativeBuildProof'],
            'targetAppId': metadata['targetAppId'],
            'appPackages': metadata['appPackages'], 'attributionReceipts': metadata['attributionReceipts'],
            'devices': metadata['devicesBefore'], 'benchmarkSource': metadata['benchmarkSource'],
            'entrySource': metadata['entrySource'], 'labHelper': metadata['labHelper'],
            'timingBoundary': metadata['timingBoundary'], 'quantiles': 'nearest-rank',
            'engineIngressLatencyMeasured': False, 'compactTreeEndpointMeasured': False,
            'groups': groups, 'samples': samples, 'nativeActionsIncludingSetup': native,
            'limits': ['Author SDK round trip includes Worker/Engine/transport and synchronous persistence. It is not Engine-ingress-only timing.',
                       'Public projection=tree is measured; no separate compact/subtree observation endpoint is claimed.',
                       'Native phase timings are device-produced values, listed separately including setup; missing values stay missing.',
                       'Package/build/installation attribution requires reviewing the linked original receipts.',
                       'Repeated actions in one attempt are not 1000 independent suite executions or a statistical flakiness guarantee.']}


def compare(before, after):
    reasons = []
    for key in ('version', 'plan', 'timingBoundary', 'targetAppId'):
        if before[key] != after[key]:
            reasons.append(key + ' differs')
    for key in ('benchmarkSource', 'entrySource', 'labHelper'):
        if before[key]['sha256'] != after[key]['sha256']:
            reasons.append(key + ' differs')
    if [item['sha256'] for item in before['appPackages']] != [item['sha256'] for item in after['appPackages']]:
        reasons.append('target App packages differ')
    facts = ('deviceId', 'platformIdentityRef', 'platform', 'kind', 'osVersion', 'architectures')
    if [{key: item.get(key) for key in facts} for item in before['devices']] != [{key: item.get(key) for key in facts} for item in after['devices']]:
        reasons.append('device/OS/architecture differs')
    for name, summary in (('before', before), ('after', after)):
        if (not summary['engineStableDuringRun'] or summary['routeLifecycle'] != 'closed'
                or summary['verdict'].get('exitCode') != 0):
            reasons.append(name + ' run/engine/cleanup incomplete')
        if any(group['missing'] or group['failed'] or group['warmup']['failed'] or
               group['warmup']['observed'] != group['warmup']['planned'] for group in summary['groups']):
            reasons.append(name + ' contains failed/missing samples')
        if not summary.get('nativeIdentity'):
            reasons.append(name + ' native build identity missing')
    ratios = []
    if not reasons:
        after_groups = {(group['deviceId'], group['metric']): group for group in after['groups']}
        for group in before['groups']:
            other = after_groups[group['deviceId'], group['metric']]
            ratios.append({'deviceId': group['deviceId'], 'metric': group['metric'],
                           'before': group['successfulOperationLatency'], 'after': other['successfulOperationLatency'],
                           'beforeOverAfterP50': group['successfulOperationLatency']['p50Ms'] / other['successfulOperationLatency']['p50Ms']
                           if other['successfulOperationLatency']['p50Ms'] else None})
    return {'comparable': not reasons, 'reasons': reasons, 'ratios': ratios,
            'scope': 'SDK end-to-end samples; not Engine-only latency or a comparison with Appium/Maestro'}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('directory', type=Path)
    parser.add_argument('--compare', type=Path, help='second benchmark result directory')
    args = parser.parse_args()
    value = analyze(args.directory)
    if args.compare:
        value = compare(value, analyze(args.compare))
    print(json.dumps(value, indent=2, allow_nan=False))


if __name__ == '__main__':
    main()
