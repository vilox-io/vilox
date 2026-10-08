import {mkdir,writeFile,copyFile,readFile,stat} from 'node:fs/promises';
import {createReadStream,constants} from 'node:fs';
import {createHash} from 'node:crypto';
import path from 'node:path';
import type {Store} from './store.js';
import type {WorkspaceConnection} from './workspace-connection.js';
import {reportTrace} from './report-trace.js';
const html=(value:unknown)=>String(value??'').replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;').replaceAll("'",'&#39;');
async function hashFile(file:string){const hash=createHash('sha256');for await(const chunk of createReadStream(file))hash.update(chunk);return hash.digest('hex');}
export async function exportReport(store:Store,id:string,directory:string){
 return writeReportExport(await reportTrace(store,id),id,directory,async(source,output)=>{const owned=await store.ownedArtifact(source);await copyFile(owned.path,output,constants.COPYFILE_EXCL);});
}
export async function exportRemoteReport(connection:WorkspaceConnection,id:string,directory:string){
 if(!connection.artifact)throw new Error('DeviceHost artifact transport is unavailable');
 const trace=await connection.call<Awaited<ReturnType<typeof reportTrace>>>('report.trace',{id});
 const descriptors=await connection.call<Array<{path:string;size:number;sha256:string}>>('artifact.describe',{paths:trace.artifacts}),byPath=new Map(descriptors.map(d=>[d.path,d]));
 return writeReportExport(trace,id,directory,async(source,output)=>{const descriptor=byPath.get(source);if(!descriptor)throw new Error('DeviceHost omitted an artifact identity');await writeFile(output,await connection.artifact!(source,descriptor),{flag:'wx',mode:0o600});});
}
async function writeReportExport(trace:Awaited<ReturnType<typeof reportTrace>>,id:string,directory:string,copy:(source:string,output:string)=>Promise<void>){
 const target=path.resolve(directory);
 await mkdir(path.dirname(target),{recursive:true,mode:0o700});
 // Export always creates a new directory. Existing files are never overwritten.
 await mkdir(target,{recursive:false,mode:0o700});await mkdir(path.join(target,'files'),{mode:0o700});
 const artifacts:{source:string;file:string;size:number;sha256:string}[]=[],files=new Map<string,string>();
 const expectedHashes=new Map(Object.values(trace.evidence.screenshots??{}).map(image=>[image.path,image.sha256]));
 for(const row of trace.rows)if(row.type==='screenshot_comparison'){
  const data=row.data as Record<string,unknown>;
  for(const key of ['baseline','actual','diff'])if(typeof data[key]==='string'&&typeof data[key+'Hash']==='string'){
   const previous=expectedHashes.get(data[key] as string);if(previous&&previous!==data[key+'Hash'])throw Error('Conflicting image evidence hashes');expectedHashes.set(data[key] as string,data[key+'Hash'] as string);
  }
 }
 for(const [index,source] of trace.artifacts.entries()){
  const extension=path.extname(source),file=`files/${index.toString().padStart(4,'0')}${extension}`,output=path.join(target,file);
  await copy(source,output);const sha256=await hashFile(output),size=(await stat(output)).size;
  const expected=expectedHashes.get(source);if(expected&&expected!==sha256)throw new Error('Screenshot bytes differ from the recorded evidence hash');
  artifacts.push({source,file,size,sha256});files.set(source,file);
 }
 const asset=(source:string|undefined,label:string)=>source&&files.has(source)?`<a href="${html(files.get(source))}" download>${html(label)}</a>`:'';
 const image=(source:string|undefined,label:string)=>source&&files.has(source)?`<p>${html(label)}</p><img loading="lazy" src="${html(files.get(source))}" alt="${html(label)}">`:'';
 const rows=trace.rows.map(row=>`<details class="event" data-kind="${html(row.category)}"><summary><time>${html(row.at)}</time> <b>${html(row.type)}</b> <small>${html(row.category)}</small></summary>${image(row.baseline,'Frozen baseline')}${image(row.screenshot,'Current observation')}${image(row.diff,'Pixel difference: red changed, blue masked')}<p>${asset(row.tree,'UI tree')} ${asset(row.attachment,'Attachment')}</p><pre>${html(JSON.stringify(row.data,null,2))}</pre></details>`).join('\n');
 const checks=trace.checks.map(check=>`<article><b class="${html(check.verdict)}">${html(check.verdict)}</b> ${html(check.description)}<p>${html(check.reason)}</p><code>${html(check.evidenceIds.join(', '))}</code></article>`).join('\n');
 const document=`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; style-src 'unsafe-inline'; script-src 'unsafe-inline'"><link rel="icon" href="data:,"><title>Vela ${html(id)}</title><style>body{font:14px system-ui;max-width:1100px;margin:32px auto;padding:0 24px;color:#20304a;background:#fafbfe}h1{font-size:28px}article,.event{padding:12px;margin:10px 0;border:1px solid #dce2ec;border-radius:8px;background:white}summary{cursor:pointer}time,small,code{font-size:11px;color:#60708b}pre{white-space:pre-wrap;overflow-wrap:anywhere;font-size:12px;max-height:380px;overflow:auto}img{display:block;max-height:480px;max-width:100%;margin:12px auto}a{color:#5944bc}.passed{color:#14734b}.failed{color:#b32626}.inconclusive,.blocked{color:#956000}label{margin-right:16px}input,select{padding:8px;border:1px solid #bdc8dc;border-radius:6px}</style><h1>Vela execution evidence</h1><p>${html(trace.attempt.device.platform)} · ${html(trace.attempt.device.name)} · <b class="${html(trace.report.verdict)}">${html(trace.report.verdict)}</b></p><p>${html(id)} · cleanup: ${html(trace.attempt.cleanup?.status??'unknown')}</p><details><summary>Frozen execution configuration</summary><pre>${html(JSON.stringify(trace.spec,null,2))}</pre></details><details><summary>Evidence limits</summary><pre>${html(JSON.stringify({completeness:trace.evidence.completeness,warnings:trace.evidence.warnings},null,2))}</pre></details><p><a href="manifest.json" download>Artifact hashes</a> · <a href="trace.json" download>Structured trace</a></p><h2>Assertions</h2>${checks}<h2>Timeline</h2><label>Filter <select id="kind"><option value="">All</option>${[...new Set(trace.rows.map(row=>row.category))].map(kind=>`<option>${html(kind)}</option>`).join('')}</select></label><label>Search <input id="search" type="search"></label>${rows}<h2>All evidence</h2>${artifacts.map(item=>`<p>${asset(item.source,item.source.split('/').at(-1)!)} <code>${item.sha256}</code></p>`).join('')}<script>const filter=()=>{const kind=document.getElementById('kind').value,query=document.getElementById('search').value.toLowerCase();for(const row of document.querySelectorAll('.event'))row.hidden=Boolean(kind&&row.dataset.kind!==kind||query&&!row.textContent.toLowerCase().includes(query));};document.getElementById('kind').addEventListener('change',filter);document.getElementById('search').addEventListener('input',filter);</script></html>`;
 await writeFile(path.join(target,'trace.json'),JSON.stringify(trace,null,2),{flag:'wx',mode:0o600});
 await writeFile(path.join(target,'index.html'),document,{flag:'wx',mode:0o600});
 const manifest={format:'vela-evidence',reportId:id,artifacts,documents:await Promise.all(['index.html','trace.json'].map(async file=>({file,sha256:await hashFile(path.join(target,file))})))};
 await writeFile(path.join(target,'manifest.json'),JSON.stringify(manifest,null,2),{flag:'wx',mode:0o600});
 return{directory:target,index:path.join(target,'index.html'),manifest:path.join(target,'manifest.json'),artifacts:artifacts.length};
}
export async function verifyReportExport(directory:string){
 const root=path.resolve(directory),manifest=JSON.parse(await readFile(path.join(root,'manifest.json'),'utf8'));if(manifest.format!=='vela-evidence'||!Array.isArray(manifest.artifacts)||!Array.isArray(manifest.documents))throw Error('Invalid Vela evidence manifest');
 for(const entry of [...manifest.artifacts,...manifest.documents]){if(typeof entry.file!=='string'||!(/^(?:files\/\d{4,}\.[A-Za-z0-9]+|index\.html|trace\.json)$/.test(entry.file)))throw Error('Invalid evidence file reference');const file=path.join(root,entry.file);if(await hashFile(file)!==entry.sha256)throw Error('Evidence hash mismatch: '+entry.file);if(entry.size!==undefined&&(await stat(file)).size!==entry.size)throw Error('Evidence size mismatch: '+entry.file);}
 return{reportId:manifest.reportId,verified:true,artifacts:manifest.artifacts.length};
}
