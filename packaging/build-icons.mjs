import {createRequire} from 'node:module';
import {resolve} from 'node:path';
import {mkdir, mkdtemp, rm} from 'node:fs/promises';
import {execFileSync} from 'node:child_process';
const require=createRequire(new URL('../desktop/package.json',import.meta.url));
const sharp=require('sharp');
const root=new URL('../',import.meta.url).pathname;
const icons=resolve(root,'desktop/src-tauri/icons');
await mkdir(icons,{recursive:true});
const source=resolve(root,'device/branding/vilox-icon-rounded.png');
await sharp(source).resize(512,512).ensureAlpha().png().toFile(resolve(icons,'icon.png'));
const temporary=await mkdtemp(resolve(root,'.checks/vilox-icons-'));
try {
 const iconset=resolve(temporary,'Vilox.iconset');await mkdir(iconset);
 for(const points of [16,32,128,256,512]) {
  for(const scale of [1,2]) {
   await sharp(source).resize(points*scale,points*scale).ensureAlpha().png()
    .toFile(resolve(iconset,`icon_${points}x${points}${scale===2?'@2x':''}.png`));
  }
 }
 execFileSync('iconutil',['--convert','icns','--output',resolve(icons,'icon.icns'),iconset]);
} finally {await rm(temporary,{recursive:true,force:true});}
console.log('Prepared approved Vilox PNG and native macOS icon bundle');
