import {parseExactJSON} from './exact-json.js';
import { spawn, type ChildProcess } from 'node:child_process';
import { execFile } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { promisify } from 'node:util';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Store } from './store.js';
import { validateScenario } from './scenarios.js';
import type { NetworkFlow, Scenario } from './contracts.js';

const exec = promisify(execFile);
export function parseMacSystemProxy(raw:string, env:NodeJS.ProcessEnv=process.env):NodeJS.ProcessEnv {
  const entry=(key:string)=>new RegExp(`^\\s*${key}\\s*:\\s*(\\S+)\\s*$`,'m').exec(raw)?.[1];
  const result:NodeJS.ProcessEnv={};
  for(const [name,scheme] of [['HTTPS_PROXY','HTTPS'],['HTTP_PROXY','HTTP']] as const){
    if(env[name]||env[name.toLowerCase()]||entry(scheme+'Enable')!=='1')continue;
    const host=entry(scheme+'Proxy'),port=Number(entry(scheme+'Port'));
    if(!host||!Number.isInteger(port)||port<1||port>65535)continue;
    try{const url=new URL(`http://${host}:${port}`);if(url.hostname)result[name]=url.toString();}catch{}
  }
  if((result.HTTP_PROXY||result.HTTPS_PROXY)&&!env.NO_PROXY&&!env.no_proxy){
    const exceptions=/ExceptionsList\s*:\s*<array>\s*\{([^}]+)\}/m.exec(raw)?.[1]??'';
    const values=[...exceptions.matchAll(/^\s*\d+\s*:\s*(\S+)\s*$/gm)].map(m=>m[1]!.replace(/^\*\./,'.'));
    result.NO_PROXY=['localhost','127.0.0.1','::1',...values].join(',');
  }
  return result;
}
async function macSystemProxyEnv(){
  if(process.platform!=='darwin')return {};
  try{const {stdout}=await exec('/usr/sbin/scutil',['--proxy'],{timeout:3000});return parseMacSystemProxy(stdout);}catch{return {};}
}

export class NetworkWorker {
  private child?: ChildProcess;
  private token = randomBytes(32).toString('hex');
  info?: { proxy: string; admin: string; ca: string };
  private starting?:Promise<{proxy:string;admin:string;ca:string}>;
  constructor(readonly store: Store, readonly runId?:string) {}
  async start() {
    if (this.info) return this.info;
    if(this.starting)return this.starting;
    this.starting=this.launch();
    try{return await this.starting;}finally{this.starting=undefined;}
  }
  private async launch() {
    const binary = process.env.MTEST_NETWORK_BINARY ?? path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../bin/mtest-network');
    const upstreamEnv=await macSystemProxyEnv();
    const child = spawn(binary, ['--data', this.store.file('network'),...(this.runId?['--archive',this.store.file('runs',this.runId,'network')]:[])], { env: { ...process.env,...upstreamEnv, MTEST_NETWORK_TOKEN: this.token }, stdio: ['ignore','pipe','pipe'] });
    this.child=child;
    const info = await new Promise<{proxy:string;admin:string;ca:string}>((resolve,reject)=>{
      let output='',errors=''; const timeout=setTimeout(()=>{child.kill();reject(new Error('Network worker startup timeout'));},20000);
      child.stderr?.on('data',b=>{errors=(errors+b.toString()).slice(-2000);});
      child.once('error',e=>{clearTimeout(timeout);reject(e);});
      child.once('exit',code=>{clearTimeout(timeout);this.info=undefined;reject(new Error(`Network worker exited ${code}: ${errors}`));});
      child.stdout?.on('data',b=>{output+=b.toString();if(output.includes('\n')){clearTimeout(timeout);try{resolve(JSON.parse(output.split('\n')[0]!));}catch(e){reject(e);}}});
    });
    this.info=info;return info;
  }
  async call<T>(route:string, body?:unknown):Promise<T> {
    if(!this.info) throw new Error('Network worker not started');
    const res=await fetch(`http://${this.info.admin}${route}`,{method:body===undefined?'GET':'POST',headers:{Authorization:`Bearer ${this.token}`,'Content-Type':'application/json'},...(body===undefined?{}:{body:JSON.stringify(body)}),signal:AbortSignal.timeout(route.startsWith('/bsr/')?120000:15000)});
    const value:any=parseExactJSON(await res.text());if(!res.ok)throw new Error(value.error || `Network error ${res.status}`);return value;
  }
  async activate(scenario:Scenario,schemaPath?:string) {
    validateScenario(scenario);await this.start();
    if(schemaPath)await this.call('/schema',{path:schemaPath});
    return this.call('/activate',{id:scenario.id,rules:scenario.rules,strictHosts:scenario.strictHosts});
  }
  flows(){return this.call<{flows:NetworkFlow[];inflight:number;droppedFlows:number;scenarioId:string;archiveError?:string}>('/flows');}
  snapshot(){return this.call<{flows:NetworkFlow[];inflight:number;droppedFlows:number;scenarioId:string;archiveError?:string;observedRequestsComplete:boolean}>('/flows/full');}
  stop(){this.child?.kill('SIGTERM');this.child=undefined;this.info=undefined;}
}
