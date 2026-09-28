import {readFile,mkdir,copyFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
const source=new URL('../bin/',import.meta.url),target=new URL('../packages/device/assets/',import.meta.url);
const bytes=await readFile(new URL('mtest-helper.apk',source));
const manifest=JSON.parse(await readFile(new URL('mtest-helper.json',source),'utf8'));
if(bytes.length!==manifest.bytes||createHash('sha256').update(bytes).digest('hex')!==manifest.sha256)throw Error('Build the Android helper before staging: checksum mismatch');
// Do not silently package a previously built helper after its authoritative sources change.
for(const [file,expected] of Object.entries(manifest.sourceFiles)){
 const actual=createHash('sha256').update(await readFile(new URL('../'+file,import.meta.url))).digest('hex');
 if(actual!==expected)throw Error('Rebuild Android helper: source changed '+file);
}
await mkdir(target,{recursive:true});
for(const file of ['mtest-helper.apk','mtest-helper.json'])await copyFile(new URL(file,source),new URL(file,target));
console.log('Staged verified Android helper; signed iOS products stay outside distributable packages.');
