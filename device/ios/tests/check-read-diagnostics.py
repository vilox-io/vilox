#!/usr/bin/env python3
"""Run production candidate/response catch boundaries without XCTest or device I/O."""
from pathlib import Path
import re
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
IOS = HERE.parent
executor = (IOS / 'Runner/NativeExecutor.swift').read_text()
candidate = '    func candidate(fields:' + executor.split('    func candidate(fields:', 1)[1].split('    func observe(', 1)[0]
fixture = (HERE / 'native-read-diagnostics.swift').read_text().replace('// PRODUCTION_CANDIDATE', candidate)
with tempfile.TemporaryDirectory(prefix='vilox-read-diagnostics-') as directory:
    root = Path(directory)
    source = root / 'checks.swift'
    source.write_text(fixture)
    binary = root / 'checks'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', '-parse-as-library',
                    str(IOS / 'Runner/NativeReadError.swift'), str(source), '-o', str(binary)], check=True)
    result = subprocess.run([str(binary)], capture_output=True, text=True, check=True)
    assert 'SECRET' not in result.stdout + result.stderr, result
    lines = [line.split('event=read_failure ', 1)[1] for line in result.stderr.splitlines()
             if 'event=read_failure ' in line]
    pattern = r'requestId=(\S*) method=(observe|candidate|app-context) stage=(native-call|response-body|encoding) domain=(native|cocoa|posix|osstatus|url|observation|other) code=(-?\d+)'
    parsed = []
    for line in lines:
        match = re.fullmatch(pattern, line)
        assert match, line
        parsed.append(match.groups())
    def events(trace):
        return [event[1:] for event in parsed if event[0] == trace]
    assert events('native-error')[0] == ('candidate', 'native-call', 'native', '1')
    assert events('capture-changed')[0] == ('candidate', 'native-call', 'native', '2')
    for trace in ['native-error', 'capture-changed', 'unknown-native']:
        assert len(events(trace)) == 2
        assert events(trace)[1][:3] == ('candidate', 'response-body', 'observation')
    assert events('unknown-native')[0] == ('candidate', 'native-call', 'other', '913')
    assert events('post-candidate') == [('candidate', 'response-body', 'other', '73')]
    assert events('cocoa') == [('observe', 'response-body', 'cocoa', '257')]
    assert events('posix') == [('app-context', 'response-body', 'posix', '1')]
    assert events('osstatus') == [('observe', 'response-body', 'osstatus', '-60007')]
    assert events('url') == [('observe', 'response-body', 'url', '-1001')]
    assert events('') == [('candidate', 'response-body', 'other', '74')]
    assert not events('successful-read')
    assert len(parsed) == 12, parsed
    print(result.stdout.strip())
    print('Production native-call vs post-candidate failure diagnostics: 12 controlled events; secrets absent')
