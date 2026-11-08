#!/usr/bin/env python3
"""Inventory actual pinned Go/npm runtime dependencies and copy their observed license texts."""
from pathlib import Path
import hashlib,json,subprocess,tomllib
from plugin_licenses import supplement_license
from rust_licenses import supplement_rust
from mobile_licenses import collect as collect_mobile
from source_licenses import local_go_module
ROOT=Path(__file__).resolve().parent.parent
OUTPUT=ROOT/'dist/compliance';OUTPUT.mkdir(parents=True,exist_ok=True)
components=[];missing=[]
CACHE=ROOT/".checks/license-source-cache"
def license_files(folder):
 return sorted(p for p in folder.iterdir() if p.is_file() and any(p.name.lower().startswith(x) for x in ('license','licence','copying','notice')))
def observe(name,version,folder,kind,declared='unknown',documents=None):
 if not folder.is_dir():
  missing.append({'name':name,'version':version,'reason':'artifact/source directory unavailable'});return
 files=[]
 for source in (documents if documents is not None else license_files(folder)):
  raw=source.read_bytes();identifier=hashlib.sha256(raw).hexdigest();target=OUTPUT/'licenses'/identifier;target.parent.mkdir(exist_ok=True);target.write_bytes(raw);files.append({'name':source.name,'sha256':identifier,'path':'licenses/'+identifier})
 entry={'name':name,'version':version,'kind':kind,'declaredLicense':declared,'observedLicenseFiles':files}
 if not files:
  try:
   rust=supplement_rust(name,version,folder,CACHE) if kind=='rust-crate' else None
   npm=supplement_license(name,version,CACHE) if rust is None else None
   additions=[]
   if rust is not None:
    additions,entry['licenseProvenance']=rust
   elif npm is not None:
    path,provenance=npm;additions=[(path,{'name':'upstream-license-text','sourceUrl':provenance['sourceUrl']})];entry['licenseProvenance']=provenance
   for path,document in additions:
    raw=path.read_bytes();identity=hashlib.sha256(raw).hexdigest();target=OUTPUT/'licenses'/identity;target.parent.mkdir(exist_ok=True)
    if not target.exists():target.write_bytes(raw)
    files.append({'name':document['name'],'sha256':identity,'path':'licenses/'+identity,'sourceUrl':document['sourceUrl']})
  except Exception as error:missing.append({'name':name,'version':version,'reason':'pinned license supplement failed','errorType':type(error).__name__})
  if not files and not any(m.get('name')==name and m.get('version')==version for m in missing):missing.append({'name':name,'version':version,'reason':'no verified license text in artifact or pinned upstream'})
 components.append(entry)
raw=subprocess.check_output(['go','list','-deps','-json','./cmd/vilox-engine','./cmd/vilox'],cwd=ROOT/'engine',text=True);decoder=json.JSONDecoder();offset=0;modules={}
while offset<len(raw):
 while offset<len(raw) and raw[offset].isspace():offset+=1
 if offset==len(raw):break
 package,end=decoder.raw_decode(raw,offset);offset=end;module=package.get('Module')
 if module and not module.get('Main'):
  selected=modules.setdefault(module['Path'],module)
  selected.setdefault('_sources',set()).update(str(Path(package['Dir'])/name) for name in package.get('GoFiles',[])+package.get('CgoFiles',[]))
goRoot=Path(subprocess.check_output(['go','env','GOROOT'],text=True).strip())
goLicense=goRoot/'LICENSE'
if not goLicense.is_file():goLicense=goRoot.parent/'LICENSE'
observe('Go standard library and runtime',subprocess.check_output(['go','env','GOVERSION'],text=True).strip(),goRoot,'compiler-runtime','BSD-3-Clause',[goLicense] if goLicense.is_file() else [])
for module in modules.values():
 folder=Path(module.get('Dir','/__missing_module__'))
 owned=local_go_module(module,ROOT/'engine',ROOT,CACHE)
 if owned:
  observe(module['Path'],module.get('Version',''),folder,owned['kind'],owned['declaredLicense'],owned['documents'])
  components[-1]['sourceProvenance']=owned['sourceProvenance']
 elif folder.is_dir():observe(module['Path'],module.get('Version',''),folder,'go-runtime-module')
 else:missing.append({'name':module['Path'],'reason':'runtime source/module directory unavailable'})
for packageRoot,kind in [(ROOT/'worker','npm-author-runtime'),(ROOT/'desktop','npm-desktop')]:
 lock=json.loads((packageRoot/'package-lock.json').read_text())
 for relative,metadata in lock.get('packages',{}).items():
  if not relative or not relative.startswith('node_modules/') or metadata.get('dev'):continue
  folder=packageRoot/relative
  if not(folder/'package.json').is_file():continue
  package=json.loads((folder/'package.json').read_text());observe(package.get('name',relative),package.get('version',''),folder,kind,package.get('license','unknown'))
cargo=ROOT/'.toolchains/rust/bin/cargo'
if cargo.is_file() and (ROOT/'desktop/src-tauri/Cargo.lock').is_file():
 graph=json.loads(subprocess.check_output([str(cargo),'metadata','--manifest-path',str(ROOT/'desktop/src-tauri/Cargo.toml'),'--format-version','1','--locked','--filter-platform','aarch64-apple-darwin'],text=True,env={**__import__('os').environ,'PATH':str(cargo.parent)+__import__('os').pathsep+__import__('os').environ.get('PATH','')}))
 selected={node['id'] for node in graph['resolve']['nodes']}
 locked={(p['name'],p['version']):p for p in tomllib.loads((ROOT/'desktop/src-tauri/Cargo.lock').read_text())['package']}
 for package in graph['packages']:
  if package['id'] not in selected or not package.get('source'):continue
  source=Path(package['manifest_path']).parent
  observe(package['name'],package['version'],source,'rust-crate',package.get('license') or 'unknown')
  if 'MPL' in (package.get('license') or ''):
   archive=source.parent.parent.parent/'cache'/source.parent.name/(package['name']+'-'+package['version']+'.crate')
   expected=locked.get((package['name'],package['version']),{}).get('checksum')
   if not archive.is_file() or not expected or hashlib.sha256(archive.read_bytes()).hexdigest()!=expected:
    missing.append({'name':package['name'],'version':package['version'],'reason':'Exact locked MPL source archive unavailable'})
   else:
    target=OUTPUT/'sources'/archive.name;target.parent.mkdir(exist_ok=True);target.write_bytes(archive.read_bytes())
    components[-1]['sourceArchive']={'path':'sources/'+archive.name,'sha256':expected,'sourceUrl':'https://static.crates.io/crates/'+package['name']+'/'+archive.name,'modified':False}
else:missing.append({'name':'Rust dependency graph','reason':'Cargo.lock/toolchain unavailable'})
rustNotices=ROOT/'.toolchains/rust/share/doc/rust'
if cargo.is_file() and rustNotices.is_dir():
 # The official Rust distribution names these files Apache-2.0.txt, MIT.txt,
 # LLVM-exception.txt, etc.; they do not have the generic LICENSE prefix.
 rustLicenseTexts=sorted(path for path in (rustNotices/'licenses').iterdir() if path.is_file())
 observe('Rust standard library and compiler builtins',subprocess.check_output([str(cargo.parent/'rustc'),'--version'],text=True).strip(),rustNotices,'compiler-runtime','MIT/Apache-2.0 and bundled notices',[rustNotices/'COPYRIGHT-library.html',*rustLicenseTexts])
else:missing.append({'name':'Rust standard library notices','reason':'Toolchain notices unavailable'})
node=ROOT/'.toolchains/node';nodeLock=ROOT/'packaging/node-runtime.lock.json'
if nodeLock.is_file():observe('node',json.loads(nodeLock.read_text())['version'],node,'bundled-runtime','MIT and bundled third-party notices')
scrcpy=ROOT/'third_party/scrcpy';observe('scrcpy-server','5.0.1',scrcpy,'source-built-preview','Apache-2.0')
observe('XCTest event interface adaptation','3d6a4e03cdd673e540289c610f7e189f8ffea434',ROOT/'third_party','source-template','BSD-3-Clause',[ROOT/'third_party/ios-events.LICENSE'])
mobile,mobileMissing=collect_mobile(ROOT,OUTPUT,CACHE);components+=mobile;missing+=mobileMissing
report={'target':'aarch64-apple-darwin with Android runtime and iOS/Harmony source templates','format':'Vilox component inventory 1.0','generatedFrom':'actual Go/npm/Cargo graphs and Gradle runtime resolution; official Harmony package declarations/imports','components':components,'unresolved':missing,'technicalInventoryComplete':not missing,'redistributionApproved':False,'notes':['Observed license/source inventory is not a legal clearance decision.','SDK/compiler executables are not redistributed. Build-only dependencies are identified separately.','Production signing/notarization is not performed.']}
(OUTPUT/'sbom.json').write_text(json.dumps(report,indent=2)+'\n')
(OUTPUT/'NOTICE.txt').write_text('Vilox includes third-party software.\nComponent versions and observed license text hashes: sbom.json and licenses/.\nUnresolved provenance/license entries remain explicit; do not treat this inventory as legal clearance.\n')
print(json.dumps({'components':len(components),'unresolved':len(missing),'path':str(OUTPUT/'sbom.json')}))
