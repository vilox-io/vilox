import assert from 'node:assert/strict';
import { test } from 'node:test';
import { mkdtemp, writeFile, symlink } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { ProjectSchema } from '../contracts.js';
import { listAdFixtures, readAdFixture } from '../ad-fixture-catalog.js';

test('configured fixture catalog extracts only advertising items and pins source hash',async()=>{
 const root=await mkdtemp(join(tmpdir(),'mtest-fixtures-'));
 await writeFile(join(root,'feed.json'),JSON.stringify({data:{items:[{card_type:'organic'},{card_type:'cm_v2',ad_info:{card_type:3,creative_id:42}}]}}));
 await writeFile(join(root,'plain.json'),JSON.stringify({data:{items:[{card_type:'organic'}]}}));
 await symlink(join(root,'feed.json'),join(root,'alias.json'));
 const project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test',fixtureRoots:[root]});
 const entries=await listAdFixtures(project);
 assert.equal(entries.length,1);assert.equal(entries[0]!.id,'0:feed.json');
 assert.deepEqual(entries[0]!.candidates,[{kind:'tianma_feed',index:1,cardType:'3'}]);
 const item=await readAdFixture(project,'0:feed.json','tianma_feed',1);
 assert.equal(item.item.ad_info.creative_id,42);assert.equal(item.sha256,entries[0]!.sha256);
 await assert.rejects(readAdFixture(project,'0:../feed.json','tianma_feed',1),/Invalid fixture identifier/);
 await assert.rejects(readAdFixture(project,'0:alias.json','tianma_feed',1),/symlink/);
});

test('catalog preserves an unsafe creative identifier as its original JSON number token',async()=>{
 const root=await mkdtemp(join(tmpdir(),'mtest-fixtures-'));
 await writeFile(join(root,'large.json'),'{"data":{"items":[{"card_type":"cm_v2","ad_info":{"card_type":88,"creative_id":573250005689720801}}]}}');
 const project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test',fixtureRoots:[root]});
 const item=await readAdFixture(project,'0:large.json','tianma_feed',0);
 assert.deepEqual(item.item.ad_info.creative_id,{__mtest_exact_json_number__:'573250005689720801'});
});

test('Story advertising item is distinct from Tianma fixture candidates',async()=>{
 const root=await mkdtemp(join(tmpdir(),'mtest-fixtures-'));
 await writeFile(join(root,'story.json'),JSON.stringify({data:{items:[{title:'organic'},{card_goto:'av',player_args:{aid:42},ad_info:{creative_id:77,ad_cb:'old'}}]}}));
 const project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test',fixtureRoots:[root]});
 const entries=await listAdFixtures(project);
 assert.deepEqual(entries[0]!.candidates,[{kind:'story_feed',index:1,cardType:'av'}]);
 assert.equal((await readAdFixture(project,'0:story.json','story_feed',1)).item.ad_info.creative_id,77);
 await assert.rejects(readAdFixture(project,'0:story.json','tianma_feed',1),/not an advertisement/);
});

test('Search JSON payloads become explicit PB carriers without rounding IDs or reusing empty templates',async()=>{
 const root=await mkdtemp(join(tmpdir(),'mtest-search-fixtures-'));
 await writeFile(join(root,'payload.json'),'{"goto":"video_ad","linktype":"video_ad","position":3,"param":9223372036854775807,"brand_ad":{"creative_id":9223372036854775806}}');
 await writeFile(join(root,'empty.json'),'{"item":[{"cm":{"jsonStr":""}}]}');
 const p=ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test',fixtureRoots:[root]});const files=await listAdFixtures(p);assert.equal(files.length,1);assert.equal(files[0]!.candidates[0]!.kind,'search');
 const fixture=await readAdFixture(p,'0:payload.json','search',0);assert.equal(fixture.representation,'search-json-to-pb-carrier');assert.equal(fixture.item.param,'9223372036854775807');assert.equal(fixture.item.goto,'video_ad');assert.equal(fixture.item.position,3);assert.match(fixture.item.cm.jsonStr,/9223372036854775806/);
});
