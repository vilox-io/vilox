#!/usr/bin/env node
import {requireOops} from '../lib/oops.mjs';
try {
const argv=process.argv.slice(2),prefix=[];
 while(argv[0]==='--home'||argv[0]?.startsWith('--home=')){
  const option=argv.shift();prefix.push(option);
  if(option==='--home'){
   if(!argv[0]||argv[0].startsWith('--'))throw Error('--home requires a path');
   prefix.push(argv.shift());
  }
 }
 const [command,...remaining]=argv;
 const args=remaining.length?[remaining[0],...prefix,...remaining.slice(1)]:prefix;
 if(command&&!['help','--help','-h'].includes(command))await requireOops();
 if(command==='device'||command==='devices'){
  const {deviceMain}=await import('@vela/device/cli');
  await deviceMain(command==='devices'?['list',...args]:args);
 }else if(command==='test'||command==='case'){
  if(command==='case'&&args[0]!=='validate')throw Error('Use vela case validate SUITE.json');
  const {regressionMain}=await import('@vela/wright/cli');await regressionMain(args);
 }else if(!command||['help','--help','-h'].includes(command)){
  console.log('Vela\n\nvela devices\nvela device help\nvela device mcp\nvela case validate SUITE.json\nvela test SUITE.json --devices ID1,ID2\n\nDevice control and deterministic tests do not require the desktop app or a model.');
 }else throw Error('Unknown command; run vela --help');
}catch(error){console.error(error.message);process.exitCode=1;}
