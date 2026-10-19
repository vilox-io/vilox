#!/usr/bin/env python3
from pathlib import Path
import hashlib,json,tarfile,urllib.request
ROOT=Path(__file__).resolve().parent
sha='a60891aea193d92e7e5c3942700eca63f9d19a5f';url='https://codeload.github.com/Genymobile/scrcpy/tar.gz/'+sha
archive=ROOT/'source.tar.gz'
if not archive.exists():
 with urllib.request.urlopen(url,timeout=60) as src,archive.open('wb') as out:
  while part:=src.read(1<<20):out.write(part)
digest=hashlib.file_digest(archive.open('rb'),'sha256').hexdigest();receipt=ROOT/'source.lock.json'
if receipt.exists():assert json.loads(receipt.read_text())['archiveSha256']==digest,'Pinned scrcpy archive changed'
else:receipt.write_text(json.dumps({'repository':'https://github.com/Genymobile/scrcpy','commit':sha,'url':url,'archiveSha256':digest,'license':'Apache-2.0','scope':'Android preview server only; control=false, audio=false; no upstream client binary'},indent=2)+'\n')
if not (ROOT/'source').exists():
 with tarfile.open(archive) as t:
  folder=t.getmembers()[0].name.split('/')[0];t.extractall(ROOT,filter='data')
 (ROOT/folder).rename(ROOT/'source')
(ROOT/'NOTICE').write_text('scrcpy Android video server, pinned commit '+sha+'.\nUpstream copyright and Apache-2.0 license apply.\nSee LICENSE and source.lock.json; source acquisition/build scripts are included.\n')
(ROOT/'LICENSE').write_bytes((ROOT/'source/LICENSE').read_bytes())
print('Pinned scrcpy source',sha,digest)
