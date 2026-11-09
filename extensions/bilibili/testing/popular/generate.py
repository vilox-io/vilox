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
// Migration capture draft. Cases with an original network oracle also require
// the raw-Wise field audit and window review in acceptance-plan.json.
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
  // The profile declares the actual current swipe viewport and original-card
  // ancestry. Native scrolling owns its reachable geometry and target guards.
  const popularViewport=context.ui.locator(uiTargets.popularViewport);
  const originalAd=popularViewport.locator(uiTargets.card).filter({has:context.ui.locator(uiTargets.cardTitle)});
  const card=originalAd.locator(uiTargets.cardTitle);
  await card.scrollIntoViewIfNeeded({app,container:popularViewport});
  await expect(card,'original_card_visible').toBeVisible();
  __ACTION__
  __WAIT__
  const closed=await recording.stop();
  const captured=await context.net.request(wise).wait({recordingId:closed.recordingId});
  await context.testInfo.attach('r160-closed-requests-'+spec.id,{contentType:'application/json',body:JSON.stringify(captured)});
  await context.testInfo.attach('r160-source-oracle-'+spec.id,{contentType:'application/json',body:JSON.stringify({...spec,recordingId:closed.recordingId,fieldOracle:spec.networkOracle===null?'not required by original UI-only oracle':'exact raw-body Python json.loads/str audit required',qualification:'unproven; draft only'})});
  if(spec.networkOracle!==null){
    const completeWindow=captured.complete&&captured.window?.recordingId===closed.recordingId&&captured.window.afterSeq===closed.afterSeq&&captured.window.throughSeq===closed.throughSeq;
    await expect(completeWindow,'closed_window_complete').toEqual(true);
    if(!completeWindow)throw new Error('ORIGINAL_COMPLETE_WINDOW_REQUIRED: exact report counts are unknown');
  }
  __COUNTS__
});
'''

def sha(raw):return hashlib.sha256(raw).hexdigest()
def read(path,expected=None):
    raw=path.read_bytes()
    if expected and sha(raw)!=expected:raise ValueError('SOURCE_BYTES_CHANGED: '+str(path))
    return raw

STRINGS={'id','class','package','role','text','label','placeholder','hint'}
BOOLEANS={'enabled','visible','clickable','checked','focused','scrollable','selected','editable'}

def exact_selector(selector,app_id,key):
    # Keep evidence matching identical to the emitted exact predicate fields.
    if not isinstance(selector,dict) or not set(selector)<=STRINGS|BOOLEANS or not set(selector)&STRINGS or any(not isinstance(value,str) or not value for field,value in selector.items() if field in STRINGS) or any(type(value) is not bool for field,value in selector.items() if field in BOOLEANS):
        raise ValueError('UI_PROFILE_EXACT_IDENTITY_SELECTOR_REQUIRED: '+key)
    if selector.get('package',app_id)!=app_id:
        raise ValueError('UI_PROFILE_SELECTOR_APP_MISMATCH: '+key)

def matches(node,selector):
    return all(field not in node.get('unavailableFields',[]) and field in node and node[field]==value for field,value in selector.items())

def load_observations(path,sources_input,app_id):
    if not isinstance(sources_input,list) or not sources_input:
        raise ValueError('UI_PROFILE_OBSERVATION_EVIDENCE_REQUIRED')
    observations={};sources=[]
    for source in sources_input:
        if not isinstance(source,dict) or set(source)!={'path','sha256','observationId','evidenceId'} or any(not isinstance(value,str) or not value for value in source.values()):
            raise ValueError('UI_PROFILE_OBSERVATION_SOURCE_INVALID')
        if len(source['sha256'])!=64 or any(c not in '0123456789abcdef' for c in source['sha256']):
            raise ValueError('UI_PROFILE_OBSERVATION_SHA256_REQUIRED')
        source_path=Path(source['path'])
        if not source_path.is_absolute():source_path=path.parent/source_path
        observation=json.loads(read(source_path,source['sha256']))
        if not isinstance(observation,dict) or observation.get('obsId')!=source['observationId'] or observation.get('treeRef')!=source['evidenceId'] or observation.get('appContext')!=app_id:
            raise ValueError('UI_PROFILE_OBSERVATION_BINDING_MISMATCH')
        if observation.get('treeComplete') is not True or observation.get('afterSettled') is not True or observation.get('treeStructure') not in ('hierarchical','flat') or not isinstance(observation.get('tree'),list) or any(not isinstance(observation.get(key),str) or not observation[key] for key in ['deviceId','sessionId','epoch']):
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
        observations[source['observationId']]={'observation':observation,'nodes':nodes}
        sources.append({**source,'path':str(source_path.resolve()),'deviceId':observation['deviceId'],'sessionId':observation['sessionId'],'appContext':observation['appContext']})
    return observations,sources

def profile_target(profile,observations,key,semantic):
    target=profile['targets'][key]
    if not isinstance(target,dict) or set(target)!={'semanticTarget','selector','observationId','nodeId'} or target['semanticTarget']!=semantic or any(not isinstance(target[field],str) or not target[field] for field in ['observationId','nodeId']):
        raise ValueError('UI_PROFILE_SEMANTIC_TARGET_INVALID: '+key)
    exact_selector(target['selector'],profile['appId'],key)
    source=observations.get(target['observationId'])
    if source is None or target['nodeId'] not in source['nodes']:
        raise ValueError('UI_PROFILE_TARGET_NODE_EVIDENCE_REQUIRED: '+key)
    return target,source

def descendants(node):
    return [child for row in node.get('children',[]) for child in [row,*descendants(row)]]

def load_ui_profile(path,title,prototype_vt):
    raw=read(path);profile=json.loads(raw)
    if not isinstance(profile,dict) or set(profile)!={'format','profileId','platform','appId','locale','observations','targets','valueFields','entryInput'}:
        raise ValueError('UI_PROFILE_FIELDS_REQUIRED')
    if profile['format']!='vilox.bilibili-popular-ui-profile/v2' or profile['platform']!='android' or profile['appId']!='tv.danmaku.bili':
        raise ValueError('UI_PROFILE_TARGET_APP_REQUIRED')
    if any(not isinstance(profile[key],str) or not profile[key].strip() for key in ['profileId','locale']):
        raise ValueError('UI_PROFILE_ID_AND_EXPLICIT_LOCALE_REQUIRED')
    fields=profile['valueFields']
    if not isinstance(fields,dict) or set(fields)!={'cardTitle','vtValue','feedbackMenu'} or any(field not in ('text','label') for field in fields.values()):
        raise ValueError('UI_PROFILE_EXPLICIT_VALUE_FIELDS_REQUIRED')
    semantics={'popularEntry':'popular-entry','animationTab':'animation-tab','popularViewport':'popular-scroll-viewport','card':'original-ad-card','cardTitle':'original-card-title','feedbackEntry':'negative-feedback-entry','feedbackMenu':'original-custom-negative-feedback','vtValue':'original-card-vt-value'}
    if not isinstance(profile['targets'],dict) or set(profile['targets'])!=set(semantics):
        raise ValueError('UI_PROFILE_ALL_EIGHT_TARGETS_REQUIRED')
    observations,sources=load_observations(path,profile['observations'],profile['appId'])
    targets={key:profile_target(profile,observations,key,semantic) for key,semantic in semantics.items()}
    for key,(target,source) in targets.items():
        if target['selector'].get('visible') is not True or not matches(source['nodes'][target['nodeId']],target['selector']):
            raise ValueError('UI_PROFILE_VISIBLE_OBSERVED_TARGET_REQUIRED: '+key)
    for key in ['popularEntry','animationTab','popularViewport','feedbackMenu']:
        target,source=targets[key]
        if [node['nodeId'] for node in source['nodes'].values() if matches(node,target['selector'])]!=[target['nodeId']]:
            raise ValueError('UI_PROFILE_SELECTOR_MUST_MATCH_EXACT_UNIQUE_OBSERVED_TARGET: '+key)
    card,before=targets['card'];entry,entry_source=targets['feedbackEntry'];feedback,after=targets['feedbackMenu']
    viewport,viewport_source=targets['popularViewport'];card_title,title_source=targets['cardTitle'];vt,vt_source=targets['vtValue']
    if any(source['observation'][key]!=before['observation'][key] for source in observations.values() for key in ['deviceId','sessionId','epoch']):
        raise ValueError('UI_PROFILE_SAME_NATIVE_CAPTURE_GENERATION_REQUIRED')
    if any(source is not before for source in [entry_source,viewport_source,title_source,vt_source]) or before['observation']['treeStructure']!='hierarchical':
        raise ValueError('UI_PROFILE_ORIGINAL_CARD_ANCESTRY_REQUIRED')
    if viewport['selector'].get('scrollable') is not True:
        raise ValueError('UI_PROFILE_SCROLLABLE_VIEWPORT_REQUIRED')
    for key in ['cardTitle','vtValue','feedbackMenu']:
        target,source=targets[key];field=fields[key];value=target['selector'].get(field)
        if not isinstance(value,str) or not value or not matches(source['nodes'][target['nodeId']],{field:value}):
            raise ValueError('UI_PROFILE_OBSERVED_VALUE_FIELD_REQUIRED: '+key)
    if card_title['selector'][fields['cardTitle']]!=title:
        raise ValueError('UI_PROFILE_ORIGINAL_TITLE_REQUIRED')
    if vt['selector'][fields['vtValue']]!=prototype_vt:
        raise ValueError('UI_PROFILE_ORIGINAL_PROTOTYPE_VT_REQUIRED')
    cards=[node for node in before['nodes'].values() if matches(node,card['selector']) and any(matches(child,card_title['selector']) for child in descendants(node))]
    if [node['nodeId'] for node in cards]!=[card['nodeId']]:
        raise ValueError('UI_PROFILE_UNIQUE_ORIGINAL_TITLE_CARD_REQUIRED')
    if card['nodeId'] not in [node['nodeId'] for node in descendants(before['nodes'][viewport['nodeId']])]:
        raise ValueError('UI_PROFILE_CARD_IN_VIEWPORT_REQUIRED')
    for key in ['cardTitle','feedbackEntry','vtValue']:
        target,_=targets[key]
        if [node['nodeId'] for node in descendants(cards[0]) if matches(node,target['selector'])]!=[target['nodeId']]:
            raise ValueError('UI_PROFILE_UNIQUE_TARGET_IN_ORIGINAL_CARD_REQUIRED: '+key)
    # Original source and fixture contain U+000A. The explicitly selected AX
    # channel must publish those exact characters; no normalization or fallback.
    if feedback['selector'][fields['feedbackMenu']]!='自定义\n负反馈':
        raise ValueError('UI_PROFILE_ORIGINAL_FEEDBACK_CONTENT_REQUIRED')
    transition=profile['entryInput']
    if not isinstance(transition,dict) or set(transition)!={'path','sha256','inputId'} or any(not isinstance(value,str) or not value for value in transition.values()):
        raise ValueError('CLOSE_UI_PROFILE_SETTLED_ENTRY_INPUT_REQUIRED')
    input_path=Path(transition['path'])
    if not input_path.is_absolute():input_path=path.parent/input_path
    native_input=json.loads(read(input_path,transition['sha256']))
    if not isinstance(native_input,dict) or not isinstance(native_input.get('payload'),dict):
        raise ValueError('CLOSE_UI_PROFILE_NATIVE_ENTRY_INPUT_REQUIRED')
    payload=native_input['payload']
    execution=native_input.get('execution')
    if not isinstance(execution,dict) or execution.get('status')!='completed' or not isinstance(execution.get('act'),dict) or execution['act'].get('effect')!='applied' or execution.get('requestId')!=transition['inputId'] or execution.get('sessionId')!=native_input.get('sessionId') or execution['act'].get('actionId')!=transition['inputId'] or execution['act'].get('sessionId')!=native_input.get('sessionId'):
        raise ValueError('CLOSE_UI_PROFILE_APPLIED_ENTRY_ACT_REQUIRED')
    entry_selector={'kind':'descendant','ancestor':{'kind':'filter','locator':card['selector'],'has':{profile['valueFields']['cardTitle']:title}},'locator':entry['selector']}
    if payload.get('app')!=profile['appId'] or payload.get('target')!={'selector':entry_selector} or payload.get('action')!={'kind':'tap'}:
        raise ValueError('CLOSE_UI_PROFILE_EXACT_CARD_ENTRY_ACTION_REQUIRED')
    if native_input.get('certaintyMode')!='native_rpc' or not isinstance(native_input.get('payloadHash'),str) or not native_input['payloadHash'] or native_input.get('partial') is True or execution.get('partial') is True or native_input.get('inputId')!=transition['inputId'] or native_input.get('operation')!='act' or native_input.get('settlement')!='settled_ok':
        raise ValueError('CLOSE_UI_PROFILE_SUCCESSFUL_ENTRY_INPUT_REQUIRED')
    if before is after or after['observation'].get('afterInput')!=transition['inputId'] or any(before['observation'][key]!=after['observation'][key] or native_input.get(key)!=before['observation'][key] for key in ['deviceId','sessionId','epoch']):
        raise ValueError('CLOSE_UI_PROFILE_ENTRY_TO_MENU_BINDING_REQUIRED')
    provenance={**profile,'path':str(path.resolve()),'sha256':sha(raw),'observations':sources,'entryInput':{**transition,'path':str(input_path.resolve())}}
    return provenance,{key:target['selector'] for key,(target,_) in targets.items()}

def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--migration',type=Path,required=True);p.add_argument('--decoder-manifest',type=Path,required=True);p.add_argument('--ui-profile',type=Path,required=True,help='One explicit current Release v2 profile for all eight UI targets, value channels, native Observations and original applied feedback-entry input');p.add_argument('--output',type=Path,required=True,help='New directory; existing drafts are never overwritten');a=p.parse_args()
    migration=json.loads(read(a.migration)); cases=migration['cases'];assert {r['case'] for r in cases}==set(KINDS) and len(cases)==6
    assert all(r['status']=='typed_patch_generated_runtime_pending' and r['runtimeAccepted'] is False for r in cases)
    manifest=json.loads(read(a.decoder_manifest));assert manifest['id']=='vilox-bilibili' and any(r['id']=='flow-details' for r in manifest['decoders'])
    decoder={'pluginId':manifest['id'],'pluginVersion':manifest['version'],'decoderId':'flow-details'}
    close_row=next(row for row in cases if KINDS[row['case']][0]=='close')
    prototype=json.loads(read(a.migration.parent/close_row['targetAsset']))['items'][5]['smallCoverV5Ad']
    ui_profile,ui_targets=load_ui_profile(a.ui_profile,close_row['title'],prototype['rightDesc2'])
    vt_row=next(row for row in cases if KINDS[row['case']][0]=='vv_vt')
    vt_fixture_path=a.migration.parent/vt_row['targetAsset']
    vt_fixture=json.loads(read(vt_fixture_path))['items'][5]['smallCoverV5Ad']
    if vt_fixture['rightDesc2']!='119 · 2021-07-10' or vt_fixture['rightIcon2']!=33:
        raise ValueError('ORIGINAL_VT_FIXTURE_REQUIRED')
    a.output.mkdir();selection=[]
    for row in cases:
        kind,events=KINDS[row['case']];rule=json.loads(read(a.migration.parent/row['ruleAsset']));setup=json.loads(read(a.migration.parent/row['setupAsset']));identifier=row['identifier'];case_id=rule['id'].removeprefix('legacy_popular_');requires={'app_foreground':'value','popular_rewrite':'network','original_card_visible':'ui'}
        spec={'id':case_id,'originalCase':row['case'],'sourceRevision':row['sourceRevision'],'source':row['source'],'kind':kind,'events':events,'title':row['title'],'adCb':'' if kind=='inventory' else identifier,'sourceId':5321 if kind=='inventory' else None,'wiseExpected':row['wiseExpected'],'originalExpectations':row['originalExpectations'],'ruleSha256':sha(read(a.migration.parent/row['ruleAsset'])),'fieldOracleExecution':'mandatory offline audit of the exact raw closed capture; not represented as a passed Run check'}
        if bool(events)!=(row['wiseExpected'] is not None):raise ValueError('ORIGINAL_NETWORK_ORACLE_METADATA_INCONSISTENT')
        spec['networkOracle']={'events':events,'wiseExpected':row['wiseExpected']} if events else None
        if spec['networkOracle'] is not None:requires['closed_window_complete']='value'
        else:spec['fieldOracleExecution']='not required by original UI-only oracle; captured requests remain diagnostic evidence'
        spec['uiProfile']={key:ui_profile[key] for key in ['profileId','locale','sha256']}
        spec['businessChecks'] = ([{'id':'original_'+event+'_exact_one','executor':'sdk-closed-window-and-raw-oracle','event':event,'expected':1} for event in events] + [{'id':'original_'+event+'_'+field,'executor':'sealed-raw-wise-oracle','event':event,'field':field,'comparison':'python-json.loads-then-str-subset','expectedPythonString':str(value)} for event in events for field,value in (row['wiseExpected'] or {}).items()]) if events else [{'id':'original_vt_text','executor':'sdk-ui','expected':'119 · 2021-07-10'}]
        action='';wait='';counts=''
        case_targets={key:{**selector} for key,selector in ui_targets.items()}
        case_targets['cardTitle'][ui_profile['valueFields']['cardTitle']]=row['title']
        if kind=='close':
            action='await originalAd.locator(uiTargets.feedbackEntry).click({app});\n  await context.ui.locator(uiTargets.feedbackMenu).click({app});'
        elif kind=='click':action='await card.click({app});'
        elif kind=='vv_vt':
            # This is the unchanged original expectation, not the prototype's
            # ordinary view-count text. A future Run must actually observe it.
            case_targets['vtValue'][ui_profile['valueFields']['vtValue']]='119 · 2021-07-10'
            spec['vtValueBinding']={'field':ui_profile['valueFields']['vtValue'],'observedPrototype':ui_targets['vtValue'][ui_profile['valueFields']['vtValue']],'expected':'119 · 2021-07-10','fixture':{'path':str(vt_fixture_path.resolve()),'sha256':sha(read(vt_fixture_path)),'pointer':'/items/5/smallCoverV5Ad/rightDesc2'},'expectedValueObservedInProfile':False}
            action="await expect(originalAd.locator(uiTargets.vtValue),'original_vt_text').toBeVisible();";requires['original_vt_text']='ui'
        if events:
            wait='await awaitEvents(context,recording.afterSeq);'
            if kind in ('show','strict_show','inventory'):
                wait+="\n  await context.ui.locator(uiTargets.animationTab).click({app});\n  await card.waitFor({state:'hidden'});"
            counts="const all:Report[]=[];for(const request of captured.requests)all.push(...await reports(context,request.flow.flowId));\n  "
            for event in events:
                key='original_'+event+'_exact_one';requires[key]='value';counts+="await expect(all.filter(report=>report.event==="+json.dumps(event)+").length,"+json.dumps(key)+").toEqual(1);\n  "
        title=row['case'];text=TEMPLATE.replace('__SPEC__',json.dumps(spec,ensure_ascii=False,indent=2)).replace('__UI_TARGETS__',json.dumps(case_targets,ensure_ascii=False,indent=2)).replace('__RULES__',json.dumps(setup+[rule],ensure_ascii=False,indent=2)).replace('__DECODER__',json.dumps(decoder)).replace('__TITLE__',json.dumps(title,ensure_ascii=False)).replace('__REQUIRES__',json.dumps(requires)).replace('__ACTION__',action).replace('__WAIT__',wait).replace('__COUNTS__',counts)
        name='original-popular-'+case_id+'.vilox.ts';(a.output/name).write_text(text);selection.append({**spec,'entryPoint':name,'registration':title,'sourceSha256':sha(text.encode()),'requires':requires,'captureRunnable':True,'pending':(['exact raw Wise field audit and closed-window review'] if events else []),'qualification':'unproven_draft_only','runtimeBusinessAccepted':False})
    plan={'format':'vilox.original-popular-business-drafts/v2','uiProfile':ui_profile,'originalProtocolMigration':{'path':str(a.migration.resolve()),'sha256':sha(read(a.migration))},'decoderManifest':{'path':str(a.decoder_manifest.resolve()),'sha256':sha(read(a.decoder_manifest)),'decoder':decoder},'rawFieldOracle':{'path':str(Path(__file__).with_name('oracle.py').resolve()),'sha256':sha(read(Path(__file__).with_name('oracle.py'))),'input':'exact sealed r160-closed-requests attachment for this case and attempt; no historical capture reuse'},'selectedCaseCount':6,'captureRunnable':sum(r['captureRunnable'] for r in selection),'cases':selection,'window':{'start':'recording starts before original terminate→launch→profile popular-entry→original target action','showStrictInventoryEnd':'required event observed then profile animation-tab navigation and original card hidden, then formal recording.stop','clickCloseEnd':'required action event observed then formal recording.stop','reviewRequired':'No arbitrary sleep introduced. These explicit windows differ from the old fixed sleeps and need parent semantic review; exact counts make no claims outside them.'},'qualification':'Draft runtime collection is allowed; existing generic author proof does not establish helpers/imported decoder computations as sdk-only. Do not qualify or promote these cases from draft evidence.','runtimeBusinessAccepted':False}
    (a.output/'acceptance-plan.json').write_text(json.dumps(plan,ensure_ascii=False,indent=2)+'\n');print(json.dumps({'selected':6,'captureRunnable':plan['captureRunnable'],'runtimeBusinessAccepted':False}))
if __name__=='__main__':main()
