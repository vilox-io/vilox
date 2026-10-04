import {readFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),lock=JSON.parse(await readFile(path.join(root,'package-lock.json'),'utf8'));
const denied=/\b(?:AGPL|GPL|LGPL|SSPL|BUSL|BSL|FSL|UNLICENSED|Commons Clause)\b/i;
const violations=[];
for(const [location,entry] of Object.entries(lock.packages??{})){
  if(!location.startsWith('node_modules/')||entry.link)continue;
  const license=typeof entry.license==='string'?entry.license:'';
  if(denied.test(license))violations.push({location,version:entry.version,license});
}
const sources=JSON.parse(await readFile(path.join(root,'third_party/source-lock.json'),'utf8'));let vendored=0;
for(const source of sources.sources??[]){if(!source.license||denied.test(source.license))violations.push({source:source.project,license:source.license??'missing'});for(const file of source.files??[]){const bytes=await readFile(path.join(root,file.vendored)),hash=createHash('sha256').update(bytes).digest('hex');if(hash!==file.sha256)violations.push({source:source.project,file:file.vendored,error:'hash mismatch'});vendored++;}}
const wdaCommit=(await readFile(path.join(root,'vendor/WebDriverAgent/UPSTREAM_COMMIT'),'utf8')).trim();if(!/^[a-f0-9]{40}$/.test(wdaCommit))violations.push({source:'Appium WebDriverAgent',error:'invalid pinned commit'});for(const file of ['vendor/WebDriverAgent/LICENSE','vendor/WebDriverAgent/VELA_PATCHES.md'])if(!(await readFile(path.join(root,file),'utf8')).trim())violations.push({source:'Appium WebDriverAgent',file,error:'empty provenance file'});
if(violations.length){console.error(JSON.stringify({violations},null,2));process.exitCode=1;}
else console.log(`Checked ${Object.keys(lock.packages??{}).length-1} locked package entries and ${vendored} pinned source files; no denied license identifier or source hash drift was found.`);
