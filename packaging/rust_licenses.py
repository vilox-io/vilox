"""License/source supplements bound to locked crate bytes and their VCS records."""
from pathlib import Path
import hashlib,json,os,tempfile,urllib.request

ROOT=Path(__file__).resolve().parent.parent
ROWS={(r['name'],r['version']):r for r in json.loads((ROOT/'packaging/rust-license-sources.json').read_text())}
def fetch_verified(url,expected,cache,limit=256*1024):
 cache=Path(cache);cache.mkdir(parents=True,exist_ok=True);target=cache/expected
 if target.is_file():raw=target.read_bytes()
 else:
  with urllib.request.urlopen(url,timeout=25) as response:
   if not response.url.startswith('https://'):raise ValueError('Unencrypted source redirect')
   raw=response.read(limit+1)
  if len(raw)>limit or hashlib.sha256(raw).hexdigest()!=expected:raise ValueError('Pinned source content differs')
  fd,name=tempfile.mkstemp(prefix='.source-',dir=cache)
  try:
   with os.fdopen(fd,'wb') as out:out.write(raw);out.flush();os.fsync(out.fileno())
   os.replace(name,target)
  finally:
   if os.path.exists(name):os.unlink(name)
 if len(raw)>limit or hashlib.sha256(raw).hexdigest()!=expected:raise ValueError('Cached source content differs')
 return target

def supplement_rust(name,version,source,cache):
 row=ROWS.get((name,version))
 if row is None:return None
 record=Path(source)/'.cargo_vcs_info.json'
 if not record.is_file() or hashlib.sha256(record.read_bytes()).hexdigest()!=row['vcsRecordSha256']:raise ValueError('Crate VCS provenance differs from the reviewed artifact')
 documents=[{'name':row['documentKind'], 'sourceUrl':row['sourceUrl'],'sha256':row['sha256']},*row.get('additionalTexts',[])]
 files=[(fetch_verified(d['sourceUrl'],d['sha256'],cache),d) for d in documents]
 return files,{'repository':row['repository'],'sourceCommit':row['sourceCommit'],'sourcePath':row['sourcePath'],'vcsRecordSha256':row['vcsRecordSha256'],'coverageBasis':'Upstream notice at exact published crate VCS revision, plus full referenced license terms'}
