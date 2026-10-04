#!/usr/bin/env node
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
 if(command==='devices'){const {deviceMain}=await import('@vela/device/cli');await deviceMain(['list',...args]);return;}
 if(command==='device'){const {deviceMain}=await import('@vela/device/cli');await deviceMain(args);return;}
 await import('./workbench-cli.js');
}
main().catch(error=>{console.error(error.message);process.exitCode=1;});
