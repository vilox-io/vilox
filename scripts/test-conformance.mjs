import assert from 'node:assert/strict';
import {readdir,readFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {locate,suggestLocator} from '@vilox/wright';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..','conformance','trees');
for(const name of (await readdir(root)).filter(name=>name.endsWith('.json')).sort()){
  const golden=JSON.parse(await readFile(path.join(root,name),'utf8'));
  for(const testId of ['vilox-title','vilox-input','vilox-submit','vilox-counter']){
    const matches=locate(golden.elements,{kind:'or',locators:[{resourceId:testId},{description:testId}]});assert.equal(matches.length,1,`${golden.platform}: ${testId}`);
    const locator=suggestLocator(matches[0],golden.elements);assert.ok(locator,`${golden.platform}: stable locator for ${testId}`);
    assert.deepEqual(locate(golden.elements,locator).map(element=>element.id),[matches[0].id]);
  }
  assert.equal(locate(golden.elements,{kind:'and',locators:[{role:'button'},{text:'Submit'}]}).length,1,`${golden.platform}: role and text`);
}
console.log('Android, iOS, and HarmonyOS normalized trees satisfy the shared ViloxWright Locator contract.');
