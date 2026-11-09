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
  await context.ui.getByText('Trending',{exact:true}).click({app});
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
  await expect(closed.state==='complete'&&captured.complete&&captured.window?.recordingId===closed.recordingId,'closed_window_complete').toEqual(true);
  __COUNTS__
});
'''

def sha(raw):return hashlib.sha256(raw).hexdigest()
def read(path,expected=None):
    raw=path.read_bytes()
    if expected and sha(raw)!=expected:raise ValueError('SOURCE_BYTES_CHANGED: '+str(path))
    return raw

def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--migration',type=Path,required=True);p.add_argument('--decoder-manifest',type=Path,required=True);p.add_argument('--close-selector',type=Path);p.add_argument('--output',type=Path,required=True);a=p.parse_args()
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
                wait+="\n  await context.ui.getByText('Animation',{exact:true}).click({app});\n  await card.waitFor({state:'hidden'});"
            counts="const all:Report[]=[];for(const request of captured.requests)all.push(...await reports(context,request.flow.flowId));\n  "
            for event in events:
                key='original_'+event+'_exact_one';requires[key]='value';counts+="await expect(all.filter(report=>report.event==="+json.dumps(event)+").length,"+json.dumps(key)+").toEqual(1);\n  "
        title=row['case'];text=TEMPLATE.replace('__SPEC__',json.dumps(spec,ensure_ascii=False,indent=2)).replace('__RULES__',json.dumps(setup+[rule],ensure_ascii=False,indent=2)).replace('__DECODER__',json.dumps(decoder)).replace('__TITLE__',json.dumps(title,ensure_ascii=False)).replace('__REQUIRES__',json.dumps(requires)).replace('__PREFLIGHT__',preflight).replace('__ACTION__',action).replace('__WAIT__',wait).replace('__COUNTS__',counts)
        name='original-popular-'+case_id+'.vilox.ts';(a.output/name).write_text(text);selection.append({**spec,'entryPoint':name,'registration':title,'sourceSha256':sha(text.encode()),'requires':requires,'captureRunnable':kind!='close' or close is not None,'pending':(['original close target selector/viewport evidence'] if kind=='close' and close is None else [])+(['exact raw Wise field audit and closed-window review'] if events else []),'qualification':'unproven_draft_only','runtimeBusinessAccepted':False})
    plan={'format':'vilox.original-popular-business-drafts/v2','originalProtocolMigration':{'path':str(a.migration.resolve()),'sha256':sha(read(a.migration))},'decoderManifest':{'path':str(a.decoder_manifest.resolve()),'sha256':sha(read(a.decoder_manifest)),'decoder':decoder},'rawFieldOracle':{'path':str(Path(__file__).with_name('oracle.py').resolve()),'sha256':sha(read(Path(__file__).with_name('oracle.py'))),'input':'exact sealed r160-closed-requests attachment for this case and attempt; no historical capture reuse'},'selectedCaseCount':6,'captureRunnable':sum(r['captureRunnable'] for r in selection),'cases':selection,'window':{'start':'recording starts before original terminate→launch→Trending→original target action','showStrictInventoryEnd':'required event observed then actual Animation navigation and original card hidden, then formal recording.stop','clickCloseEnd':'required action event observed then formal recording.stop','reviewRequired':'No arbitrary sleep introduced. These explicit windows differ from the old fixed sleeps and need parent semantic review; exact counts make no claims outside them.'},'qualification':'Draft runtime collection is allowed; existing generic author proof does not establish helpers/imported decoder computations as sdk-only. Do not qualify or promote these cases from draft evidence.','closeSelector':close,'runtimeBusinessAccepted':False}
    (a.output/'acceptance-plan.json').write_text(json.dumps(plan,ensure_ascii=False,indent=2)+'\n');print(json.dumps({'selected':6,'captureRunnable':plan['captureRunnable'],'runtimeBusinessAccepted':False}))
if __name__=='__main__':main()
