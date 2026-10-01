import {readFile,realpath,stat} from 'node:fs/promises';
import path from 'node:path';
import {z} from 'zod';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
const execFileAsync=promisify(execFile);
import {Store,id,bytesHash} from './store.js';
import {runCommand} from './devices.js';
import type {Project} from './contracts.js';

const evidenceRef=z.array(z.string()).default([]).describe('IDs of source-code evidence records returned by vela_search_code or vela_read_code for this task only. Do not use requirement IDs, source topic IDs or source document IDs here. Use [] for analysis based only on user requirements; quote those in requirements.sourceId and requirements.quote.');
export const AnalysisSchema=z.object({
 summary:z.string().min(1).max(1600).refine(s=>!s.trim().startsWith('{')&&!s.trim().startsWith('['),'Summary must be concise prose, not an embedded JSON document'),
 requirements:z.array(z.object({id:z.string(),title:z.string().max(160),expected:z.string().max(1200).describe('One independently falsifiable expected outcome. Split conjunctions such as visible and editable into separate requirements with their own IDs; do not merge distinct UI, network or event assertions.'),basis:z.enum(['specified','hypothesis','question']),sourceId:z.string().describe('Topic ID from vela_read_source, not a source-code evidence ID.'),quote:z.string().min(1).max(1600)}).strict()).min(1).max(40),
 risks:z.array(z.object({title:z.string(),reason:z.string(),category:z.enum(['normal','boundary','exception','state','regression']),evidenceIds:evidenceRef})).max(16).default([]),
 dataNeeds:z.array(z.object({goal:z.string(),strategy:z.enum(['live','generated']),fields:z.array(z.string()),dependencies:z.array(z.string()),evidenceIds:evidenceRef})).max(16).default([]),
 questions:z.array(z.object({question:z.string().max(400),reason:z.string().max(1000),requirementIds:z.array(z.string())})).max(12).default([]),
 evidenceIds:evidenceRef,
}).strict();
export type Analysis=z.infer<typeof AnalysisSchema>;
const allowed=/\.(kt|kts|java|swift|m|mm|h|hpp|cpp|c|proto|ts|tsx|js|jsx|py|go|rs|md|xml|gradle|json)$/i;
function permitted(file:string){return allowed.test(file)&&!/(^|\/)(\.git|node_modules|build|dist|vendor|\.env[^/]*|[^/]*(?:secret|credential|token|private[-_]?key)[^/]*)(\/|$)/i.test(file)&&!file.split('/').some(p=>p==='..'||p.startsWith('.'));}
export class Research {
 constructor(private store:Store){}
 private async project(task:any){const project=await this.store.get<Project>('projects',task.projectId);if(!task.repositoryPath)throw new Error('项目未配置代码目录；可仅根据需求分析，不能假称已阅读实现');return{project,root:await realpath(task.repositoryPath)};}
 async snapshot(task:any){
  const {root}=await this.project(task);
  const git=async(args:string[])=>(await runCommand('git',['-C',root,...args])).toString().trim();
  const top=await git(['rev-parse','--show-toplevel']);if(await realpath(top)!==root)throw new Error('代码目录必须是明确的 Git 工作树根目录');
  const head=await git(['rev-parse','HEAD']);const branch=await git(['branch','--show-current']);
  const files=(await git(['diff','HEAD','--name-only'])).split('\n').filter(permitted);
  return{root,head,branch,changedFiles:files,scope:'tracked working-tree changes; untracked files are not treated as changes'};
 }
 async query(task:any,query:string,directory?:string,routeRoots:string[]=[]){
  const snapshot=await this.snapshot(task);if(!query.trim()||query.length>180)throw new Error('请输入不超过 180 字的源码查询');
  if(directory&&(path.isAbsolute(directory)||directory==='.'||directory.split('/').some(p=>p==='..'||p.startsWith('.'))))throw new Error('查询子目录必须在当前项目内');
  const requested=directory?[directory]:routeRoots;const roots:string[]=[];
  for(const relative of requested){try{const root=await realpath(path.resolve(snapshot.root,relative));if(!root.startsWith(snapshot.root+path.sep))throw new Error('查询目录越界');if(!(await stat(root)).isDirectory())throw new Error('查询范围不是目录');roots.push(root);}catch(e:any){if(e.code!=='ENOENT')throw e;}}
  if(!roots.length){if(task.contextProvider==='kntr-oops'||directory)throw new Error('当前导航或指定子目录没有可读取的源码范围；未扩展为全仓搜索');roots.push(snapshot.root);}
  let output='';try{output=(await execFileAsync('rg',['--json','--fixed-strings','--max-count','8',...['*.kt','*.kts','*.java','*.swift','*.m','*.mm','*.h','*.proto','*.ts','*.tsx','*.js','*.py','*.go','*.md','*.xml','*.json'].flatMap(g=>['--glob',g]),...['node_modules','build','dist','vendor'].flatMap(g=>['--glob','!**/'+g+'/**']),...['*secret*','*credential*','*token*','*private*key*'].flatMap(g=>['--iglob','!'+g]),'--',query,...roots],{timeout:15000,maxBuffer:8*1024*1024})).stdout;}catch(e:any){if(e.code!==1)throw new Error('源码查询失败或结果过大，请缩小查询范围');}
  const matches=output.split('\n').filter(Boolean).map(l=>JSON.parse(l)).filter(e=>e.type==='match').filter(e=>permitted(path.relative(snapshot.root,e.data.path.text))).slice(0,60).map(e=>({file:path.relative(snapshot.root,e.data.path.text),line:e.data.line_number,text:String(e.data.lines.text).slice(0,600)}));
  const evidence={id:id('code'),taskId:task.id,projectId:task.projectId,kind:'search',snapshot,query,searchRoots:roots.map(root=>path.relative(snapshot.root,root)||'.'),matches,at:new Date().toISOString()};await this.store.put('research',evidence.id,evidence,true);return evidence;
 }
 async read(task:any,file:string,startLine=1,count=100){
  const snapshot=await this.snapshot(task);if(!permitted(file)||path.isAbsolute(file))throw new Error('仅可读取项目内指定的源码文件');
  const target=await realpath(path.resolve(snapshot.root,file));if(!target.startsWith(snapshot.root+path.sep))throw new Error('源码路径越界');
  if((await stat(target)).size>1024*1024)throw new Error('文件过大；请先缩小源码范围');
  const bytes=await readFile(target);const lines=bytes.toString('utf8').split('\n');
  const evidence={id:id('code'),taskId:task.id,projectId:task.projectId,kind:'file',snapshot,file,hash:bytesHash(bytes),startLine,totalLines:lines.length,text:lines.slice(startLine-1,startLine-1+count).join('\n').slice(0,24000),at:new Date().toISOString()};await this.store.put('research',evidence.id,evidence,true);return evidence;
 }
 async save(task:any,input:unknown,context?:unknown){
  const analysis=AnalysisSchema.parse(input);const source=await this.store.get<any>('sources',task.sourceId);
  if(new Set(analysis.requirements.map(r=>r.id)).size!==analysis.requirements.length)throw new Error('要求编号重复');
  for(const r of analysis.requirements){
   let topic=source.topics.find((t:any)=>t.id===r.sourceId);
   if(!topic&&r.sourceId===task.sourceId){
    const matches=source.topics.filter((t:any)=>[t.text,t.notes??''].some((text:string)=>text.includes(r.quote)));
    if(matches.length===1){topic=matches[0];r.sourceId=topic.id;}
   }
   if(!topic||![topic.text,topic.notes??''].some((text:string)=>text.includes(r.quote)))throw new Error('要求必须引用原文中实际存在的片段及其唯一主题 ID');
   if(r.basis==='specified'&&(!r.expected.trim()||!r.quote.includes(r.expected)))throw new Error('明确预期必须直接摘自引用原文；推导结果请标为假设');
  }
  for(const q of analysis.questions)if(q.requirementIds.some(id=>!analysis.requirements.some(r=>r.id===id)))throw new Error('问题引用了未知要求');
  for(const key of new Set([...analysis.evidenceIds,...analysis.risks.flatMap(r=>r.evidenceIds),...analysis.dataNeeds.flatMap(r=>r.evidenceIds)])){
   if(key===task.sourceId||source.topics.some((topic:any)=>topic.id===key))throw new Error(`evidenceIds 中的 ${key} 是需求来源 ID，不是源码证据。需求依据应保留在 requirements.sourceId/quote；未读取源码时，各 evidenceIds 填 []，然后重新保存分析。`);
   let e:any;try{e=await this.store.get('research',key);}catch(error:any){if(error.code!=='ENOENT')throw error;throw new Error(`源码证据 ${key} 不存在于本地记录。evidenceIds 只能引用本任务读取源码后返回的记录 ID；仅依据需求时填写 []，不要伪造证据。`);}
   if(e.taskId!==task.id||e.projectId!==task.projectId)throw new Error('分析引用了其他任务的源码证据');
  }
  const report={...analysis,...(context?{context}:{}),id:id('analysis'),projectId:task.projectId,taskId:task.id,sourceId:task.sourceId,sourceHash:source.hash,createdAt:new Date().toISOString()};await this.store.put('analyses',report.id,report,true);return report;
 }
}
