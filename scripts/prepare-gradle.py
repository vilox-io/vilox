#!/usr/bin/env python3
"""Fetch the pinned official Gradle distribution into this build root only."""
import hashlib
import json
import pathlib
import shutil
import subprocess
import urllib.request
import zipfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
record = json.loads((ROOT / 'packaging/gradle-runtime.lock.json').read_text())
cache = ROOT / '.toolchains/downloads'
cache.mkdir(parents=True, exist_ok=True)
archive = cache / record['url'].rsplit('/', 1)[1]
if not archive.exists():
    with urllib.request.urlopen(record['url'], timeout=300) as src, archive.open('wb') as out:
        while chunk := src.read(1 << 20):
            out.write(chunk)
digest = hashlib.file_digest(archive.open('rb'), 'sha256').hexdigest()
if digest != record['sha256']:
    raise SystemExit('Official Gradle checksum mismatch')
target = ROOT / '.toolchains' / ('gradle-' + record['version'])
if not target.exists():
    with zipfile.ZipFile(archive) as bundle:
        for item in bundle.infolist():
            if item.is_dir():
                (ROOT / '.toolchains' / item.filename).mkdir(parents=True, exist_ok=True)
                continue
            destination = ROOT / '.toolchains' / item.filename
            if not destination.resolve().is_relative_to((ROOT / '.toolchains').resolve()):
                raise SystemExit('Gradle archive escapes the toolchain root: ' + item.filename)
            destination.parent.mkdir(parents=True, exist_ok=True)
            with bundle.open(item) as source, destination.open('wb') as out:
                shutil.copyfileobj(source, out)
            mode = (item.external_attr >> 16) & 0o777
            if mode:
                (ROOT / '.toolchains' / item.filename).chmod(mode)
gradle = target / 'bin/gradle'
version = subprocess.check_output([str(gradle), '--version'], text=True)
if 'Gradle ' + record['version'] not in version:
    raise SystemExit('Pinned Gradle version differs')
print('Verified official Gradle', record['version'], record['sha256'])
