#!/usr/bin/env python3
"""An explicit, separately authorized release-signing command. Build never invokes this."""
from pathlib import Path
import argparse,hashlib,json,shutil,subprocess,tempfile
p=argparse.ArgumentParser();p.add_argument('--app',type=Path,required=True);p.add_argument('--identity',required=True);p.add_argument('--notary-profile');p.add_argument('--dmg',type=Path);a=p.parse_args();app=a.app.resolve()
if app.suffix!='.app' or not(app/'Contents/Info.plist').is_file():raise SystemExit('Exact built app required')
print('Signing the supplied local app with the explicitly selected identity. This changes its signature.')
for binary in sorted((app/'Contents/Resources/runtime').rglob('*')):
 if not binary.is_file():continue
 kind=subprocess.check_output(['file','-b',str(binary)],text=True)
 if 'Mach-O' not in kind:continue
 command=['codesign','--force','--options','runtime','--timestamp','--sign',a.identity]
 if binary.name=='node':command+=['--entitlements',str(Path(__file__).with_name('node.entitlements.plist'))]
 subprocess.run(command+[str(binary)],check=True)
runtime=app/'Contents/Resources/runtime';manifestPath=runtime/'manifest.json';manifest=json.loads(manifestPath.read_text())
manifest['files']={file.relative_to(runtime).as_posix():{'sha256':hashlib.file_digest(file.open('rb'),'sha256').hexdigest(),'size':file.stat().st_size} for file in runtime.rglob('*') if file.is_file() and file!=manifestPath}
manifestPath.write_text(json.dumps(manifest,indent=2)+'\n')
subprocess.run(['codesign','--force','--options','runtime','--timestamp','--sign',a.identity,str(app)],check=True)
subprocess.run(['codesign','--verify','--deep','--strict',str(app)],check=True)
if a.dmg:
 a.dmg=a.dmg.resolve();a.dmg.parent.mkdir(parents=True,exist_ok=True)
 with tempfile.TemporaryDirectory(prefix='vilox-signed-dmg-') as directory:
  staging=Path(directory);shutil.copytree(app,staging/app.name,symlinks=True);(staging/'Applications').symlink_to('/Applications',target_is_directory=True)
  subprocess.run(['hdiutil','create','-srcfolder',str(staging),'-volname','Vilox','-format','UDZO','-ov',str(a.dmg)],check=True)
  subprocess.run(['hdiutil','verify',str(a.dmg)],check=True)
if a.notary_profile:
 if not a.dmg or not a.dmg.is_file():raise SystemExit('Notarization requires the exact rebuilt/signed DMG')
 subprocess.run(['xcrun','notarytool','submit',str(a.dmg),'--keychain-profile',a.notary_profile,'--wait'],check=True)
 subprocess.run(['xcrun','stapler','staple',str(a.dmg)],check=True)
