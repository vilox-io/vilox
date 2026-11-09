#!/usr/bin/env python3
"""Materialize the six selected original Android Popular draft capture assets.

The protocol rules are consumed from the reviewed offline migration output.
This does not call devices, execute old Python, recollect incoming traffic, or
qualify a case. Exact legacy field oracles run on each sealed raw capture in the
companion parent audit, since the installed decoder exposes JS numeric values.
"""
import argparse,hashlib,json
from pathlib import Path

KINDS={'test_热门cpt曝光上报':('show',['show']),'test_热门cpt严格曝光上报':('strict_show',['strict_show']),'test_热门cpt库存上报':('inventory',['show','strict_show']),'test_热门cpt点击上报':('click',['click']),'test_热门cpt关闭上报':('close',['close']),'test_热门vv改vt':('vv_vt',[])}
TEMPLATE='''import {test,expect,type TestContext,type NetworkRule} from '@vilox/test';
// Migration capture draft. Full business acceptance also requires the exact
// raw-Wise field oracle and window review described in acceptance-plan.json.
// Declared business fields are evaluated from sealed request bytes by oracle.py;
// decoded JS values are used here only for event readiness and exact counts.
const app='tv.danmaku.bili';
const spec=__SPEC__;
const uiTargets=__UI_TARGETS__;
const rules:NetworkRule[]=__RULES__;
const decoder=__DECODER__;
const wise={host:'cm.bilibili.com',path:'/cm/api/fees/wise'};
type Report=Record<string,unknown>;
function object(value:unknown):value is Report{return typeof value==='object'&&value!==null&&!Array.isArray(value)}
// ui.observe returns the canonical Observation directly; the public SDK's
// return type is unknown, so read its documented root appContext without a cast.
function observedApp(value:unknown):unknown{return object(value)?value.appContext:undefined}
async function reports(context:TestContext,flowId:string):Promise<Report[]>{
  const decoded=await context.net.decode(flowId,decoder);
  const details=decoded.output;
  if(!object(details)||details.flowId!==flowId||!Array.isArray(details.sections))throw new Error('ORIGINAL_WISE_FLOW_DETAILS_REQUIRED');
  const result:Report[]=[];
  let sectionCount=0;
  for(const section of details.sections){
    if(!object(section)||section.kind!=='advertising')continue;
    sectionCount++;
    if(section.status!=='decoded'||!object(section.data)||section.data.reportKind!=='billing'||!Array.isArray(section.data.reports))throw new Error('ORIGINAL_WISE_COMPLETE_DECODE_REQUIRED');
    for(const report of section.data.reports){
      if(!object(report))throw new Error('ORIGINAL_WISE_REPORT_REQUIRED');
      if(report.ad_cb===spec.adCb&&(spec.sourceId===null||report.src_id===spec.sourceId))result.push(report);
    }
  }
  if(!sectionCount)throw new Error('ORIGINAL_WISE_SECTION_REQUIRED');
  return result;
}
async function awaitEvents(context:TestContext,afterSeq:number):Promise<void>{
  const seen=new Set<string>(),found:Report[]=[];
  for(;;){
    const observed=await context.net.observe({match:wise,afterSeq});
    if(observed.afterSeq<afterSeq)throw new Error('ORIGINAL_WISE_CURSOR_REGRESSED');
    // A verified positive request is usable even when another terminal capture
    // in this batch has a gap. Exact counts still require the closed window.
    await context.testInfo.attach('r160-readiness-'+spec.id+'-'+observed.afterSeq,{contentType:'application/json',body:JSON.stringify({afterSeq:observed.afterSeq,complete:observed.complete,pendingFlowIds:observed.pendingFlowIds,resolvedFlowIds:observed.resolvedFlowIds,requests:observed.requests.map(request=>({flow:request.flow,evidenceRefs:request.evidenceRefs}))})});
    afterSeq=observed.afterSeq;
    for(const request of observed.requests){const id=request.flow.flowId;if(!seen.has(id)){seen.add(id);found.push(...await reports(context,id))}}
    if(spec.events.every(event=>found.some(report=>report.event===event)))return;
    // Every call consumes only later producer events, never historical polling.
  }
}

test(__TITLE__,{platforms:['android'],runtimeKinds:['simulator'],network:{},requires:__REQUIRES__},async context=>{
  __PREFLIGHT__
  await context.net.mock(rules);
  const recording=await context.net.record({match:wise});
  await context.app.terminate({expectedApp:app});
  await context.app.launch({expectedApp:app});
  const foreground=await context.ui.observe({projection:'tree'});
  const foregroundApp=observedApp(foreground);
  await expect(foregroundApp,'app_foreground').toEqual(app);
  // Value assertions record a failure but do not throw. Avoid dispatching the
  // next App input when the observed foreground belongs to the launcher.
  if(foregroundApp!==app)throw new Error('ORIGINAL_APP_FOREGROUND_REQUIRED');
  await context.ui.locator(uiTargets.popularEntry).click({app});
  await context.net.expectHit('popular_rewrite',{rule:rules[rules.length-1].id});
  // The pager retains an offscreen list with the same resource ID. Select the
  // visible business list explicitly, rather than scrolling its pager/parent.
  const popularList=context.ui.locator({id:'tv.danmaku.bili:id/recycler_view',visible:true});
  const card=popularList.getByText(spec.title,{exact:true});
  await card.scrollIntoViewIfNeeded({app,container:popularList});
  await expect(card,'original_card_visible').toBeVisible();
  __ACTION__
  __WAIT__
  const closed=await recording.stop();
  const captured=await context.net.request(wise).wait({recordingId:closed.recordingId});
  await context.testInfo.attach('r160-closed-requests-'+spec.id,{contentType:'application/json',body:JSON.stringify(captured)});
  await context.testInfo.attach('r160-source-oracle-'+spec.id,{contentType:'application/json',body:JSON.stringify({...spec,recordingId:closed.recordingId,fieldOracle:'exact raw-body Python json.loads/str audit required',qualification:'unproven; draft only'})});
  const completeWindow=closed.state==='complete'&&captured.complete&&captured.window?.recordingId===closed.recordingId;
  await expect(completeWindow,'closed_window_complete').toEqual(true);
  if(!completeWindow)throw new Error('ORIGINAL_COMPLETE_WINDOW_REQUIRED: exact report counts are unknown');
  __COUNTS__
});
'''

def sha(raw):return hashlib.sha256(raw).hexdigest()
def read(path,expected=None):
    raw=path.read_bytes()
    if expected and sha(raw)!=expected:raise ValueError('SOURCE_BYTES_CHANGED: '+str(path))
    return raw

def load_ui_profile(path):
    raw=read(path);profile=json.loads(raw)
    if not isinstance(profile,dict) or set(profile)!={'format','profileId','platform','appId','locale','observations','targets'}:
        raise ValueError('UI_PROFILE_FIELDS_REQUIRED')
    if profile['format']!='vilox.bilibili-popular-ui-profile/v1' or profile['platform']!='android' or profile['appId']!='tv.danmaku.bili':
        raise ValueError('UI_PROFILE_TARGET_APP_REQUIRED')
    if any(not isinstance(profile[key],str) or not profile[key].strip() for key in ['profileId','locale']):
        raise ValueError('UI_PROFILE_ID_AND_EXPLICIT_LOCALE_REQUIRED')
    if not isinstance(profile['observations'],list) or not profile['observations']:
        raise ValueError('UI_PROFILE_OBSERVATION_EVIDENCE_REQUIRED')
    observations={};sources=[]
    for source in profile['observations']:
        if not isinstance(source,dict) or set(source)!={'path','sha256','observationId','evidenceId'} or any(not isinstance(value,str) or not value for value in source.values()):
            raise ValueError('UI_PROFILE_OBSERVATION_SOURCE_INVALID')
        if len(source['sha256'])!=64 or any(c not in '0123456789abcdef' for c in source['sha256']):
            raise ValueError('UI_PROFILE_OBSERVATION_SHA256_REQUIRED')
        source_path=Path(source['path'])
        if not source_path.is_absolute():source_path=path.parent/source_path
        observation=json.loads(read(source_path,source['sha256']))
        if not isinstance(observation,dict) or observation.get('obsId')!=source['observationId'] or observation.get('treeRef')!=source['evidenceId'] or observation.get('appContext')!=profile['appId']:
            raise ValueError('UI_PROFILE_OBSERVATION_BINDING_MISMATCH')
        if observation.get('treeComplete') is not True or observation.get('afterSettled') is not True or observation.get('treeStructure') not in ('hierarchical','flat') or not isinstance(observation.get('tree'),list) or any(not isinstance(observation.get(key),str) or not observation[key] for key in ['deviceId','sessionId']):
            raise ValueError('UI_PROFILE_COMPLETE_SETTLED_NATIVE_TREE_REQUIRED')
        nodes={}
        def collect(rows):
            for node in rows:
                if not isinstance(node,dict) or not isinstance(node.get('nodeId'),str) or not node['nodeId'] or node['nodeId'] in nodes or not isinstance(node.get('children',[]),list) or not isinstance(node.get('unavailableFields',[]),list):
                    raise ValueError('UI_PROFILE_NATIVE_TREE_INVALID')
                nodes[node['nodeId']]=node
                collect(node.get('children',[]))
        collect(observation['tree'])
        if source['observationId'] in observations:raise ValueError('UI_PROFILE_DUPLICATE_OBSERVATION')
        observations[source['observationId']]=nodes
        sources.append({**source,'path':str(source_path.resolve()),'deviceId':observation['deviceId'],'sessionId':observation['sessionId'],'appContext':observation['appContext']})
    if not isinstance(profile['targets'],dict) or set(profile['targets'])!={'popularEntry','animationTab'}:
        raise ValueError('UI_PROFILE_POPULAR_AND_ANIMATION_TARGETS_REQUIRED')
    strings={'id','class','package','role','text','label','placeholder','hint'}
    booleans={'enabled','visible','clickable','checked','focused','scrollable','selected','editable'}
    for key,semantic in [('popularEntry','popular-entry'),('animationTab','animation-tab')]:
        target=profile['targets'][key]
        if not isinstance(target,dict) or set(target)!={'semanticTarget','selector','observationId','nodeId'} or target['semanticTarget']!=semantic or any(not isinstance(target[field],str) or not target[field] for field in ['observationId','nodeId']):
            raise ValueError('UI_PROFILE_SEMANTIC_TARGET_INVALID: '+key)
        selector=target['selector']
        # These two navigation targets use exact, stable identity predicates.
        # OR/regex/contains/nth and captured node IDs cannot select a locale.
        if not isinstance(selector,dict) or not set(selector)<=strings|booleans or not set(selector)&strings or any(not isinstance(value,str) or not value for field,value in selector.items() if field in strings) or any(type(value) is not bool for field,value in selector.items() if field in booleans):
            raise ValueError('UI_PROFILE_EXACT_IDENTITY_SELECTOR_REQUIRED: '+key)
        if selector.get('package',profile['appId'])!=profile['appId']:
            raise ValueError('UI_PROFILE_SELECTOR_APP_MISMATCH: '+key)
        nodes=observations.get(target['observationId'])
        if nodes is None or target['nodeId'] not in nodes:raise ValueError('UI_PROFILE_TARGET_NODE_EVIDENCE_REQUIRED: '+key)
        matches=[node['nodeId'] for node in nodes.values() if all(field not in node.get('unavailableFields',[]) and field in node and node[field]==value for field,value in selector.items())]
        if matches!=[target['nodeId']]:raise ValueError('UI_PROFILE_SELECTOR_MUST_MATCH_EXACT_UNIQUE_OBSERVED_TARGET: '+key)
    provenance={**profile,'path':str(path.resolve()),'sha256':sha(raw),'observations':sources}
    return provenance,{key:target['selector'] for key,target in profile['targets'].items()}

def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--migration',type=Path,required=True);p.add_argument('--decoder-manifest',type=Path,required=True);p.add_argument('--ui-profile',type=Path,required=True,help='Explicit App locale and exact Popular/Animation selectors linked to complete canonical native Observation evidence');p.add_argument('--close-selector',type=Path);p.add_argument('--output',type=Path,required=True,help='New directory; existing drafts are never overwritten');a=p.parse_args()
    ui_profile,ui_targets=load_ui_profile(a.ui_profile)
    migration=json.loads(read(a.migration)); cases=migration['cases'];assert {r['case'] for r in cases}==set(KINDS) and len(cases)==6
    assert all(r['status']=='typed_patch_generated_runtime_pending' and r['runtimeAccepted'] is False for r in cases)
    manifest=json.loads(read(a.decoder_manifest));assert manifest['id']=='vilox-bilibili' and any(r['id']=='flow-details' for r in manifest['decoders'])
    decoder={'pluginId':manifest['id'],'pluginVersion':manifest['version'],'decoderId':'flow-details'}
    close=None
    if a.close_selector:
        close=json.loads(read(a.close_selector));assert close['deviceId']=='device_7c6edc794c2c25bd5329adff2bfe70c7' and close['appId']=='tv.danmaku.bili' and close['observationId'] and close['evidenceId'] and isinstance(close['selector'],dict)
    a.output.mkdir();selection=[]
    for row in cases:
        kind,events=KINDS[row['case']];rule=json.loads(read(a.migration.parent/row['ruleAsset']));setup=json.loads(read(a.migration.parent/row['setupAsset']));identifier=row['identifier'];case_id=rule['id'].removeprefix('legacy_popular_');requires={'app_foreground':'value','popular_rewrite':'network','original_card_visible':'ui','closed_window_complete':'value'}
        spec={'id':case_id,'originalCase':row['case'],'sourceRevision':row['sourceRevision'],'source':row['source'],'kind':kind,'events':events,'title':row['title'],'adCb':'' if kind=='inventory' else identifier,'sourceId':5321 if kind=='inventory' else None,'wiseExpected':row['wiseExpected'],'originalExpectations':row['originalExpectations'],'ruleSha256':sha(read(a.migration.parent/row['ruleAsset'])),'fieldOracleExecution':'mandatory offline audit of the exact raw closed capture; not represented as a passed Run check'}
        spec['uiProfile']={key:ui_profile[key] for key in ['profileId','locale','sha256']}
        spec['businessChecks'] = ([{'id':'original_'+event+'_exact_one','executor':'sdk-closed-window-and-raw-oracle','event':event,'expected':1} for event in events] + [{'id':'original_'+event+'_'+field,'executor':'sealed-raw-wise-oracle','event':event,'field':field,'comparison':'python-json.loads-then-str-subset','expectedPythonString':str(value)} for event in events for field,value in (row['wiseExpected'] or {}).items()]) if events else [{'id':'original_vt_text','executor':'sdk-ui','expected':'119 · 2021-07-10'}]
        preflight='';action='';wait='';counts=''
        if kind=='close':
            if close:
                action='await context.ui.locator('+json.dumps(close['selector'],ensure_ascii=False)+").click({app});\n  await context.ui.getByText('自定义\\n负反馈',{exact:true}).click({app});"
            else:preflight="throw new Error('ORIGINAL_CLOSE_TARGET_UNVERIFIED: source coordinate 660,2100 has no original viewport or reviewed current selector; no input dispatched');"
        elif kind=='click':action='await card.click({app});'
        elif kind=='vv_vt':
            action="const originalAd=popularList.getByTestId('tv.danmaku.bili:id/ad_tint_frame').filter({has:context.ui.getByText(spec.title,{exact:true})});\n  await expect(originalAd.locator({id:'tv.danmaku.bili:id/desc_2',text:'119 · 2021-07-10'}),'original_vt_text').toBeVisible();";requires['original_vt_text']='ui'
        if events:
            wait='await awaitEvents(context,recording.afterSeq);'
            if kind in ('show','strict_show','inventory'):
                wait+="\n  await context.ui.locator(uiTargets.animationTab).click({app});\n  await card.waitFor({state:'hidden'});"
            counts="const all:Report[]=[];for(const request of captured.requests)all.push(...await reports(context,request.flow.flowId));\n  "
            for event in events:
                key='original_'+event+'_exact_one';requires[key]='value';counts+="await expect(all.filter(report=>report.event==="+json.dumps(event)+").length,"+json.dumps(key)+").toEqual(1);\n  "
        title=row['case'];text=TEMPLATE.replace('__SPEC__',json.dumps(spec,ensure_ascii=False,indent=2)).replace('__UI_TARGETS__',json.dumps(ui_targets,ensure_ascii=False,indent=2)).replace('__RULES__',json.dumps(setup+[rule],ensure_ascii=False,indent=2)).replace('__DECODER__',json.dumps(decoder)).replace('__TITLE__',json.dumps(title,ensure_ascii=False)).replace('__REQUIRES__',json.dumps(requires)).replace('__PREFLIGHT__',preflight).replace('__ACTION__',action).replace('__WAIT__',wait).replace('__COUNTS__',counts)
        name='original-popular-'+case_id+'.vilox.ts';(a.output/name).write_text(text);selection.append({**spec,'entryPoint':name,'registration':title,'sourceSha256':sha(text.encode()),'requires':requires,'captureRunnable':kind!='close' or close is not None,'pending':(['original close target selector/viewport evidence'] if kind=='close' and close is None else [])+(['exact raw Wise field audit and closed-window review'] if events else []),'qualification':'unproven_draft_only','runtimeBusinessAccepted':False})
    plan={'format':'vilox.original-popular-business-drafts/v2','uiProfile':ui_profile,'originalProtocolMigration':{'path':str(a.migration.resolve()),'sha256':sha(read(a.migration))},'decoderManifest':{'path':str(a.decoder_manifest.resolve()),'sha256':sha(read(a.decoder_manifest)),'decoder':decoder},'rawFieldOracle':{'path':str(Path(__file__).with_name('oracle.py').resolve()),'sha256':sha(read(Path(__file__).with_name('oracle.py'))),'input':'exact sealed r160-closed-requests attachment for this case and attempt; no historical capture reuse'},'selectedCaseCount':6,'captureRunnable':sum(r['captureRunnable'] for r in selection),'cases':selection,'window':{'start':'recording starts before original terminate→launch→profile popular-entry→original target action','showStrictInventoryEnd':'required event observed then profile animation-tab navigation and original card hidden, then formal recording.stop','clickCloseEnd':'required action event observed then formal recording.stop','reviewRequired':'No arbitrary sleep introduced. These explicit windows differ from the old fixed sleeps and need parent semantic review; exact counts make no claims outside them.'},'qualification':'Draft runtime collection is allowed; existing generic author proof does not establish helpers/imported decoder computations as sdk-only. Do not qualify or promote these cases from draft evidence.','closeSelector':close,'runtimeBusinessAccepted':False}
    (a.output/'acceptance-plan.json').write_text(json.dumps(plan,ensure_ascii=False,indent=2)+'\n');print(json.dumps({'selected':6,'captureRunnable':plan['captureRunnable'],'runtimeBusinessAccepted':False}))
if __name__=='__main__':main()
