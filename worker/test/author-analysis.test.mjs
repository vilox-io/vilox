import test from "node:test";
import assert from "node:assert/strict";
import {analyzeTypeScript} from "../dist/author-analysis.js";
const source=`import {test,expect,op} from '@vilox/test';
 test.beforeEach(async context=>{await context.app.terminate();await context.app.launch()});
 test.afterEach(async context=>{await context.app.terminate()});
 test('fixed',{requires:{shown:'ui'}},async context=>{await context.ui.locator({id:'button'}).click();await expect(context.ui.locator({id:'result'}),'shown').toHaveText('requirement')});`;
test("qualification proves the known SDK call graph and complete lifecycle",async()=>{
 const result=await analyzeTypeScript(source);assert.equal(result.dependencyProof,"sdk-only");assert.equal(result.tests.length,1);
 assert.deepEqual({...result.tests[0],options:undefined,title:undefined},{title:undefined,options:undefined,setup:true,cleanup:true,checks:1,modelDependent:false,dependencyProof:"sdk-only"});
});
test("ambient Node, eval, local helper callbacks, dynamic operation and aliased dispatch cannot claim SDK-only",async()=>{
 for(const body of [
  `await fetch('https://model.test')`, `await import('node:fs')`, `eval('hidden')`,
  `const api=context.ui;await api[await context.backend.get('/name')]()`,
  `await op(await context.backend.get('/operation'),{})`,
  `await context.ui.locator({id:'a'}).click().then(()=>fetch('https://model.test'))`,
 ]){
  const candidate=source.replace("await context.ui.locator({id:'button'}).click();",body+";");
  const result=await analyzeTypeScript(candidate);assert.equal(result.tests[0].dependencyProof,"unproven",body);
 }
 const external=await analyzeTypeScript(`import 'node:fs';${source}`);assert.equal(external.dependencyProof,"unproven");
 const emptyHooks=await analyzeTypeScript(source.replace('await context.app.terminate();await context.app.launch()','').replace('await context.app.terminate()',''));
 assert.equal(emptyHooks.tests[0].setup,false);assert.equal(emptyHooks.tests[0].cleanup,false);
});
test("model dependencies remain explicit and cannot become deterministic qualification evidence",async()=>{
 const result=await analyzeTypeScript(source.replace("await context.ui.locator({id:'button'}).click();","await context.agent.act('find result');"));
 assert.equal(result.tests[0].modelDependent,true);assert.equal(result.tests[0].dependencyProof,"unproven");
});

test("TypeScript syntax erasure preserves exact static config declarations without export aliases",async()=>{
 for(const config of [
  `export default {projects:[{name:'android',platform:'android',use:{retry:12}}]};`,
  `import {defineConfig} from '@vilox/test';const projects=[{name:'android',platform:'android'}];export default defineConfig({projects});`,
 ])assert.equal((await analyzeTypeScript(config)).dependencyProof,'sdk-only');
 for(const config of [
  `const config={};export {config as default};`,
  `export default await fetch('https://outside.test/config');`,
  `import config from 'node:fs';export default config;`,
 ])assert.equal((await analyzeTypeScript(config)).dependencyProof,'unproven');
});
