#!/usr/bin/env python3
"""Brand Xcode's generated XCTest wrapper, then re-sign and verify before publication."""
from pathlib import Path
import argparse,hashlib,os,plistlib,shutil,subprocess,tempfile

DISPLAY_NAME='Vilox Agent'
RUNNER_ID='dev.vilox.automation.xctrunner'
p=argparse.ArgumentParser();p.add_argument('--products',required=True);p.add_argument('--check-only',action='store_true');args=p.parse_args()
products=Path(args.products).resolve();runner=products/'ViloxAutomation-Runner.app';assets=runner/'PlugIns'/'ViloxAutomation.xctest'
def read(bundle):return plistlib.loads((bundle/'Info.plist').read_bytes())
def checked(bundle):
 info=read(bundle)
 if info.get('CFBundleIdentifier')!=RUNNER_ID or info.get('CFBundleDisplayName')!=DISPLAY_NAME or info.get('CFBundleName')!=DISPLAY_NAME:
  raise SystemExit('Runner product identity/display name is not the requested Vilox Agent')
 if not info.get('CFBundleIcons',{}).get('CFBundlePrimaryIcon') or not list(bundle.glob('AppIcon*.png')) or not (bundle/'Assets.car').is_file():
  raise SystemExit('Runner product is missing its compiled Vilox App icon')
 return info
if args.check_only:
 checked(runner);print('Verified actual XCTest wrapper display name, icon and stable bundle ID');raise SystemExit(0)
if not runner.is_dir() or not assets.is_dir():raise SystemExit('The generated Runner and its embedded UI-test bundle must exist')
original=read(runner);source=read(assets)
if original.get('CFBundleIdentifier')!=RUNNER_ID:raise SystemExit('Refusing to brand a different runner bundle')
icons=sorted(assets.glob('AppIcon*.png'))
if not icons or not (assets/'Assets.car').is_file() or not source.get('CFBundleIcons'):raise SystemExit('Compiled approved icon is missing from the UI-test bundle')
# Publish a fully verified replacement. A failed re-sign leaves the original product intact.
with tempfile.TemporaryDirectory(prefix='.vilox-runner-brand-',dir=products) as directory:
 staging=Path(directory);candidate=staging/runner.name;shutil.copytree(runner,candidate,symlinks=True)
 info=read(candidate);info['CFBundleDisplayName']=DISPLAY_NAME;info['CFBundleName']=DISPLAY_NAME
 info['CFBundleShortVersionString']=source['CFBundleShortVersionString'];info['CFBundleVersion']=source['CFBundleVersion']
 for key in ['CFBundleIcons','CFBundleIcons~ipad']:
  if key in source:info[key]=source[key]
 for icon in icons:shutil.copyfile(icon,candidate/icon.name)
 shutil.copyfile(assets/'Assets.car',candidate/'Assets.car')
 (candidate/'Info.plist').write_bytes(plistlib.dumps(info,fmt=plistlib.FMT_BINARY))
 signature=subprocess.run(['codesign','-dvv',str(runner)],capture_output=True,text=True)
 if os.environ.get('CODE_SIGNING_ALLOWED')=='NO':
  # SDK runner templates may carry Apple's template signature. This explicit
  # compile-only product cannot use Apple's private signing identity.
  subprocess.run(['codesign','--remove-signature',str(candidate)],check=True,capture_output=True)
 elif signature.returncode==0:
  if 'Signature=adhoc' in signature.stderr:identity='-'
  else:
   prefix=staging/'certificate';subprocess.run(['codesign','-d','--extract-certificates='+str(prefix),str(runner)],check=True,capture_output=True)
   leaf=Path(str(prefix)+'0');identity=hashlib.sha1(leaf.read_bytes()).hexdigest().upper()
  subprocess.run(['codesign','--force','--sign',identity,'--preserve-metadata=identifier,entitlements,requirements',str(candidate)],check=True,capture_output=True)
  subprocess.run(['codesign','--verify','--deep','--strict',str(candidate)],check=True,capture_output=True)
 else:raise SystemExit('Unsigned runner is allowed only for an explicit CODE_SIGNING_ALLOWED=NO build')
 checked(candidate)
 backup=staging/'original.app';runner.rename(backup)
 try:candidate.rename(runner)
 except BaseException:backup.rename(runner);raise
checked(runner)
print('Vilox Agent: generated runner name, approved icon and unchanged bundle ID verified')
