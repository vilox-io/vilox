#!/usr/bin/env python3
"""Fetch the pinned, self-contained official Node LTS distribution into this root."""
import hashlib,json,pathlib,tarfile,urllib.request
ROOT=pathlib.Path(__file__).resolve().parent.parent
lock=ROOT/'packaging/node-runtime.lock.json'
if lock.exists():record=json.loads(lock.read_text())
else:
    index=json.load(urllib.request.urlopen('https://nodejs.org/dist/index.json',timeout=30))
    chosen=next(x for x in index if x['version'].startswith('v24.') and x['lts'])
    version=chosen['version'];name='node-'+version+'-darwin-arm64.tar.xz'
    sums=urllib.request.urlopen('https://nodejs.org/dist/'+version+'/SHASUMS256.txt',timeout=30).read().decode()
    digest=next(line.split()[0] for line in sums.splitlines() if line.split()[-1]==name)
    record={'version':version,'lts':chosen['lts'],'platform':'darwin-arm64','url':'https://nodejs.org/dist/'+version+'/'+name,'sha256':digest,'verification':'SHA256 from official HTTPS SHASUMS256.txt; detached release signature not checked'}
    lock.write_text(json.dumps(record,indent=2)+'\n')
cache=ROOT/'.toolchains/downloads';cache.mkdir(parents=True,exist_ok=True);archive=cache/record['url'].rsplit('/',1)[1]
if not archive.exists():
    with urllib.request.urlopen(record['url'],timeout=90) as src,archive.open('wb') as out:
        while chunk:=src.read(1<<20):out.write(chunk)
assert hashlib.file_digest(archive.open('rb'),'sha256').hexdigest()==record['sha256'],'Official Node checksum mismatch'
with tarfile.open(archive) as t:t.extractall(ROOT/'.toolchains',filter='data')
source=ROOT/'.toolchains'/archive.name.removesuffix('.tar.xz');target=ROOT/'.toolchains/node'
if target.is_symlink():target.unlink()
if not target.exists():target.symlink_to(source.name,target_is_directory=True)
print('Verified official Node LTS',record['version'],record['sha256'])
