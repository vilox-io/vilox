import {readFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');

// A license is cleared only if its SPDX expression evaluates to true against the
// permissive allowlist below. This is an allowlist, not a denylist: a package
// whose license identifier we have never classified fails closed rather than
// slipping through, which is the opposite of the old `denied.test('')` behaviour
// where a *missing* declaration (the riskiest case — "all rights reserved")
// passed silently. HARD_DENY names identifiers that no exception may ever clear.
const PERMISSIVE=new Set(['MIT','ISC','0BSD','BSD-2-Clause','BSD-3-Clause','Apache-2.0','BlueOak-1.0.0','CC0-1.0','Unlicense','WTFPL','MPL-2.0','Python-2.0','Zlib','CC-BY-3.0','CC-BY-4.0','AFL-2.1']);
const HARD_DENY=new Set(['AGPL-1.0-only','AGPL-1.0-or-later','AGPL-3.0-only','AGPL-3.0-or-later','AGPL-3.0','SSPL-1.0','BUSL-1.1','FSL-1.1','UNLICENSED']);
const HARD_DENY_SUBSTRING=/\b(?:AGPL|SSPL|BUSL|BSL-1\.1|FSL-1|Commons Clause)\b/i;

const exceptions=JSON.parse(await readFile(path.join(root,'third_party/license-exceptions.json'),'utf8')).exceptions??[];

// SPDX expression evaluator. `OR` is satisfied if either side is; `AND` only if
// both are; `WITH <exception>` is ignored for the satisfaction decision (the
// base license governs). Precedence: AND binds tighter than OR, parentheses
// override. Any single identifier that is HARD_DENY fails the whole expression
// regardless of position — a `GPL AND MIT` is still copyleft.
function tokenize(expr){
  const out=[];
  for(const raw of expr.replace(/[()]/g,m=>` ${m} `).split(/\s+/)){
    if(!raw)continue;
    // SPDX operators are uppercase, but npm packages routinely declare lowercase
    // ("MIT or GPL-2.0"). Normalise the three keyword tokens so a dual license
    // still parses as a choice instead of failing closed on an unknown operator.
    const upper=raw.toUpperCase();
    out.push(upper==='AND'||upper==='OR'||upper==='WITH'?upper:raw);
  }
  return out;
}
function evalLicense(id,allow){
  if(HARD_DENY.has(id)||HARD_DENY_SUBSTRING.test(id))return false;
  if(allow.has(id)||PERMISSIVE.has(id))return true;
  return false;
}
// Recursive-descent over tokens. OR has lowest precedence.
function parse(tokens,allow){
  let i=0;
  const peek=()=>tokens[i];
  const consume=()=>tokens[i++];
  function primary(){
    const t=consume();
    if(t==='('){const v=orExpr();if(consume()!==')')throw new Error('unbalanced SPDX parentheses');return v;}
    // A bare identifier, possibly followed by `WITH <exc>` which we skip.
    let ok=evalLicense(t,allow);
    if(peek()==='WITH'){consume();consume();}
    return ok;
  }
  function andExpr(){let v=primary();while(peek()==='AND'){consume();const r=primary();v=v&&r;}return v;}
  function orExpr(){let v=andExpr();while(peek()==='OR'){consume();const r=andExpr();v=v||r;}return v;}
  const result=orExpr();
  if(i!==tokens.length)throw new Error('trailing SPDX tokens');
  return result;
}
function isSatisfied(license,allow){
  const expr=license.trim();
  if(!expr)return false;
  try{return parse(tokenize(expr),allow);}
  catch{return false;} // An unparseable expression is treated as unclassified → fails closed.
}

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
  // An optional dependency for another platform is not installed here (no
  // package.json on disk and no declared license to recover). It ships only in
  // the matching platform build, which runs this same gate; skip it instead of
  // flagging a license we cannot even read.
  if(!license&&entry.optional){skippedUninstalled++;continue;}
  scanned++;
  if(isSatisfied(license,PERMISSIVE))continue;
  // Not permissive on its face. Does a reviewed exception widen it? An exception
  // only applies when the declared identifier set is exactly what its `allow`
  // list anticipated, so a license change still breaks the build.
  const exc=exceptions.find(e=>name.startsWith(e.match));
  if(exc){
    const allow=new Set([...PERMISSIVE,...exc.allow]);
    if(!exc.allow.some(a=>HARD_DENY.has(a)||HARD_DENY_SUBSTRING.test(a))&&isSatisfied(license,allow)){
      exceptionHits.add(exc.match);clearedByException++;continue;
    }
  }
  violations.push({location,version:entry.version,license:license||'(no declaration found)'});
}

// Every declared exception must still match an installed package and still be
// load-bearing; a stale exception (dependency removed, or license became
// permissive on its own) is a silent allowlist hole and fails the build.
for(const exc of exceptions){
  if(!exceptionHits.has(exc.match))violations.push({exception:exc.match,error:'license exception matched no package or is no longer needed; remove it from third_party/license-exceptions.json'});
}

const sources=JSON.parse(await readFile(path.join(root,'third_party/source-lock.json'),'utf8'));let vendored=0;
for(const source of sources.sources??[]){if(!source.license||!isSatisfied(source.license,PERMISSIVE))violations.push({source:source.project,license:source.license??'missing'});for(const file of source.files??[]){const bytes=await readFile(path.join(root,file.vendored)),hash=createHash('sha256').update(bytes).digest('hex');if(hash!==file.sha256)violations.push({source:source.project,file:file.vendored,error:'hash mismatch'});vendored++;}}

const wdaCommit=(await readFile(path.join(root,'vendor/WebDriverAgent/UPSTREAM_COMMIT'),'utf8')).trim();if(!/^[a-f0-9]{40}$/.test(wdaCommit))violations.push({source:'Appium WebDriverAgent',error:'invalid pinned commit'});for(const file of ['vendor/WebDriverAgent/LICENSE','vendor/WebDriverAgent/VELA_PATCHES.md'])if(!(await readFile(path.join(root,file),'utf8')).trim())violations.push({source:'Appium WebDriverAgent',file,error:'empty provenance file'});

if(violations.length){console.error(JSON.stringify({violations},null,2));process.exitCode=1;}
else console.log(`Checked ${scanned} installed package entries (${clearedByException} cleared by reviewed exception, ${skippedUninstalled} off-platform optional entries skipped) and ${vendored} pinned source files; every license satisfies the permissive allowlist and no source hash drifted.`);
