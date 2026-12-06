#!/usr/bin/env python3
"""Hash authoritative repository source without entering local evidence or caches."""
from pathlib import Path
import hashlib
import json
import os
import sys

ROOT = Path(__file__).resolve().parent.parent
SOURCE_ROOTS = (
    '.codex-plugin', '.github', 'contracts', 'desktop', 'device', 'docs',
    'fixtures', 'engine', 'extensions', 'lab', 'packaging', 'scripts', 'skills', 'third_party', 'worker',
)
ROOT_FILES = (
    '.gitignore', '.mcp.json', 'CHANGELOG.md', 'CONTRIBUTING.md', 'LICENSE',
    'Makefile', 'NOTICE', 'README.md', 'SECURITY.md',
)
IGNORED = {
    'node_modules', '.toolchains', '.checks', 'dist', 'target', 'build',
    '.gradle', '.idea', '.kotlin', '.hvigor', '.build', '.cxx', 'oh_modules', '__pycache__', '.git', '.vilox', 'runs',
}
GENERATED_DIRS = {
    'third_party/scrcpy/source',
}
IGNORED_FILES = {'source.tar.gz', 'local.properties', '.DS_Store', '__vilox_draft__.vilox.ts'}
IGNORED_PATHS = set()


def sources():
    for name in ROOT_FILES:
        path = ROOT / name
        if path.is_file():
            yield path
    for name in SOURCE_ROOTS:
        for directory, dirs, names in os.walk(ROOT / name, followlinks=False):
            relative = Path(directory).relative_to(ROOT)
            dirs[:] = sorted(d for d in dirs if d not in IGNORED
                             and (relative / d).as_posix() not in GENERATED_DIRS
                             and not (Path(directory) / d).is_symlink())
            for filename in sorted(names):
                path = Path(directory) / filename
                if filename in IGNORED_FILES or filename.endswith(('.pyc', '.log', '.xcuserstate')):
                    continue
                if (relative / filename).as_posix() in IGNORED_PATHS:
                    continue
                if not path.is_symlink() and path.is_file():
                    yield path


def manifest():
    files = []
    for path in sources():
        with path.open('rb') as stream:
            digest = hashlib.file_digest(stream, 'sha256').hexdigest()
        files.append({'path': path.relative_to(ROOT).as_posix(), 'sha256': digest,
                      'bytes': path.stat().st_size})
    files.sort(key=lambda item: item['path'])
    raw = json.dumps(files, ensure_ascii=False, separators=(',', ':')).encode()
    return {'sourceTreeSha256': hashlib.sha256(raw).hexdigest(), 'files': files}


if __name__ == '__main__':
    result = manifest()
    if len(sys.argv) > 1:
        Path(sys.argv[1]).write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
    print(json.dumps({'sourceTreeSha256': result['sourceTreeSha256'], 'files': len(result['files'])}))
