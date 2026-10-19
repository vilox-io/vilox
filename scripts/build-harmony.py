#!/usr/bin/env python3
"""Build an unsigned local HAP with the installed official DevEco SDK; no device commands."""
from pathlib import Path
import argparse,os,subprocess
ROOT=Path(__file__).resolve().parent.parent
parser=argparse.ArgumentParser();parser.add_argument('--project',default='device/harmony',choices=['device/harmony','fixtures/harmony']);parser.add_argument('--target',default='default',choices=['default','ohosTest']);parser.add_argument('--deveco',default='/Applications/DevEco-Studio.app/Contents');args=parser.parse_args()
devecoRoot=Path(args.deveco);project=ROOT/args.project
node=devecoRoot/'tools/node';environment={**os.environ,'NODE_HOME':str(node),'DEVECO_SDK_HOME':str(devecoRoot/'sdk'),'PATH':str(node/'bin')+os.pathsep+os.environ.get('PATH','')}
(ROOT/'.checks').mkdir(exist_ok=True);log=ROOT/'.checks'/('harmony-'+args.project.replace('/','-')+'-'+args.target+'.log')
with log.open('wb') as out:
 result=subprocess.run([str(devecoRoot/'tools/hvigor/bin/hvigorw'),'--mode','module','-p','product=default','-p','module=entry@'+args.target,'assembleHap','--no-daemon'],cwd=project,env=environment,stdout=out,stderr=subprocess.STDOUT)
print(str(log));raise SystemExit(result.returncode)
