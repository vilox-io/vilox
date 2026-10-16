import {spawn} from 'node:child_process';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {nativeAsset,iosWdaProducts} from '@vilox/device/integration';

/** Explicit local build; provisioning is enabled only by the caller's --provision flag. */
export async function setupIos(options:{device?:string;team?:string;bundleId?:string;provision?:boolean;simulator?:boolean;output?:string}){
  if(options.simulator){
    if(options.device||options.team||options.bundleId||options.provision)throw Error('Simulator setup cannot use device signing options');
    if(!options.output)throw Error('Simulator rebuild requires --output NEW_DIRECTORY; the packaged runner is already available');
  }else if(!/^[A-Za-z0-9-]+$/.test(options.device??'')||!/^[A-Z0-9]{10}$/.test(options.team??''))throw Error('iPhone setup requires --device UDID --team TEAM_ID');
  if(options.bundleId&&!/^[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)+$/.test(options.bundleId))throw Error('Invalid WDA bundle ID');
  const output=path.resolve(options.output??path.dirname(iosWdaProducts('physical')));
  const args=[nativeAsset('ios-wda/source/scripts/build-ios-wda.mjs'),'--output',output];
  if(options.device)args.push('--device',options.device,'--team',options.team!);
  if(options.bundleId)args.push('--bundle-id',options.bundleId);
  if(options.provision)args.push('--provision');
  await new Promise<void>((resolve,reject)=>{
    const child=spawn(process.execPath,args,{stdio:'inherit',env:{...process.env,ELECTRON_RUN_AS_NODE:'1'}});
    child.once('error',reject);
    child.once('exit',(code,signal)=>code===0?resolve():reject(new Error(`iOS setup failed (code=${String(code)}, signal=${String(signal)})`)));
  });
  if(options.simulator||options.output)console.log(`Use VILOX_IOS_WDA_ROOT=${output} when running this rebuilt component.`);
}

/** Local signing uses only the caller's existing DevEco profile; installation is explicit. */
export async function setupHarmony(options:{signingProject?:string;bundleId?:string;output?:string;prepare?:boolean}){
  if(!options.output||(!options.prepare&&!options.signingProject)||options.prepare&&options.signingProject)throw Error('Harmony setup requires --output NEW_DIRECTORY and either --prepare or --signing-project EXISTING_PROJECT');
  const output=path.resolve(options.output),args=[nativeAsset('harmony-runner/source/scripts/build-harmony-runner.mjs'),'--output',output,'--json5-module',fileURLToPath(import.meta.resolve('json5'))];
  if(options.prepare)args.push('--prepare');else args.push('--signing-project',path.resolve(options.signingProject!));
  if(options.bundleId)args.push('--bundle-id',options.bundleId);
  await new Promise<void>((resolve,reject)=>{
    const child=spawn(process.execPath,args,{stdio:'inherit',env:{...process.env,ELECTRON_RUN_AS_NODE:'1'}});
    child.once('error',reject);child.once('exit',(code,signal)=>code===0?resolve():reject(new Error(`Harmony setup failed (code=${String(code)}, signal=${String(signal)})`)));
  });
  if(!options.prepare)console.log(`Install the selected signed helper and test module explicitly, then use VILOX_HARMONY_SCREEN_RUNNER=${path.join(output,'manifest.json')}.`);
}
