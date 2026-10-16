import { randomUUID } from 'node:crypto';
import { RuleSchema, type MockRule, type Patch, type Scenario } from '@vilox/wright';
import { createScenarioWithPatcher, getField, patchValue } from '@vilox/wright';
import { digest } from '@vilox/wright';
import {bilibiliPatchValue} from './patches.js';

const viewPath = '/bilibili.app.viewunite.v1.View/View';
const sourceType = 'type.googleapis.com/bilibili.ad.v1.SourceContentDto';
const record = (value: unknown): value is Record<string, unknown> => value !== null && typeof value === 'object' && !Array.isArray(value);
const wiseAckRule=(marker:string,id:string):MockRule=>RuleSchema.parse({id:id+'_wise_ack',host:'cm.bilibili.com',path:'/cm/api/fees/wise',method:'POST',protocol:'json',mode:'event_ack',marker,body:{code:0},required:false});

/** Seed one sourceContentItem card into a captured no-ad View design baseline. */
export function createUnderPlayerScenario(input: {
  projectId: string; name: string; baseline: MockRule; fixtureItem: unknown;
  fixtureSource: string; fieldBasis: string; variantPatches?: Patch[]; caseIds: string[];
  marker?: string;
}): Scenario {
  const baseline = RuleSchema.parse(input.baseline);
  if (baseline.host !== 'grpc.biliapi.net' || baseline.path !== viewPath || baseline.protocol !== 'grpc' || baseline.mode !== 'pb_patch' || !baseline.schemaHash || !baseline.requestFields?.['/aid'] && !baseline.requestFields?.['/bvid']) throw new Error('Requires a pinned, video-bound View PB baseline');
  if (baseline.patches.length) throw new Error('Use an unmodified View baseline for ad seeding');
  if (!input.fixtureSource.trim() || !input.fieldBasis.trim() || !input.caseIds.length) throw new Error('Fixture provenance, field basis and bound cases are required');
  const body = baseline.body;
  if (!record(body)) throw new Error('View baseline must be an object');
  const cm = body.cm;
  if (cm !== undefined && !record(cm)) throw new Error('View CM must be an object');
  if (record(cm)) {
    if (cm.cmUnderPlayer !== undefined || cm.cmHalfPanel !== undefined || Array.isArray(cm.sourceContent) && cm.sourceContent.length) throw new Error('View already has another under-player ad route');
    if (cm.sourceContentItem !== undefined && !Array.isArray(cm.sourceContentItem)) throw new Error('View sourceContentItem must be a list');
    for (const existing of (cm.sourceContentItem as unknown[] | undefined) ?? []) {
      const source = record(existing) ? existing.sourceContent : undefined;
      if (!record(source) || !record(source.adContent) && source['@type'] !== sourceType) throw new Error('Cannot prove an existing View item is ad-free');
      if (record(source.adContent)) throw new Error('View already contains an ad');
    }
  }
  const original = structuredClone(input.fixtureItem);
  if (!record(original) || !record(original.sourceContent) || original.sourceContent['@type'] !== sourceType || !record(original.sourceContent.adContent)) throw new Error('Fixture must contain a typed SourceContentDto advertisement');
  const fixtureHash = digest(original);
  const variant = patchValue(original, input.variantPatches ?? []);
  if (!record(variant) || !record(variant.sourceContent) || variant.sourceContent['@type'] !== sourceType || !record(variant.sourceContent.adContent)) throw new Error('Variant removed the typed advertisement');
  const source = variant.sourceContent;
  const ad = source.adContent as Record<string, unknown>;
  for (const key of ['creativeId', 'cardType']) if (ad[key] === undefined || ad[key] === null || ad[key] === '') throw new Error(`Fixture is missing ${key}`);
  for (const key of ['sourceId', 'resourceId']) if (source[key] === undefined || source[key] === null || source[key] === '') throw new Error(`Fixture is missing ${key}`);
  const marker = input.marker ?? `vilox-${randomUUID()}`;
  if (!/^vilox-[a-zA-Z0-9-]{8,80}$/.test(marker)) throw new Error('Invalid Vilox marker');
  source.requestId = marker;
  ad.adCb = marker;
  const rule: MockRule = RuleSchema.parse({ ...baseline, body:cm===undefined?{...body,cm:{}}:body, patches: [{ op: 'assert_no_view_ad', path: '/cm' }] });
  const scenario = createScenarioWithPatcher(input.projectId, input.name, [rule,wiseAckRule(marker,rule.id)], [{ ruleId: rule.id, patches: [{ op: 'add', path:'/cm/sourceContentItem', value:[variant] }] }], input.caseIds, [], bilibiliPatchValue);
  scenario.notes = JSON.stringify({kind:'under-player-view-fixture', fixtureSource:input.fixtureSource, fixtureHash, fieldBasis:input.fieldBasis, marker, variantPatches:input.variantPatches ?? [], designBaselineAdFree:!getField(body,'/cm/sourceContentItem').exists || !((cm as Record<string, unknown>).sourceContentItem as unknown[]).length});
  return scenario;
}

/** Seed one Tianma feed slot for an observed request class, preserving its cursor. */
export function createFeedAdScenario(input: {
  projectId:string; name:string; baseline:MockRule; fixtureItem:unknown; fixtureSource:string;
  fieldBasis:string; slotIndex:number; queryFields:Record<string,string>; variantPatches?:Patch[];
  caseIds:string[]; marker?:string;
}):Scenario {
  const baseline=RuleSchema.parse(input.baseline);
  if(baseline.host!=='app.bilibili.com'||baseline.path!=='/x/v2/feed/index'||baseline.method!=='GET'||baseline.protocol!=='json'||!['replace','json_patch'].includes(baseline.mode??'')||baseline.patches.length)throw new Error('Requires an unmodified Tianma feed JSON baseline');
  if(Object.keys(input.queryFields).some(key=>!['idx','pull','flush','column'].includes(key)))throw new Error('Only non-sensitive feed page selectors are allowed');
  if(input.queryFields.pull!=='true'||!('idx' in input.queryFields)&&!('flush' in input.queryFields))throw new Error('Tianma injection must target a captured pull request with an idx or flush selector');
  if(!input.fixtureSource.trim()||!input.fieldBasis.trim()||!input.caseIds.length)throw new Error('Fixture provenance, field basis and bound cases are required');
  if(!Number.isInteger(input.slotIndex)||input.slotIndex<0||input.slotIndex>50)throw new Error('Invalid feed slot index');
  const path=`/data/items/${input.slotIndex}`;
  const current=getField(baseline.body,path);
  if(!current.exists||!record(current.value)||current.value.idx===undefined||current.value.ad_info!=null||current.value.adInfo!=null)throw new Error('Selected baseline feed slot is absent, occupied or lacks a cursor');
  const original=structuredClone(input.fixtureItem);
  if(!record(original)||!record(original.ad_info)||original.card_type===undefined||original.ad_info.creative_id===undefined||original.ad_info.card_type===undefined)throw new Error('Fixture must contain a Tianma ad card');
  const fixtureHash=digest(original);
  if((input.variantPatches??[]).some(p=>!p.path.startsWith('/ad_info/')&&!p.path.startsWith('/card_type')))throw new Error('Feed variants must change only ad fields');
  const candidate=patchValue(original,input.variantPatches??[]);
  if(!record(candidate)||!record(candidate.ad_info))throw new Error('Variant removed the advertisement');
  const marker=input.marker??`vilox-${randomUUID()}`;
  if(!/^vilox-[a-zA-Z0-9-]{8,80}$/.test(marker))throw new Error('Invalid Vilox marker');
  candidate.request_id=marker;
  candidate.ad_info.ad_cb=marker;
  candidate.ad_info.request_id=marker;
  const rule=RuleSchema.parse({...baseline,mode:'json_patch',queryFields:input.queryFields,patches:[]});
  const scenario=createScenarioWithPatcher(input.projectId,input.name,[rule,wiseAckRule(marker,rule.id)],[{ruleId:rule.id,patches:[{op:'inject_feed_item',path,value:candidate}]}],input.caseIds,[],bilibiliPatchValue);
  scenario.notes=JSON.stringify({kind:'tianma-feed-fixture',fixtureSource:input.fixtureSource,fixtureHash,fieldBasis:input.fieldBasis,marker,slotIndex:input.slotIndex,queryFields:input.queryFields,variantPatches:input.variantPatches??[]});
  return scenario;
}

/** Seed one Story item in the captured pull request. Story has no Tianma idx cursor. */
export function createStoryAdScenario(input:{
  projectId:string;name:string;baseline:MockRule;fixtureItem:unknown;fixtureSource:string;
  fieldBasis:string;slotIndex:number;queryFields:Record<string,string>;variantPatches?:Patch[];
  caseIds:string[];marker?:string;
}):Scenario{
  const baseline=RuleSchema.parse(input.baseline);
  if(baseline.host!=='app.bilibili.com'||baseline.path!=='/x/v2/feed/index/story'||baseline.method!=='GET'||baseline.protocol!=='json'||!['replace','json_patch'].includes(baseline.mode??'')||baseline.patches.length)throw new Error('Requires an unmodified Story JSON baseline');
  if(Object.keys(input.queryFields).some(key=>!['pull','aid','cid','feed_status'].includes(key))||input.queryFields.pull!=='1'||!/^\d+$/.test(input.queryFields.aid??'')||!/^\d+$/.test(input.queryFields.cid??''))throw new Error('Story injection needs captured pull=1 plus aid/cid video identity');
  if(!input.fixtureSource.trim()||!input.fieldBasis.trim()||!input.caseIds.length)throw new Error('Fixture provenance, field basis and bound cases are required');
  if(!Number.isInteger(input.slotIndex)||input.slotIndex<0||input.slotIndex>50)throw new Error('Invalid Story slot index');
  const path=`/data/items/${input.slotIndex}`;
  const current=getField(baseline.body,path);
  if(!current.exists||!record(current.value)||current.value.ad_info!=null||current.value.adInfo!=null)throw new Error('Story slot is absent or occupied');
  const original=structuredClone(input.fixtureItem);
  if(!record(original)||!record(original.ad_info)||!record(original.player_args)||!original.card_goto||original.ad_info.creative_id===undefined)throw new Error('Fixture must contain a Story ad item with player args');
  const fixtureHash=digest(original);
  if((input.variantPatches??[]).some(p=>!['/ad_info','/ad_type','/player_args','/title','/cover','/uri','/card_goto','/goto'].some(prefix=>p.path===prefix||p.path.startsWith(prefix+'/'))))throw new Error('Story variants must change only ad and card fields');
  const candidate=patchValue(original,input.variantPatches??[]);
  if(!record(candidate)||!record(candidate.ad_info)||!record(candidate.player_args)||!candidate.card_goto||candidate.ad_info.creative_id===undefined)throw new Error('Variant removed the Story advertisement');
  const marker=input.marker??`vilox-${randomUUID()}`;
  if(!/^vilox-[a-zA-Z0-9-]{8,80}$/.test(marker))throw new Error('Invalid Vilox marker');
  candidate.ad_info.ad_cb=marker;
  candidate.ad_info.request_id=marker;
  const rule=RuleSchema.parse({...baseline,mode:'json_patch',queryFields:input.queryFields,patches:[]});
  const scenario=createScenarioWithPatcher(input.projectId,input.name,[rule,wiseAckRule(marker,rule.id)],[{ruleId:rule.id,patches:[{op:'inject_story_item',path,value:candidate}]}],input.caseIds,[],bilibiliPatchValue);
  scenario.notes=JSON.stringify({kind:'story-feed-fixture',fixtureSource:input.fixtureSource,fixtureHash,fieldBasis:input.fieldBasis,marker,slotIndex:input.slotIndex,queryFields:input.queryFields,variantPatches:input.variantPatches??[]});
  return scenario;
}
