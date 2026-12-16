#!/usr/bin/env python3
"""Hash authoritative source without local evidence or caches.

A Git checkout uses the index, working tree and Git ignore rules. A frozen
release snapshot has no .git and uses the explicit source scope and filters.
"""
from pathlib import Path
import hashlib
import json
import os
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
SOURCE_ROOTS = (
    '.codex-plugin', '.github', 'contracts', 'studio', 'device', 'docs',
    'engine', 'extensions', 'lab', 'packaging', 'scripts', 'sdk', 'skills', 'third_party', 'worker',
)
ROOT_FILES = (
    '.gitignore', '.mcp.json', 'CHANGELOG.md', 'CONTRIBUTING.md', 'go.mod', 'go.sum', 'LICENSE',
    'Makefile', 'NOTICE', 'README.md', 'README.zh-CN.md', 'SECURITY.md',
)
IGNORED = {
    'node_modules', '.toolchains', '.checks', 'dist', 'target', 'build',
    '.gradle', '.idea', '.kotlin', '.hvigor', '.build', '.cxx', 'oh_modules', '__pycache__', '.git', '.vilox', 'runs',
    'DerivedData', '.playwright-cli', '.state', '.swiftpm',
}
GENERATED_DIRS = {
    'third_party/scrcpy/source',
    'studio/output',
    'lab/tests/local',
}
IGNORED_FILES = {'source.tar.gz', 'local.properties', '.DS_Store', '__vilox_draft__.vilox.ts'}
IGNORED_PATHS = {
    'device/android/signing.properties',
    'engine/vilox',
    'engine/vilox-engine',
    'lab/app/ios/ViloxLab.xcodeproj/project.pbxproj',
    'lab/app/ios/ViloxLab.xcodeproj/project.xcworkspace/contents.xcworkspacedata',
    'lab/server/server',
}
IGNORED_SUFFIXES = (
    '.pyc', '.log', '.xcuserstate', '.apk', '.hap', '.ipa', '.dmg',
    '.jks', '.keystore', '.p12', '.pem', '.key', '.mobileprovision', '.provisionprofile',
)


def _normalize_root(root):
    root = Path(root).resolve()
    if not root.is_dir():
        raise SystemExit('Source root is not a directory: ' + str(root))
    return root


def _in_scope(relative):
    if len(relative.parts) == 1:
        return relative.parts[0] in ROOT_FILES
    return relative.parts[0] in SOURCE_ROOTS


def _ignored(relative, directory=False):
    if directory:
        if relative.name in IGNORED or relative.as_posix() in GENERATED_DIRS:
            return True
    elif (relative.name in IGNORED_FILES
          or relative.suffix.lower() in IGNORED_SUFFIXES
          or relative.as_posix() in IGNORED_PATHS):
        return True
    for end in range(1, len(relative.parts)):
        if relative.parts[end - 1] in IGNORED or '/'.join(relative.parts[:end]) in GENERATED_DIRS:
            return True
    return False


def _git_output(root, *arguments):
    try:
        result = subprocess.run(
            ['git', '-C', str(root), *arguments],
            capture_output=True,
            check=False,
        )
    except OSError as error:
        raise SystemExit('Cannot inspect local source with git: ' + str(error)) from error
    if result.returncode:
        detail = result.stderr.decode('utf-8', 'replace').strip()
        raise SystemExit('Cannot inspect local source with git: '
                         + (detail or f'exit status {result.returncode}'))
    return result.stdout


def _git_sources(root):
    top = Path(os.fsdecode(_git_output(root, 'rev-parse', '--show-toplevel').rstrip(b'\r\n'))).resolve()
    if top != root:
        raise SystemExit(f'{root} is not the Git checkout top level')
    raw = _git_output(
        root,
        'ls-files',
        '-z',
        '--cached',
        '--others',
        '--exclude-standard',
        '--',
        *ROOT_FILES,
        *SOURCE_ROOTS,
    )
    found = {}
    for entry in raw.split(b'\0'):
        if not entry:
            continue
        relative = Path(os.fsdecode(entry))
        if not _in_scope(relative) or _ignored(relative):
            continue
        path = root / relative
        if path.is_symlink() or not path.is_file():
            continue
        found[relative.as_posix()] = path
    return [found[name] for name in sorted(found)]


def _snapshot_sources(root):
    found = {}
    for name in ROOT_FILES:
        relative = Path(name)
        path = root / relative
        if not _ignored(relative) and not path.is_symlink() and path.is_file():
            found[relative.as_posix()] = path
    for name in SOURCE_ROOTS:
        start = root / name
        if start.is_symlink() or not start.is_dir():
            continue
        for directory, dirs, names in os.walk(start, followlinks=False):
            directory = Path(directory)
            relative_dir = directory.relative_to(root)
            dirs[:] = sorted(
                child for child in dirs
                if not (directory / child).is_symlink()
                and not _ignored(relative_dir / child, directory=True)
            )
            for filename in sorted(names):
                relative = relative_dir / filename
                path = directory / filename
                if _ignored(relative) or path.is_symlink() or not path.is_file():
                    continue
                found[relative.as_posix()] = path
    return [found[name] for name in sorted(found)]


def source_kind(root=ROOT):
    root = _normalize_root(root)
    return 'git-checkout' if os.path.lexists(root / '.git') else 'release-snapshot'


def sources(root=ROOT):
    root = _normalize_root(root)
    paths = _git_sources(root) if os.path.lexists(root / '.git') else _snapshot_sources(root)
    yield from paths


def manifest(root=ROOT):
    root = _normalize_root(root)
    kind = source_kind(root)
    files = []
    for path in sources(root):
        with path.open('rb') as stream:
            digest = hashlib.file_digest(stream, 'sha256').hexdigest()
        files.append({'path': path.relative_to(root).as_posix(), 'sha256': digest,
                      'bytes': path.stat().st_size})
    files.sort(key=lambda item: item['path'])
    raw = json.dumps(files, ensure_ascii=False, separators=(',', ':')).encode()
    return {'sourceKind': kind, 'sourceTreeSha256': hashlib.sha256(raw).hexdigest(), 'files': files}


if __name__ == '__main__':
    result = manifest()
    if len(sys.argv) > 1:
        Path(sys.argv[1]).write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
    print(json.dumps({'sourceKind': result['sourceKind'], 'sourceTreeSha256': result['sourceTreeSha256'],
                      'files': len(result['files'])}))
