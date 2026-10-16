import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,writeFile,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
const exec=promisify(execFile);

// Xcode generates the outer XCTest runner separately from the test bundle's Info.plist.
// Brand the built runner before packaging; retain its original signing identity/entitlements.
export async function brandIosRunner(app,icon,{physical=false}={}) {
 const temporary=await mkdtemp(path.join(os.tmpdir(),'vilox-runner-brand-'));
 try {
  let identity='-';
  if(physical){
   const prefix=path.join(temporary,'certificate');
   await exec('/usr/bin/codesign',['--display',`--extract-certificates=${prefix}`,app]);
   const {stdout}=await exec('/usr/bin/openssl',['x509','-inform','DER','-in',prefix+'0','-noout','-fingerprint','-sha1']);
   identity=stdout.trim().split('=').at(-1).replaceAll(':','');
   if(!/^[A-Fa-f0-9]{40}$/.test(identity))throw Error('Cannot retain runner signing identity');
  }
  const info=path.join(app,'Info.plist');
  const plist=JSON.parse((await exec('/usr/bin/plutil',['-convert','json','-o','-',info])).stdout);
  plist.CFBundleDisplayName='Vilox Run';
  for(const [file,size] of [['ViloxIcon60@2x.png',120],['ViloxIcon60@3x.png',180],['ViloxIcon76@2x~ipad.png',152],['ViloxIcon83.5@2x~ipad.png',167]])
   await exec('/usr/bin/sips',['-z',String(size),String(size),icon,'--out',path.join(app,file)]);
  plist.CFBundleIcons={CFBundlePrimaryIcon:{CFBundleIconFiles:['ViloxIcon60'],UIPrerenderedIcon:false}};
  plist['CFBundleIcons~ipad']={CFBundlePrimaryIcon:{CFBundleIconFiles:['ViloxIcon60','ViloxIcon76','ViloxIcon83.5'],UIPrerenderedIcon:false}};
  await writeFile(info,JSON.stringify(plist));await exec('/usr/bin/plutil',['-convert','xml1',info]);
  const args=['--force','--sign',identity];
  if(physical)args.push('--preserve-metadata=identifier,entitlements,requirements,flags,runtime');
  await exec('/usr/bin/codesign',[...args,app]);
  await exec('/usr/bin/codesign',['--verify','--strict',app]);
  const result=JSON.parse((await exec('/usr/bin/plutil',['-convert','json','-o','-',info])).stdout);
  if(result.CFBundleDisplayName!=='Vilox Run')throw Error('Runner branding verification failed');
 }finally{await rm(temporary,{recursive:true,force:true});}
}
