#!/usr/bin/env python3
"""Bind real closed replay exports to an existing AST migration; never run legacy code."""
import argparse
import hashlib
import json
from pathlib import Path
from urllib.parse import parse_qs, urlsplit


def sha(data):
    return hashlib.sha256(data).hexdigest()


def load(path):
    raw = path.read_bytes()
    return json.loads(raw), sha(raw)


def canonical(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':')).encode()


def key(file, test):
    return test['platform'] + '/' + file['output'] + ':' + test['registration']


def select_entry(archive, binding, rewriter):
    if archive.get('version') != 1 or not isinstance(archive.get('entries'), list):
        raise ValueError('NETWORK_REPLAY_ARCHIVE_REQUIRED')
    entries = [entry for entry in archive['entries'] if entry.get('sourceFlowId') == binding['sourceFlowId']]
    if len(entries) != 1:
        raise ValueError('EXACT_SOURCE_FLOW_REQUIRED')
    entry = entries[0]
    required = {'method', 'url', 'requestBodySHA256', 'response', 'sourceFlowId', 'sourceBindingId', 'evidenceRefs'}
    if not required.issubset(entry) or not entry['sourceBindingId'] or not entry['evidenceRefs']:
        raise ValueError('CAPTURE_PROVENANCE_REQUIRED')
    url = urlsplit(entry['url'])
    match = rewriter.get('match')
    if not match or url.hostname != match['host'] or url.path != match['path']:
        raise ValueError('LEGACY_RESPONSE_ENDPOINT_MISMATCH')
    query = parse_qs(url.query, keep_blank_values=True)
    if any(query.get(name) != values for name, values in match.get('query', {}).items()):
        raise ValueError('LEGACY_RESPONSE_QUERY_MISMATCH')
    if not isinstance(entry['response'], dict) or 'status' not in entry['response']:
        raise ValueError('CAPTURED_RESPONSE_STATUS_REQUIRED')
    # Keep canonical response bytes/headers/trailers exactly. This tool never
    # turns a final JSON fixture into invented 200/grpc-status:0 metadata.
    return entry


def bind(migration_path, captures_path, output, previous_path=None):
    report, report_hash = load(migration_path)
    if report.get('format') != 'vilox.gradation-air-import/v1':
        raise ValueError('CANONICAL_AST_MIGRATION_REQUIRED')
    supplied = {'bindings': []}
    if captures_path:
        supplied, _ = load(captures_path)
    bindings = supplied['bindings']
    if not isinstance(bindings, list):
        raise ValueError('EXPLICIT_CAPTURE_BINDINGS_REQUIRED')
    by_key = {}
    for binding in bindings:
        identity = binding['caseKey']
        if identity in by_key:
            raise ValueError('DUPLICATE_CASE_BINDING: ' + identity)
        by_key[identity] = binding
    previous = {}
    if previous_path:
        prior, _ = load(previous_path)
        previous = {row['caseKey']: row for row in prior['cases']}
    rows, used = [], set()
    selected = []
    for file in report['files']:
        original = migration_path.parent / file['original']
        original_bytes = original.read_bytes()
        if sha(original_bytes) != file['sha256']:
            raise ValueError('ORIGINAL_SOURCE_HASH_MISMATCH')
        for test in file['tests']:
            identity = key(file, test)
            if test['platform'] not in ('android', 'ios'):
                raise ValueError('EXPLICIT_ORIGINAL_PLATFORM_REQUIRED')
            if any(row['caseKey'] == identity for row in rows):
                raise ValueError('AMBIGUOUS_ORIGINAL_REGISTRATION')
            revision = sha(canonical(test))
            prior = previous.get(identity)
            row = {'caseKey': identity, 'platform': test['platform'], 'registrationFile': file['output'],
                   'registration': test['registration'], 'source': {'path': file['file'], 'sha256': file['sha256'],
                   'line': test['line'], 'endLine': test['endLine']}, 'sourceRevision': revision,
                   'incrementalState': 'new' if not prior else 'unchanged' if prior['sourceRevision'] == revision else 'changed',
                   'expectations': test['expectations'], 'parameters': test['parameters'],
                   'responseRewriters': test.get('responseRewriters', []), 'reviewRequired': True,
                   'status': 'capture_required', 'pending': ['Original UI/waits/fixtures and business assertions require explicit review.']}
            if identity not in by_key:
                for rewrite in row['responseRewriters']:
                    row['pending'].append('Real closed capture required: ' + rewrite['endpoint'])
                    if rewrite['responseMode'] == 'merge':
                        row['pending'].append('Original incoming body before jsonmerge is required; known overlay is not a final response.')
                    else:
                        row['pending'].append('Original gRPC frame/compression/headers/terminal metadata required; protobuf Parse reused an existing message.')
            else:
                binding = by_key[identity]
                used.add(identity)
                if binding['sourceRevision'] != revision:
                    raise ValueError('CAPTURE_BINDING_SOURCE_REVISION_MISMATCH: ' + identity)
                if len(row['responseRewriters']) != 1:
                    raise ValueError('EXPLICIT_SINGLE_REWRITER_REQUIRED: ' + identity)
                archive_path = Path(binding['archive'])
                if not archive_path.is_absolute():
                    archive_path = captures_path.parent / archive_path
                archive, archive_hash = load(archive_path)
                if archive_hash != binding['archiveSha256']:
                    raise ValueError('CAPTURE_ARCHIVE_HASH_MISMATCH: ' + identity)
                entry = select_entry(archive, binding, row['responseRewriters'][0])
                asset = 'capture-' + sha(identity.encode())[:20] + '.json'
                row.update(status='capture_bound_review_required', replayAsset=asset,
                           capture={'archiveSha256': archive_hash, 'sourceFlowId': entry['sourceFlowId'],
                                    'sourceBindingId': entry['sourceBindingId'], 'evidenceRefs': entry['evidenceRefs']})
                row['pending'].append('Captured response is available; equivalence to the original rewrite and expected business behavior remains unaccepted.')
                selected.append((asset, {'version': 1, 'entries': [entry]}))
            rows.append(row)
    unknown = set(by_key) - used
    if unknown:
        raise ValueError('CAPTURE_BINDING_CASE_NOT_IN_MIGRATION: ' + ','.join(sorted(unknown)))
    result = {'format': 'vilox.bilibili-migration-capture-bindings/v1',
              'migration': {'path': str(migration_path), 'sha256': report_hash}, 'cases': rows,
              'removedCaseKeys': sorted(set(previous) - {row['caseKey'] for row in rows}),
              'reviewRequired': True, 'runtimeAcceptance': False, 'legacyCodeExecuted': False,
              'rules': 'No placeholder success, inferred Harmony support, invented response metadata, or automatic review-gate removal.'}
    output.mkdir(parents=False)
    for asset, value in selected:
        (output / asset).write_bytes(canonical(value) + b'\n')
    (output / 'bindings.json').write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
    # Companion data for the existing TS drafts; not an empty generated test.
    (output / 'legacy-network-bindings.ts').write_text('export const legacyNetworkBindings = ' + json.dumps(rows, ensure_ascii=False, indent=2) + ' as const;\n')
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--migration', required=True, type=Path)
    parser.add_argument('--captures', type=Path, help='explicit caseKey/sourceRevision/archive SHA/sourceFlowId joins')
    parser.add_argument('--previous', type=Path, help='prior bindings.json for incremental source/expectation changes')
    parser.add_argument('--output', required=True, type=Path, help='new output directory; existing assets are never overwritten')
    args = parser.parse_args()
    result = bind(args.migration.resolve(), args.captures.resolve() if args.captures else None,
                  args.output.resolve(), args.previous.resolve() if args.previous else None)
    print(json.dumps({'cases': len(result['cases']), 'captureBound': sum('replayAsset' in row for row in result['cases']),
                      'reviewRequired': True, 'runtimeAcceptance': False}))
    raise SystemExit(65)


if __name__ == '__main__':
    main()
