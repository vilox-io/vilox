import {readFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {licenseAllowed,licenseExceptions} from './license-policy.mjs';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');

const exceptions=licenseExceptions(JSON.parse(await readFile(path.join(root,'third_party/license-exceptions.json'),'utf8')));

// Resolve a package's license. lockfile entries sometimes omit `license`; recover
// it from the installed package.json (string, {type}, or legacy `licenses[]`)
// before giving up, so a real declaration is not misread as "missing".
async function resolveLicense(location,entry){
  if(typeof entry.license==='string'&&entry.license)return entry.license;
  if(Array.isArray(entry.licenses))return entry.licenses.map(x=>x.type||x).filter(Boolean).join(' OR ');
  try{
    const pj=JSON.parse(await readFile(path.join(root,location,'package.json'),'utf8'));
    if(typeof pj.license==='string')return pj.license;
    if(pj.license&&typeof pj.license==='object'&&pj.license.type)return pj.license.type;
    if(Array.isArray(pj.licenses))return pj.licenses.map(x=>x.type||x).filter(Boolean).join(' OR ');
  }catch{/* not installed on this platform; handled by caller */}
  return '';
}

const lock=JSON.parse(await readFile(path.join(root,'package-lock.json'),'utf8'));
const violations=[];
const exceptionHits=new Set();
let scanned=0,skippedUninstalled=0,clearedByException=0;

for(const [location,entry] of Object.entries(lock.packages??{})){
  if(!location.startsWith('node_modules/')||entry.link)continue;
  const name=location.replace(/^.*node_modules\//,'');
  const license=await resolveLicense(location,entry);
  // Skip only an absent optional package whose OS/CPU explicitly excludes this
  // host. Installed or unclassified packages without a license always fail.
  if(!license&&entry.optional){
    const matches=(values,actual)=>!Array.isArray(values)||(!values.includes('!'+actual)&&(values.includes(actual)||values.includes('any')||values.every(value=>value.startsWith('!'))));
    let absent=false;try{await readFile(path.join(root,location,'package.json'));}catch(error){if(error.code==='ENOENT')absent=true;else throw error;}
    if(absent&&(!matches(entry.os,process.platform)||!matches(entry.cpu,process.arch))){skippedUninstalled++;continue;}
  }
  scanned++;
  if(licenseAllowed(license))continue;
  const key=name+'@'+entry.version,allow=exceptions.get(key);
  if(allow&&licenseAllowed(license,allow)){exceptionHits.add(key);clearedByException++;continue;}
  violations.push({location,version:entry.version,license:license||'(no declaration found)'});
}

// Every pinned exception must still be necessary for that exact locked version.
for(const key of exceptions.keys()){
  if(!exceptionHits.has(key))violations.push({exception:key,error:'license exception matched no locked package or is no longer needed; remove it from third_party/license-exceptions.json'});
}

const sources=JSON.parse(await readFile(path.join(root,'third_party/source-lock.json'),'utf8'));let vendored=0;
for(const source of sources.sources??[]){if(!source.license||!licenseAllowed(source.license))violations.push({source:source.project,license:source.license??'missing'});for(const file of source.files??[]){const bytes=await readFile(path.join(root,file.vendored)),hash=createHash('sha256').update(bytes).digest('hex');if(hash!==file.sha256)violations.push({source:source.project,file:file.vendored,error:'hash mismatch'});vendored++;}}

const wdaCommit=(await readFile(path.join(root,'vendor/WebDriverAgent/UPSTREAM_COMMIT'),'utf8')).trim();if(!/^[a-f0-9]{40}$/.test(wdaCommit))violations.push({source:'Appium WebDriverAgent',error:'invalid pinned commit'});for(const file of ['vendor/WebDriverAgent/LICENSE','vendor/WebDriverAgent/VILOX_PATCHES.md'])if(!(await readFile(path.join(root,file),'utf8')).trim())violations.push({source:'Appium WebDriverAgent',file,error:'empty provenance file'});

if(violations.length){console.error(JSON.stringify({violations},null,2));process.exitCode=1;}
else console.log(`Checked ${scanned} locked package entries (${clearedByException} cleared by reviewed exception, ${skippedUninstalled} off-platform optional entries skipped) and ${vendored} pinned source files; every declared license satisfies the approved policy and no source hash drifted.`);
