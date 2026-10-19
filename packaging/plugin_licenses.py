"""Pinned upstream license supplements for npm artifacts missing license texts.

Reusable by plugin.py and the application SBOM generator. A supplement proves
observed bytes/provenance, not legal clearance of every compiled dependency.
"""
from pathlib import Path
import hashlib
import os
import tempfile
import urllib.request

_ESBUILD = {
    'version': '0.25.9',
    'sourceUrl': 'https://raw.githubusercontent.com/evanw/esbuild/v0.25.9/LICENSE.md',
    'sha256': 'b40ec5baec7bb34fa5b1c09521fa3cd52d5fad7adafed74932a2010d3612a681',
}
_ODIFF = {
    'version': '4.5.0',
    'sourceUrl': 'https://raw.githubusercontent.com/dmtrKovalenko/odiff/v4.5.0/LICENSE.txt',
    'sha256': '9608ab37156c8d14fbb2fab1381d023c1fce07e7850306bba3a227a85ec4fab4',
}
PINNED_LICENSES = {
    '@esbuild/darwin-arm64': _ESBUILD,
    'odiff-bin': _ODIFF,
    '@odiff/darwin-arm64': _ODIFF,
}


def supplement_license(name, version, cache):
    """Return (verified file, provenance) or None for an unpinned package/version.

    Fetch failures and hash mismatches raise; callers retain those as unresolved
    inventory entries instead of substituting a declared SPDX string.
    """
    pinned = PINNED_LICENSES.get(name)
    if pinned is None or pinned['version'] != version:
        return None
    cache = Path(cache)
    cache.mkdir(parents=True, exist_ok=True)
    target = cache / (pinned['sha256'] + '.LICENSE')
    if target.exists():
        raw = target.read_bytes()
    else:
        with urllib.request.urlopen(pinned['sourceUrl'], timeout=20) as response:
            if not response.url.startswith('https://'):
                raise ValueError('License source redirected outside HTTPS')
            raw = response.read(256 * 1024 + 1)
        if len(raw) > 256 * 1024:
            raise ValueError('License text exceeds budget')
        if hashlib.sha256(raw).hexdigest() != pinned['sha256']:
            raise ValueError('Pinned license hash mismatch')
        descriptor, temporary = tempfile.mkstemp(prefix='.license-', dir=cache)
        try:
            with os.fdopen(descriptor, 'wb') as stream:
                stream.write(raw)
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temporary, target)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)
    if hashlib.sha256(raw).hexdigest() != pinned['sha256']:
        raise ValueError('Cached license hash mismatch')
    return target, {'sourceUrl': pinned['sourceUrl'], 'upstreamVersion': version,
                    'sha256': pinned['sha256'],
                    'coverageBasis': 'Pinned version-tag upstream license; npm artifact omitted its own text'}
