#!/usr/bin/env python3
"""Inventory actual pinned Go/npm runtime dependencies and copy their observed license texts."""
from pathlib import Path
import hashlib,json,subprocess,sys
ROOT=Path(__file__).resolve().parent.parent
# device_source lives in scripts/; packaging resolves the device repo through
# it so mobile_licenses never assumes an in-tree device/ directory.
sys.path.insert(0,str(ROOT/'scripts'))
from plugin_licenses import supplement_license
from mobile_licenses import collect as collect_mobile
from source_licenses import local_go_module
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
   npm=supplement_license(name,version,CACHE)
   additions=[]
   if npm is not None:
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
 owned=local_go_module(module,ROOT/'engine',ROOT,CACHE,source_root=ROOT)
 if owned:
  observe(module['Path'],module.get('Version',''),folder,owned['kind'],owned['declaredLicense'],owned['documents'])
  components[-1]['sourceProvenance']=owned['sourceProvenance']
 elif folder.is_dir():observe(module['Path'],module.get('Version',''),folder,'go-runtime-module')
 else:missing.append({'name':module['Path'],'reason':'runtime source/module directory unavailable'})
for packageRoot,kind in [(ROOT/'worker','npm-author-runtime'),(ROOT/'studio','npm-web')]:
 lock=json.loads((packageRoot/'package-lock.json').read_text())
 for relative,metadata in lock.get('packages',{}).items():
  if not relative or not relative.startswith('node_modules/') or metadata.get('dev'):continue
  folder=packageRoot/relative
  if not (folder/'package.json').is_file():
   if not metadata.get('optional'):missing.append({'name':relative,'version':metadata.get('version',''),'kind':kind,'reason':'locked npm dependency unavailable'})
   continue
  package=json.loads((folder/'package.json').read_text());observe(package.get('name',relative),package.get('version',''),folder,kind,package.get('license','unknown'))
node=ROOT/'.toolchains/node';nodeLock=ROOT/'packaging/node-runtime.lock.json'
if nodeLock.is_file():observe('node',json.loads(nodeLock.read_text())['version'],node,'bundled-runtime','MIT and bundled third-party notices')
scrcpy=ROOT/'third_party/scrcpy';observe('scrcpy-server','5.0.1',scrcpy,'source-built-preview','Apache-2.0')
observe('XCTest event interface adaptation','3d6a4e03cdd673e540289c610f7e189f8ffea434',ROOT/'third_party','source-template','BSD-3-Clause',[ROOT/'third_party/ios-events.LICENSE'])
mobile,mobileMissing=collect_mobile(ROOT,OUTPUT,CACHE);components+=mobile;missing+=mobileMissing
report={'target':'aarch64-apple-darwin with Android runtime and iOS/Harmony source templates','format':'Vilox component inventory 1.0','generatedFrom':'actual Go/npm graphs and Gradle runtime resolution; official Harmony package declarations/imports','components':components,'unresolved':missing,'technicalInventoryComplete':not missing,'redistributionApproved':False,'notes':['Observed license/source inventory is not a legal clearance decision.','SDK/compiler executables are not redistributed. Build-only dependencies are identified separately.','Production signing/notarization is not performed.']}
(OUTPUT/'sbom.json').write_text(json.dumps(report,indent=2)+'\n')
(OUTPUT/'NOTICE.txt').write_text('Vilox includes third-party software.\nComponent versions and observed license text hashes: sbom.json and licenses/.\nUnresolved provenance/license entries remain explicit; do not treat this inventory as legal clearance.\n')
print(json.dumps({'components':len(components),'unresolved':len(missing),'path':str(OUTPUT/'sbom.json')}))
