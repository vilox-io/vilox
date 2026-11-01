import test from "node:test";
import assert from "node:assert/strict";
import {mkdtemp,writeFile,readFile,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {collect} from "../dist/runner.js";
import * as author from "../dist/index.js";

test("inline TypeScript collection freezes its real code, relative source imports and data assets",async()=>{
 const root=await mkdtemp(join(tmpdir(),"vilox-typescript-source-"));
 try{
  await writeFile(join(root,"payload.json"),'{"expected":"original"}');
  await writeFile(join(root,"helper.ts"),`import {data} from '@vilox/test';export const read=()=>data.json('payload.json');`);
  const source=`import {test} from '@vilox/test';import {read} from './helper';test('inline',{requires:{}},async()=>{if(read().expected!=='original')throw Error('not frozen')});`;
  await writeFile(join(root,"input.json"),JSON.stringify({root,entryPoints:[],source}));
  await collect(join(root,"input.json"),join(root,"snapshot.json"));
  const snapshot=JSON.parse(await readFile(join(root,"snapshot.json"),"utf8"));
  assert.equal(snapshot.manifest[0].file,"__vilox_draft__.vilox.ts");
  assert.equal(snapshot.sourceGraph["__vilox_draft__.vilox.ts"],author.hash(source));assert.ok(snapshot.sourceGraph["helper.ts"]);
  assert.equal(Buffer.from(snapshot.assets["payload.json"].base64,"base64").toString(),'{"expected":"original"}');
  assert.equal(Object.hasOwn(snapshot,"flowSelectors"),false);
  for(const name of ["flow","parseFlow","inlineFlow","executeFlow","flowToTS","flowOptions"])assert.equal(Object.hasOwn(author,name),false);
 }finally{await rm(root,{recursive:true,force:true})}
});
