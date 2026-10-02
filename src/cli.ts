#!/usr/bin/env node
import {requireOops} from '@vela/cli/oops';
// One user-facing CLI; lazily load only the layer selected by the command.
async function main(){
const argv=process.argv.slice(2),prefix:string[]=[];
 while(argv[0]==='--home'||argv[0]?.startsWith('--home=')){
  const option=argv.shift()!;prefix.push(option);
  if(option==='--home'){
   if(!argv[0]||argv[0].startsWith('--'))throw Error('--home requires a path');
   prefix.push(argv.shift()!);
  }
 }
 const [command,...remaining]=argv;
 const args=remaining.length?[remaining[0]!,...prefix,...remaining.slice(1)]:prefix;
 if(['devices','device','test','case'].includes(command??''))await requireOops();
 if(command==='devices'){const {deviceMain}=await import('@vela/device/cli');await deviceMain(['list',...args]);return;}
 if(command==='device'){const {deviceMain}=await import('@vela/device/cli');await deviceMain(args);return;}
 if(command==='test'||command==='case'){
  if(command==='case'&&args[0]!=='validate'&&!args.includes('--help')&&!args.includes('-h'))throw Error('Use vela case validate SUITE.json; use vela test SUITE.json to execute');
  if(command==='test'&&args[0]==='validate')throw Error('Use vela case validate SUITE.json for validation');
  const {regressionMain}=await import('@vela/wright/cli');
  await regressionMain(args,{strategies:{jev:{
   module:new URL('./strategies/jev.js',import.meta.url).href,exportName:'createJevStrategyFromEnvironment',
   validate:()=>{if(!process.env.TYPESAFE_API_KEY)throw Error('Set TYPESAFE_API_KEY in the worker environment; do not put it in the case');},
  }}});return;
 }
 await import('./workbench-cli.js');
}
main().catch(error=>{console.error(error.message);process.exitCode=1;});
