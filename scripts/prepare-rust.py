#!/usr/bin/env python3
"""Install a checksum-verified official Rust distribution into this build root only."""
import hashlib,json,pathlib,subprocess,tarfile,tomllib,urllib.request
ROOT=pathlib.Path(__file__).resolve().parent.parent
cache=ROOT/'.toolchains/downloads';cache.mkdir(parents=True,exist_ok=True)
lock=json.loads((ROOT/'packaging/rust-toolchain.lock.json').read_text())
target=lock['target'];prefix=ROOT/'.toolchains/rust';receipt={'channelVersion':lock['channelVersion'],'target':target,'components':[]}
components={x['component']:x for x in lock['components']}
for name in ['rustc','rust-std','cargo','rustfmt-preview']:
    item=components[name];url=item['url'];digest=item['sha256'];dest=cache/url.rsplit('/',1)[1]
    if not dest.exists():
        with urllib.request.urlopen(url,timeout=60) as src,dest.open('wb') as out:
            while chunk:=src.read(1024*1024):out.write(chunk)
    got=hashlib.file_digest(dest.open('rb'),'sha256').hexdigest()
    if got!=digest:raise RuntimeError('Official Rust checksum mismatch: '+name)
    unpack=cache/(dest.name+'.unpacked');unpack.mkdir(exist_ok=True)
    with tarfile.open(dest) as archive:archive.extractall(unpack,filter='data')
    installer=next(unpack.glob('*/install.sh'))
    subprocess.run(['sh',str(installer),'--prefix='+str(prefix),'--disable-ldconfig'],check=True,stdout=subprocess.DEVNULL)
    receipt['components'].append({'component':name,'url':url,'sha256':got})
    print('verified and installed',name,flush=True)
(ROOT/'.checks').mkdir(exist_ok=True)
(ROOT/'.checks/rust-toolchain.json').write_text(json.dumps(receipt,indent=2)+'\n')
print(subprocess.check_output([str(prefix/'bin/cargo'),'--version'],text=True).strip())
