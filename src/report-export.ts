import {mkdir,writeFile,copyFile,readFile,stat,lstat,realpath} from 'node:fs/promises';
import {createReadStream,constants} from 'node:fs';
import {createHash} from 'node:crypto';
import path from 'node:path';
import type {Store} from './store.js';
import type {WorkspaceConnection} from './workspace-connection.js';
import {reportTrace} from './report-trace.js';
import {z,parseExactJSON,TestReportSchema,RunAttemptSchema,RunSpecSchema,TestPlanSchema,EvidenceBundleSchema,ExecutionReceiptSchema,RuntimeBindingSchema,verifyRuntimeBinding,verifyTestDefinition,ReportBuilder} from '@vilox/wright';
import {ArtifactPathSchema} from './artifact-path.js';
import {EvidenceHashSchema,FrozenSchemaIdentitySchema,expectedEvidenceHashes} from './report-evidence.js';
const ArtifactSource=ArtifactPathSchema;
const EvidenceHash=EvidenceHashSchema;
const FrozenSchemaIdentity=FrozenSchemaIdentitySchema;
const ExportManifestSchema=z.object({
 format:z.literal('vilox-evidence'),reportId:z.string().min(1).regex(/^[A-Za-z0-9_.-]+$/),
 artifacts:z.array(z.object({source:ArtifactSource,file:z.string().regex(/^files\/\d{4,}(?:\.[A-Za-z0-9_.-]*)?$/),size:z.number().int().nonnegative().refine(Number.isSafeInteger),sha256:EvidenceHash}).strict()),
 documents:z.array(z.object({file:z.enum(['index.html','trace.json']),sha256:EvidenceHash}).strict()).length(2),
}).strict();
const ExportTraceSchema=z.object({report:TestReportSchema,attempt:RunAttemptSchema,evidence:EvidenceBundleSchema,spec:RunSpecSchema,plan:TestPlanSchema,artifacts:z.array(ArtifactSource),frozenSchema:FrozenSchemaIdentity.optional(),executionReceipt:ExecutionReceiptSchema.optional(),binding:RuntimeBindingSchema.optional(),rows:z.array(z.object({type:z.string(),data:z.unknown()}).passthrough()),checks:z.array(z.unknown()),networkFlowIds:z.array(z.string())}).passthrough();
const html=(value:unknown)=>String(value??'').replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;').replaceAll("'",'&#39;');
async function hashFile(file:string){const hash=createHash('sha256');for await(const chunk of createReadStream(file))hash.update(chunk);return hash.digest('hex');}
export async function exportReport(store:Store,id:string,directory:string){
 return writeReportExport(await reportTrace(store,id),id,directory,async(source,output)=>{const owned=await store.ownedArtifact(source);await copyFile(owned.path,output,constants.COPYFILE_EXCL);});
}
export async function exportRemoteReport(connection:WorkspaceConnection,id:string,directory:string){
 if(!connection.artifact)throw new Error('DeviceHost artifact transport is unavailable');
 const trace=await connection.call<Awaited<ReturnType<typeof reportTrace>>>('report.trace',{id});
 ArtifactPathSchema.array().parse(trace.artifacts);
 const descriptors=await connection.call<Array<{path:string;size:number;sha256:string}>>('artifact.describe',{paths:trace.artifacts}),byPath=new Map(descriptors.map(d=>[d.path,d]));
 return writeReportExport(trace,id,directory,async(source,output)=>{const descriptor=byPath.get(source);if(!descriptor)throw new Error('DeviceHost omitted an artifact identity');await writeFile(output,await connection.artifact!(source,descriptor),{flag:'wx',mode:0o600});});
}
async function writeReportExport(trace:Awaited<ReturnType<typeof reportTrace>>,id:string,directory:string,copy:(source:string,output:string)=>Promise<void>){
 const target=path.resolve(directory);
 ArtifactPathSchema.array().parse(trace.artifacts);
 await mkdir(path.dirname(target),{recursive:true,mode:0o700});
 // Export always creates a new directory. Existing files are never overwritten.
 await mkdir(target,{recursive:false,mode:0o700});await mkdir(path.join(target,'files'),{mode:0o700});
 const artifacts:{source:string;file:string;size:number;sha256:string}[]=[],files=new Map<string,string>();
 const expectedHashes=expectedEvidenceHashes(trace);
 for(const [index,source] of trace.artifacts.entries()){
  const extension=path.extname(source),file=`files/${index.toString().padStart(4,'0')}${extension}`,output=path.join(target,file);
  await copy(source,output);const sha256=await hashFile(output),size=(await stat(output)).size;
  const expected=expectedHashes.get(source);if(expected&&expected!==sha256)throw new Error('Exported artifact bytes differ from the recorded evidence hash: '+source);
  artifacts.push({source,file,size,sha256});files.set(source,file);
 }
 const asset=(source:string|undefined,label:string)=>source&&files.has(source)?`<a href="${html(files.get(source))}" download>${html(label)}</a>`:'';
 const image=(source:string|undefined,label:string)=>source&&files.has(source)?`<p>${html(label)}</p><img loading="lazy" src="${html(files.get(source))}" alt="${html(label)}">`:'';
 const rows=trace.rows.map(row=>`<details class="event" data-kind="${html(row.category)}"><summary><time>${html(row.at)}</time> <b>${html(row.type)}</b> <small>${html(row.category)}</small></summary>${image(row.baseline,'Frozen baseline')}${image(row.screenshot,'Current observation')}${image(row.diff,'Pixel difference: red changed, blue masked')}<p>${asset(row.tree,'UI tree')} ${asset(row.attachment,'Attachment')}</p><pre>${html(JSON.stringify(row.data,null,2))}</pre></details>`).join('\n');
 const checks=trace.checks.map(check=>`<article><b class="${html(check.verdict)}">${html(check.verdict)}</b> ${html(check.description)}<p>${html(check.reason)}</p><code>${html(check.evidenceIds.join(', '))}</code></article>`).join('\n');
 const document=`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; style-src 'unsafe-inline'; script-src 'unsafe-inline'"><link rel="icon" href="data:,"><title>Vilox ${html(id)}</title><style>body{font:14px system-ui;max-width:1100px;margin:32px auto;padding:0 24px;color:#20304a;background:#fafbfe}h1{font-size:28px}article,.event{padding:12px;margin:10px 0;border:1px solid #dce2ec;border-radius:8px;background:white}summary{cursor:pointer}time,small,code{font-size:11px;color:#60708b}pre{white-space:pre-wrap;overflow-wrap:anywhere;font-size:12px;max-height:380px;overflow:auto}img{display:block;max-height:480px;max-width:100%;margin:12px auto}a{color:#5944bc}.passed{color:#14734b}.failed{color:#b32626}.inconclusive,.blocked{color:#956000}label{margin-right:16px}input,select{padding:8px;border:1px solid #bdc8dc;border-radius:6px}</style><h1>Vilox execution evidence</h1><p>${html(trace.attempt.device.platform)} · ${html(trace.attempt.device.name)} · <b class="${html(trace.report.verdict)}">${html(trace.report.verdict)}</b></p><p>${html(id)} · cleanup: ${html(trace.attempt.cleanup?.status??'unknown')}</p><details><summary>Frozen execution configuration</summary><pre>${html(JSON.stringify(trace.spec,null,2))}</pre></details><details><summary>Evidence limits</summary><pre>${html(JSON.stringify({completeness:trace.evidence.completeness,warnings:trace.evidence.warnings},null,2))}</pre></details><p><a href="manifest.json" download>Artifact hashes</a> · <a href="trace.json" download>Structured trace</a></p><h2>Declared acceptance coverage</h2><pre>${html(JSON.stringify(trace.report.acceptance??{status:'not_declared'},null,2))}</pre><details><summary>Runtime binding and execution receipt</summary><pre>${html(JSON.stringify({binding:trace.binding,receipt:trace.executionReceipt},null,2))}</pre></details><h2>Assertions</h2>${checks}<h2>Timeline</h2><label>Filter <select id="kind"><option value="">All</option>${[...new Set(trace.rows.map(row=>row.category))].map(kind=>`<option>${html(kind)}</option>`).join('')}</select></label><label>Search <input id="search" type="search"></label>${rows}<h2>All evidence</h2>${artifacts.map(item=>`<p>${asset(item.source,item.source.split('/').at(-1)!)} <code>${item.sha256}</code></p>`).join('')}<script>const filter=()=>{const kind=document.getElementById('kind').value,query=document.getElementById('search').value.toLowerCase();for(const row of document.querySelectorAll('.event'))row.hidden=Boolean(kind&&row.dataset.kind!==kind||query&&!row.textContent.toLowerCase().includes(query));};document.getElementById('kind').addEventListener('change',filter);document.getElementById('search').addEventListener('input',filter);</script></html>`;
 await writeFile(path.join(target,'trace.json'),JSON.stringify(trace,null,2),{flag:'wx',mode:0o600});
 await writeFile(path.join(target,'index.html'),document,{flag:'wx',mode:0o600});
 const manifest={format:'vilox-evidence',reportId:id,artifacts,documents:await Promise.all(['index.html','trace.json'].map(async file=>({file,sha256:await hashFile(path.join(target,file))})))};
 await writeFile(path.join(target,'manifest.json'),JSON.stringify(manifest,null,2),{flag:'wx',mode:0o600});
 return{directory:target,index:path.join(target,'index.html'),manifest:path.join(target,'manifest.json'),artifacts:artifacts.length};
}
export async function verifyReportExport(directory:string){
 const root=await realpath(path.resolve(directory)),manifestFile=path.join(root,'manifest.json'),manifestInfo=await lstat(manifestFile);
 if(!manifestInfo.isFile()||manifestInfo.isSymbolicLink())throw Error('Evidence manifest is not an owned regular file');
 const manifest=ExportManifestSchema.parse(parseExactJSON(await readFile(manifestFile,'utf8')));
 const entries=[...manifest.artifacts,...manifest.documents],names=new Set(entries.map(entry=>entry.file)),sources=new Set(manifest.artifacts.map(entry=>entry.source));
 if(names.size!==entries.length||sources.size!==manifest.artifacts.length||!names.has('index.html')||!names.has('trace.json'))throw Error('Evidence manifest contains duplicate or missing document/artifact identities');
 for(const entry of entries){
  const file=path.join(root,entry.file),info=await lstat(file),resolved=await realpath(file);
  if(!info.isFile()||info.isSymbolicLink()||!resolved.startsWith(root+path.sep))throw Error('Evidence file is not an owned regular file: '+entry.file);
  if(await hashFile(file)!==entry.sha256)throw Error('Evidence hash mismatch: '+entry.file);
  if('size'in entry&&info.size!==entry.size)throw Error('Evidence size mismatch: '+entry.file);
 }
 const trace=ExportTraceSchema.parse(parseExactJSON(await readFile(path.join(root,'trace.json'),'utf8'))),{report,attempt,evidence,spec,plan}=trace;
 const titles=(await readFile(path.join(root,'index.html'),'utf8')).match(/<title>[\s\S]*?<\/title>/g);
 if(titles?.length!==1||titles[0]!==`<title>Vilox ${html(report.id)}</title>`)throw Error('Evidence HTML/report ownership differs');
 if(manifest.reportId!==report.id||report.attemptId!==attempt.id||evidence.attemptId!==attempt.id||report.evidenceBundleId!==evidence.id||attempt.evidenceBundleId!==undefined&&attempt.evidenceBundleId!==evidence.id||attempt.specId!==spec.id||attempt.projectId!==spec.projectId||attempt.planId!==spec.planId||report.projectId!==spec.projectId||report.planId!==spec.planId||plan.id!==spec.planId||plan.projectId!==spec.projectId||plan.project.appId!==spec.appId||plan.project.platform!==spec.platform||attempt.device.id!==spec.deviceId||attempt.device.platform!==spec.platform||attempt.verdict!==report.verdict)throw Error('Evidence document/report ownership differs');
 if(JSON.stringify(report.caseResults)!==JSON.stringify(attempt.results)||new Set(trace.artifacts).size!==trace.artifacts.length||sources.size!==trace.artifacts.length||trace.artifacts.some(source=>!sources.has(source))||evidence.artifacts.some(source=>!sources.has(source)))throw Error('Evidence trace/report artifact or result identities differ');
 if(trace.binding){verifyRuntimeBinding(trace.binding,plan,trace.binding.runtimeId);if(trace.binding.id!==spec.runtimeBindingId||trace.binding.hash!==spec.runtimeBindingHash||trace.binding.deviceId!==spec.deviceId)throw Error('Exported RuntimeBinding differs');}
 if(Boolean(report.executionReceiptId)!==Boolean(trace.executionReceipt)||Boolean(spec.runtimeBindingId)!==Boolean(trace.binding))throw Error('Export is missing its execution receipt or RuntimeBinding');
 const receipt=trace.executionReceipt;if(receipt&&(receipt.id!==report.executionReceiptId||receipt.attemptId!==attempt.id||receipt.definitionHash!==verifyTestDefinition(plan)||receipt.deviceId!==spec.deviceId||receipt.runtimeBindingId!==spec.runtimeBindingId||receipt.runtimeBindingHash!==spec.runtimeBindingHash||trace.binding&&receipt.hostRuntime!==trace.binding.runtimeId))throw Error('Exported execution receipt differs');
 if(report.acceptance&&JSON.stringify(new ReportBuilder().build(attempt,evidence,undefined,plan).acceptance)!==JSON.stringify(report.acceptance))throw Error('Exported acceptance coverage differs from its checks');
 const bySource=new Map(manifest.artifacts.map(entry=>[entry.source,entry]));
 for(const image of Object.values(evidence.screenshots))if(!bySource.has(image.path))throw Error('Screenshot evidence is missing from the export');
 for(const [source,hash] of expectedEvidenceHashes(trace)){const artifact=bySource.get(source);if(!artifact)throw Error('Recorded evidence artifact is missing from the export: '+source);if(artifact.sha256!==hash)throw Error('Exported artifact bytes differ from the recorded evidence hash: '+source);}
 return{reportId:manifest.reportId,verified:true,artifacts:manifest.artifacts.length};
}
