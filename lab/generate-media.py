#!/usr/bin/env python3
"""Generate owned, offline Lab media. --check verifies the committed fixture hashes.

Generation needs ffmpeg with libx264. App builds only consume the checked assets;
they never download sample media or need ffmpeg. No third-party content is used.
"""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import zlib

ROOT = Path(__file__).resolve().parent
ASSETS = ROOT / 'app/web'
MANIFEST = ROOT / 'media-manifest.json'


def chunk(kind, data):
    return struct.pack('>I', len(data)) + kind + data + struct.pack('>I', zlib.crc32(kind + data))


def poster():
    width, height = 192, 120
    colors = [(27, 91, 196), (255, 186, 41), (238, 244, 255)]
    pixels = b''.join(b'\0' + bytes(channel for x in range(width)
                      for channel in colors[(x // 24 + y // 24) % len(colors)]) for y in range(height))
    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', width, height, 8, 2, 0, 0, 0))
            + chunk(b'IDAT', zlib.compress(pixels, 9)) + chunk(b'IEND', b''))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true')
    args = parser.parse_args()
    paths = [ASSETS / 'lab-poster.png', ASSETS / 'lab-clip.mp4']
    if args.check:
        manifest = json.loads(MANIFEST.read_text())
        for path in paths:
            actual = hashlib.sha256(path.read_bytes()).hexdigest()
            if manifest['assets'][path.name]['sha256'] != actual:
                raise SystemExit('Lab media fixture changed: ' + path.name)
        print('Lab PNG/H.264 fixture identities verified')
        return
    ffmpeg = shutil.which('ffmpeg')
    if not ffmpeg:
        raise SystemExit('Explicit Lab fixture generation requires ffmpeg with libx264')
    ASSETS.mkdir(parents=True, exist_ok=True)
    paths[0].write_bytes(poster())
    subprocess.run([ffmpeg, '-hide_banner', '-loglevel', 'error', '-y', '-f', 'lavfi', '-i',
                    'testsrc2=size=192x120:rate=24:duration=20', '-an', '-c:v', 'libx264',
                    '-profile:v', 'baseline', '-pix_fmt', 'yuv420p', '-crf', '32', '-threads', '1',
                    '-fflags', '+bitexact', '-flags:v', '+bitexact', '-map_metadata', '-1',
                    '-movflags', '+faststart', str(paths[1])], check=True)
    manifest = {'source': 'generated geometric PNG and ffmpeg lavfi testsrc2; no external media',
                'video': {'codec': 'H.264 Baseline', 'width': 192, 'height': 120,
                          'fps': 24, 'seconds': 20, 'audio': False},
                'assets': {path.name: {'bytes': path.stat().st_size,
                          'sha256': hashlib.sha256(path.read_bytes()).hexdigest()} for path in paths}}
    MANIFEST.write_text(json.dumps(manifest, indent=2) + '\n')
    print('Generated owned Lab PNG/H.264 fixtures')


if __name__ == '__main__':
    main()
