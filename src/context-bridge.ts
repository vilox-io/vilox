import {readFile,realpath,access} from 'node:fs/promises';
import path from 'node:path';import os from 'node:os';import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {bytesHash} from './store.js';
const exec=promisify(execFile);
export const ROUTE_CLI_SHA256='831bb469c805d80c9a5eb8cbb6954aab947dc7b7251548fa1cc13eef1700950a';
const routeRelative='srcs/app/ad/.knowledge/query.py';
const owner='skills/ad-cyborg-query/SKILL.md';
const contracts=new Set([owner,'references/workflows/query.md','references/routing/loading.md','references/routing/routing.md','references/knowledge/requirement-context.md','references/knowledge/layered-sources.md','references/providers/providers.md','references/providers/registry.json','references/contracts/contracts.md']);
type Binding={id:string;kind?:string;contextProvider?:string;repositoryPath?:string};
type KnowledgeRead={documentId:string;title:string;sourceVersion?:string;full:boolean;blocks:number[]};
type Receipt={ownerAttempted:boolean;ownerLoaded:boolean;knowledgeAttempted:boolean;knowledgeAvailable:boolean;knowledgeSearchSucceeded:boolean;knowledgeLastFailure:boolean;navigationSucceeded:boolean;documents:Set<string>;outlines:Set<string>;reads:Map<string,KnowledgeRead>;knowledgeFailures:Map<string,string>;routeIds:Set<string>;prefixes:Set<string>;routeAttempted:boolean;limitations:string[]};
export class ContextBridge {
 private receipts=new Map<string,Receipt>();
 constructor(private options:{oopsRoot?:string;python?:string;minions?:string}={}){}
 private state(task:Binding){let r=this.receipts.get(task.id);if(!r){r={ownerAttempted:false,ownerLoaded:false,knowledgeAttempted:false,knowledgeAvailable:false,knowledgeSearchSucceeded:false,knowledgeLastFailure:false,navigationSucceeded:false,documents:new Set(),outlines:new Set(),reads:new Map(),knowledgeFailures:new Map(),routeIds:new Set(),prefixes:new Set(),routeAttempted:false,limitations:[]};this.receipts.set(task.id,r);}return r;}
 private bound(task:Binding){if(task.contextProvider!=='kntr-oops')throw new Error('项目没有选择 OOPS 上下文入口');}
 async contract(task:Binding,file=owner){
  this.bound(task);if(!contracts.has(file))throw new Error('只允许读取已安装的固定查询 Owner 契约及必要引用');
  if(file===owner)this.state(task).ownerAttempted=true;
  try{
  const root=await realpath(this.options.oopsRoot??process.env.MTEST_OOPS_ROOT??path.join(os.homedir(),'.codex/plugins/cache/personal/ad-cyborg-oops/2.1.1'));
  const target=await realpath(path.join(root,file));if(!target.startsWith(root+path.sep))throw new Error('Owner 契约路径越界');
  const content=await readFile(target);if(file===owner)this.state(task).ownerLoaded=true;
  return{owner:'ad-cyborg-query',package:'ad-cyborg-oops',file,sha256:bytesHash(content),content:content.toString('utf8'),invocation:'Read the actual installed owner contract; loading this file alone is not proof that its workflow was completed.'};
  }catch(e:any){if(e.code!=='ENOENT')throw e;const message='已安装的 OOPS 查询 Owner 或引用文件不可用；不能宣称已执行其流程。';if(!this.state(task).limitations.includes(message))this.state(task).limitations.push(message);return{status:'unavailable',owner:'ad-cyborg-query',file,message};}
 }
 private requireOwner(task:Binding){this.bound(task);if(!this.state(task).ownerLoaded)throw new Error('先加载实际安装的 ad-cyborg-query Owner 契约');}
 async route(task:Binding,input:{operation:'route'|'search'|'source'|'diff';query?:string;paths?:string[];base?:string;head?:string;expand?:boolean}){
  this.state(task).navigationSucceeded=false;this.requireOwner(task);if(task.kind==='analyze'&&!this.state(task).knowledgeAttempted)throw new Error('业务测试分析先按 Owner 契约读取知识索引，再定位源码；读取失败需明确记录');if(!task.repositoryPath)throw new Error('项目没有绑定 KNTR 工作树');
  const root=await realpath(task.repositoryPath),script=await realpath(path.join(root,routeRelative));if(!script.startsWith(root+path.sep))throw new Error('导航 CLI 路径越界');
  const routeData=await realpath(path.join(root,'srcs/app/ad/.knowledge/routes.json'));if(!routeData.startsWith(root+path.sep))throw new Error('导航数据路径越界');
  if(bytesHash(await readFile(script))!==ROUTE_CLI_SHA256)throw new Error('导航 CLI 版本不在已审查绑定中；未执行项目脚本，请更新适配绑定后重试');
  const args=['-I',script,'--repo-root',root,input.operation];
  const text=(s:string|undefined)=>{if(!s||s.length>500||s.startsWith('-')||s.includes('\0'))throw new Error('无效的只读查询参数');return s;};
  if(input.operation==='route'||input.operation==='search')args.push(text(input.query));
  else if(input.operation==='source'){if(!input.paths?.length||input.paths.length>30)throw new Error('需要 1–30 个源码路径');args.push(...input.paths.map(text));}
  else args.push(text(input.base),text(input.head));
  if(input.operation==='route'&&input.expand)args.push('--expand');args.push('--format','json');
  this.state(task).routeAttempted=true;this.state(task).navigationSucceeded=false;
  try{
   const output=await exec(this.options.python??process.env.MTEST_PYTHON_PATH??'python3',args,{cwd:root,timeout:15000,maxBuffer:2*1024*1024});
   const result=JSON.parse(output.stdout);if(result.schema_version!==1)throw new Error('不支持的上游导航协议版本');
   const receipt=this.state(task);
   const resolved=input.operation==='route'&&typeof result.route?.route_id==='string'?[result.route.route_id]:['source','diff'].includes(input.operation)&&Array.isArray(result.matches)?result.matches.map((m:any)=>m.route_id).filter((v:unknown)=>typeof v==='string'):[];
   if(resolved.length){const prefixes=Array.isArray(result.route?.path_prefixes)?result.route.path_prefixes:(result.matches??[]).map((m:any)=>{if(typeof m.path!=='string')throw new Error('无效上游路径');return path.dirname(m.path);});for(const key of resolved)receipt.routeIds.add(key);for(const prefix of prefixes)if(typeof prefix==='string'&&prefix!=='.'&&!path.isAbsolute(prefix)&&!prefix.split('/').includes('..'))receipt.prefixes.add(prefix);receipt.navigationSucceeded=true;}else if(input.operation!=='search'){const message='上游导航没有返回已解析路由；不放行未定位的源码搜索';if(!receipt.limitations.includes(message))receipt.limitations.push(message);}
   return{provider:'KNTR .knowledge/query.py',scope:'source-navigation-only',sourceVerificationRequired:true,result};
  }catch(e:any){const message='上游导航失败或歧义未解决；不以全文搜索替代';if(!this.state(task).limitations.includes(message))this.state(task).limitations.push(message);if(e.stderr&&/^ERROR:/.test(e.stderr.trim()))throw new Error(e.stderr.trim().slice(0,1000));throw new Error('上游源码导航 CLI 未成功返回有效结果；未使用自建索引或全文检索替代');}
 }
 async knowledge(task:Binding,input:{operation:'search'|'outline'|'blocks'|'get'|'documents';folderId?:string;query?:string;documentId?:string;range?:string;limit?:number;spaceId?:string}){
  this.requireOwner(task);const receipt=this.state(task);
  const args=['zhiliao',input.operation];
  if(input.operation==='search'){
   if(!input.query?.trim()||input.query.length>300||input.query.startsWith('-'))throw new Error('无效的知识查询');
   args.push(input.query,'--source','doc','--limit',String(input.limit??5));
   if(input.spaceId){if(!/^[\w,-]+$/.test(input.spaceId))throw new Error('无效空间 ID');args.push('--space-id',input.spaceId);}
  }else if(input.operation==='documents'){
   if(!/^fd_[A-Za-z0-9_-]+$/.test(input.folderId??''))throw new Error('需要已声明同组资料的叶子文件夹 ID');args.push(input.folderId!,'--all');
  }else{
   if(!/^doc_[A-Za-z0-9_-]+$/.test(input.documentId??''))throw new Error('需要上游知了文档 ID');args.push(input.documentId!);
   if(input.operation==='blocks'){if(!/^\d+-\d+$/.test(input.range??''))throw new Error('块读取需要明确区间');args.push('--range',input.range!);}
  }
  args.push('--format','json');
  let cli=this.options.minions??process.env.MTEST_MINIONS_PATH;
  if(!cli){const installed=path.join(os.homedir(),'.local/bin/minions');try{await access(installed);cli=installed;}catch{cli='minions';}}
  const readKey=input.operation+':'+(input.documentId??input.folderId??input.query)+':'+(input.operation==='blocks'?input.range:'');
  receipt.knowledgeAttempted=true;
  try{
   const result=await exec(cli,args,{timeout:30000,maxBuffer:4*1024*1024});const data=JSON.parse(result.stdout);
   const failSchema=()=>{const error:any=new Error('Invalid upstream read shape or identity');error.contextCode='schema_drift';throw error;};
   if(!data||typeof data!=='object'||data.error||data.success===false)failSchema();
   let bodyRead=false;const sourceVersion=typeof data.version==='string'?data.version:typeof data.mtime==='string'?data.mtime:undefined;const referenceKey=(input.documentId??'')+':'+(sourceVersion??'version-unavailable');
   if(input.operation==='search'){if(!Array.isArray(data.results))failSchema();receipt.knowledgeSearchSucceeded=true;}
   else if(input.operation==='outline'){
    if(data.documentId!==input.documentId||!Array.isArray(data.outline))failSchema();receipt.outlines.add(input.documentId!);
   }else if(input.operation==='get'){
    if(data.id!==input.documentId||typeof data.markdown!=='string')failSchema();bodyRead=data.markdown.trim().length>0;
    if(bodyRead)receipt.reads.set(referenceKey,{documentId:input.documentId!,sourceVersion,title:typeof data.title==='string'?data.title:'',full:true,blocks:[]});
   }else if(input.operation==='blocks'){
    if(data.documentId!==input.documentId||!Array.isArray(data.blocks)||data.blocks.some((b:any)=>!Number.isInteger(b.index)||typeof b.markdown!=='string'))failSchema();
    const [from,to]=input.range!.split('-').map(Number);if(data.blocks.some((b:any)=>b.index<from!||b.index>to!))failSchema();
    bodyRead=data.blocks.some((b:any)=>b.type!=='heading'&&b.markdown.trim().length>0);
    if(bodyRead){const old=receipt.reads.get(referenceKey);receipt.reads.set(referenceKey,{documentId:input.documentId!,sourceVersion,title:typeof data.title==='string'?data.title:'',full:old?.full??false,blocks:[...new Set<number>([...(old?.blocks??[]),...data.blocks.map((b:any)=>b.index)])].sort((a,b)=>a-b)});}
   }else{
    if(!Number.isInteger(data.total))failSchema();
   }
   if(bodyRead){receipt.knowledgeAvailable=true;receipt.documents.add(input.documentId!);}
   receipt.knowledgeFailures.delete(readKey);if(input.operation==='get'&&bodyRead)for(const key of receipt.knowledgeFailures.keys())if(key.startsWith('blocks:'+input.documentId+':'))receipt.knowledgeFailures.delete(key);receipt.knowledgeLastFailure=receipt.knowledgeFailures.size>0;
   return{provider:'minions-cli',capability:input.operation==='search'?'knowledge.search':'knowledge.read',status:'read',bodyRead,data};
  }catch(e:any){
   const code=e.contextCode??(e.code==='ENOENT'?'missing_cli':/no such host|ENOTFOUND|EAI_AGAIN/.test(String(e.stderr))?'dns':/401|403|unauthorized|forbidden|登录已过期|重新登录/i.test(String(e.stderr))?'auth_or_permission':'provider_error');
   const target=input.documentId??input.folderId??'检索';
   const message=`知了 ${input.operation} ${target} 读取不可用（${code}）；未改用网页抓取、缓存知识或自建检索服务。`;
   receipt.knowledgeFailures.set(readKey,message);receipt.knowledgeLastFailure=true;
   return{provider:'minions-cli',status:'unavailable',code,message};
  }
 }
 assertNavigation(task:Binding){
  if(task.contextProvider!=='kntr-oops')return;
  this.requireOwner(task);const r=this.state(task);
  if(!r.navigationSucceeded)throw new Error('KNTR 先成功解析既有源码路由或有效反查结果，再核实最小源码范围；尝试失败不等于已定位');
 }
 searchRoots(task:Binding){return task.contextProvider==='kntr-oops'?[...this.state(task).prefixes]:[];}
 assertContextAttempted(task:Binding){if(task.contextProvider==='kntr-oops'&&!this.state(task).ownerAttempted)throw new Error('先读取或核实已安装的 OOPS 查询 Owner；不可静默跳过已选上下文入口');}
 summary(task:Binding){const r=this.state(task);return{provider:task.contextProvider??'generic',ownerContractAttempted:r.ownerAttempted,ownerContractLoaded:r.ownerLoaded,routeIds:[...r.routeIds],navigationSucceeded:r.navigationSucceeded,knowledgeStatus:r.knowledgeAvailable?(r.knowledgeLastFailure?'partial':'read'):r.knowledgeLastFailure?'unavailable':r.outlines.size?'outlined':r.knowledgeSearchSucceeded?'searched':'not_read',documents:[...r.documents],outlines:[...r.outlines],knowledgeReads:[...r.reads.values()],limitations:[...r.limitations,...r.knowledgeFailures.values()],scope:'task evidence references only; no copied knowledge index or business context cache'};}
 forget(taskId:string){this.receipts.delete(taskId);}
}
