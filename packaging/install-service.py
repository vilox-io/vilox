#!/usr/bin/env python3
"""Explicit installation/removal of only the new per-user LaunchAgent. Not run by builds."""
from pathlib import Path
import argparse,os,plistlib,subprocess
parser=argparse.ArgumentParser();parser.add_argument('action',choices=['install','uninstall']);parser.add_argument('--app',type=Path);args=parser.parse_args()
label='dev.vilox.studio';path=Path.home()/'Library/LaunchAgents'/f'{label}.plist';domain='gui/'+str(os.getuid())
if args.action=='uninstall':
 if path.exists():
  subprocess.run(['launchctl','bootout',domain,str(path)],check=False);path.unlink()
 print('Removed only the new LaunchAgent. App, Keychain items and new-system data are preserved.');raise SystemExit()
if not args.app:raise SystemExit('--app is required')
if path.exists():raise SystemExit('Existing new-system LaunchAgent found; explicitly uninstall it before replacing. New-system data is preserved.')
app=args.app.resolve();runtime=app/'Contents/Resources/runtime';host=runtime/'bin/viloxd';node=runtime/'node/bin/node';worker=runtime/'worker/dist/runner.js';scrcpy=runtime/'native/scrcpy-server'
for file in [host,node,worker,scrcpy]:
 if not file.is_file():raise SystemExit('Matching payload missing: '+str(file))
path.parent.mkdir(parents=True,exist_ok=True)
state=Path.home()/'Library/Application Support/dev.vilox.studio';state.mkdir(parents=True,exist_ok=True,mode=0o700)
plist={'Label':label,'ProgramArguments':[str(host),'--state',str(state),'--node',str(node),'--worker',str(worker),'--scrcpy',str(scrcpy),'--payload-manifest',str(runtime/'manifest.json')],'RunAtLoad':True,'KeepAlive':{'SuccessfulExit':False},'ProcessType':'Interactive','Umask':63,'StandardOutPath':str(state/'host.stdout.log'),'StandardErrorPath':str(state/'host.stderr.log')}
with path.open('wb') as out:plistlib.dump(plist,out)
path.chmod(0o600)
subprocess.run(['launchctl','bootstrap',domain,str(path)],check=True)
print('Installed '+label+'. Existing device workflows are not imported.')
