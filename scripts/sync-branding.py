#!/usr/bin/env python3
"""Restore approved brand bytes to native, desktop and plugin assets. --check never writes."""
from pathlib import Path
import argparse,hashlib,json
ROOT=Path(__file__).resolve().parent.parent
p=argparse.ArgumentParser();p.add_argument('--check',action='store_true');args=p.parse_args()
large=ROOT/'device/branding/vilox-icon.png';android=ROOT/'device/branding/vilox-icon-192.png';rounded=ROOT/'device/branding/vilox-icon-rounded.png'
expected={large:'dc0395d335444139c8c2eaf83337ff3a7138b8212972c95d69e64f3cbc503c84',android:'421e50e31263b5d5cc5a6f47ef35e4425ed4376b1919f604e708209d7022b35f',rounded:'6fc36a902cdb789fea020d69f554026935ce565ced20e35fc443dda2ccb190d0'}
for file,digest in expected.items():
 if hashlib.sha256(file.read_bytes()).hexdigest()!=digest:raise SystemExit('Approved brand source changed: '+str(file))
outputs={}
for destination in ['desktop/public/vilox-icon.png','skills/vilox-testing/assets/vilox-icon.png','device/harmony/AppScope/resources/base/media/app_icon.png','device/harmony/entry/src/main/resources/base/media/app_icon.png','fixtures/harmony/AppScope/resources/base/media/app_icon.png','fixtures/harmony/entry/src/main/resources/base/media/app_icon.png','device/ios/Assets.xcassets/AppIcon.appiconset/icon-1024.png']:
 outputs[destination]=large.read_bytes()
for module in ['app','fixture']:outputs[f'device/android/{module}/src/main/res/drawable-nodpi/vilox_icon.png']=android.read_bytes()
outputs['device/ios/Assets.xcassets/Contents.json']=(json.dumps({'info':{'author':'xcode','version':1}},indent=2)+'\n').encode()
outputs['device/ios/Assets.xcassets/AppIcon.appiconset/Contents.json']=(json.dumps({'images':[{'filename':'icon-1024.png','idiom':'universal','platform':'ios','size':'1024x1024'}],'info':{'author':'xcode','version':1}},indent=2)+'\n').encode()
bad=[]
for name,data in outputs.items():
 file=ROOT/name
 if args.check:
  if not file.is_file() or file.read_bytes()!=data:bad.append(name)
 else:file.parent.mkdir(parents=True,exist_ok=True);file.write_bytes(data)
if bad:raise SystemExit('Brand assets differ: '+', '.join(bad))
print(('Verified' if args.check else 'Restored'),len(outputs),'approved brand assets')
