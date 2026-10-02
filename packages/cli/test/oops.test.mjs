import test from 'node:test';
import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,writeFile,readFile,rm,access} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {requireOops} from '../lib/oops.mjs';

const exec=promisify(execFile),cli=fileURLToPath(new URL('../bin/vela.mjs',import.meta.url));
const installed={pluginId:'ad-cyborg-oops@personal',installed:true,enabled:true,version:'2.1.1'};

async function fixture(fn){
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-oops-'));
  const binary=path.join(root,'host'),data=path.join(root,'inventory.json'),calls=path.join(root,'calls');
  const env={...process.env,MTEST_CODEX_PATH:binary,VELA_CLAUDE_PATH:binary,VELA_OOPS_HOST:'codex',VELA_OOPS_FIXTURE:data,VELA_OOPS_CALLS:calls};
  await writeFile(binary,'#!/usr/bin/env node\n'+
    'const fs=require("node:fs");fs.appendFileSync(process.env.VELA_OOPS_CALLS,JSON.stringify(process.argv.slice(2))+"\\n");process.stdout.write(fs.readFileSync(process.env.VELA_OOPS_FIXTURE));\n',{mode:0o700});
  const old=Object.fromEntries(Object.keys(env).filter(key=>key.startsWith('VELA_OOPS_')||['MTEST_CODEX_PATH','VELA_CLAUDE_PATH'].includes(key)).map(key=>[key,process.env[key]]));
  Object.assign(process.env,Object.fromEntries(Object.keys(old).map(key=>[key,env[key]])));
  try{await fn({root,env,data,calls,binary,inventory:value=>writeFile(data,JSON.stringify(value))});}
  finally{
    for(const [key,value] of Object.entries(old)){if(value===undefined)delete process.env[key];else process.env[key]=value;}
    await rm(root,{recursive:true,force:true});
  }
}

test('only an installed, enabled, unambiguous OOPS in the selected host satisfies the dependency',async()=>fixture(async f=>{
  for(const state of [
    {installed:[],available:[installed]},
    {installed:[{...installed,enabled:false}]},
    {installed:[{...installed,installed:false}]},
    {installed:[{...installed,version:null}]},
    {installed:[{...installed,errors:['broken installation']}]},
    {installed:[installed,installed]},
    {installed:[{...installed,pluginId:'ad-cyborg-oops@another-market'}]},
    [],
  ]){
    await f.inventory(state);await assert.rejects(requireOops(),{code:'VELA_OOPS_REQUIRED'});
  }
  await f.inventory({installed:[installed]});
  assert.deepEqual(await requireOops(),{host:'codex',pluginId:installed.pluginId,version:'2.1.1'});
  assert.ok((await readFile(f.calls,'utf8')).trim().split('\n').every(line=>line==='["plugin","list","--json"]'));
}));

test('host failures and malformed output fail closed without exposing output',async()=>fixture(async f=>{
  await writeFile(f.data,'private-value-not-json');
  await assert.rejects(requireOops(),error=>error.code==='VELA_OOPS_REQUIRED'&&!error.message.includes('private-value'));
  process.env.MTEST_CODEX_PATH=path.join(f.root,'missing');
  await assert.rejects(requireOops(),{code:'VELA_OOPS_REQUIRED'});
  await assert.rejects(requireOops({host:'unknown'}),{code:'VELA_OOPS_REQUIRED'});
}));

test('Claude uses its own installed inventory without falling back to Codex',async()=>fixture(async f=>{
  await f.inventory([{id:installed.pluginId,enabled:true,version:'2.1.1'}]);
  assert.equal((await requireOops({host:'claude'})).host,'claude');
  await f.inventory({installed:[installed]});
  await assert.rejects(requireOops({host:'claude'}),{code:'VELA_OOPS_REQUIRED'});
}));

test('public CLI rejects device/MCP/test use before creating a home; root help remains available',async()=>fixture(async f=>{
  await f.inventory({installed:[]});
  const home=path.join(f.root,'home');
  for(const args of [['devices'],['device','mcp'],['test','missing.json'],['case','validate','missing.json']]){
    await assert.rejects(exec(process.execPath,[cli,'--home',home,...args],{env:f.env}),error=>error.code===1&&error.stderr.includes('Vela 需要'));
    await assert.rejects(access(home),{code:'ENOENT'});
  }
  await rm(f.calls);
  assert.match((await exec(process.execPath,[cli,'--help'],{env:f.env})).stdout,/Vela/);
  await assert.rejects(access(f.calls),{code:'ENOENT'});
}));
