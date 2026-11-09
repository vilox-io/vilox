#!/usr/bin/env python3
"""Audit one original Popular case's sealed real Wise capture without legacy imports.

Use the exact context.net.request(...).wait({recordingId}) result as --captured.
It must contain raw request bodyBase64 and closed-window evidence; this script
never obtains traffic or makes a network/device call. All uploads are checked.
"""
import argparse, base64, gzip, hashlib, json, platform, subprocess
from pathlib import Path
from urllib.parse import urlsplit
from generate import KINDS

class NumberToken:
    def __init__(self,raw): self.raw=raw

def sha(raw): return hashlib.sha256(raw).hexdigest()
def token(value):
    return value.raw if isinstance(value,NumberToken) else json.dumps(value,ensure_ascii=False,separators=(',',':'))

def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--captured',type=Path,required=True);p.add_argument('--plan',type=Path,required=True);p.add_argument('--case',required=True);p.add_argument('--node',default='node');p.add_argument('--output',type=Path,required=True);a=p.parse_args()
    capture_raw=a.captured.read_bytes(); captured=json.loads(capture_raw); plan_raw=a.plan.read_bytes();plan=json.loads(plan_raw);spec=next(row for row in plan['cases'] if row['id']==a.case)
    migration_path=Path(plan['originalProtocolMigration']['path'])
    if not migration_path.is_absolute():migration_path=Path(__file__).resolve().parents[4]/migration_path
    migration_raw=migration_path.read_bytes()
    if sha(migration_raw)!=plan['originalProtocolMigration']['sha256']:raise ValueError('ORIGINAL_PROTOCOL_MIGRATION_BYTES_CHANGED')
    original=next(row for row in json.loads(migration_raw)['cases'] if row['sourceRevision']==spec['sourceRevision'])
    if original['case']!=spec['originalCase'] or original['wiseExpected']!=spec['wiseExpected']:raise ValueError('ORIGINAL_FIELD_EXPECTATIONS_CHANGED')
    kind,events=KINDS[original['case']]
    if spec['kind']!=kind or spec['events']!=events or spec['adCb']!=('' if kind=='inventory' else original['identifier']) or spec['sourceId']!=(5321 if kind=='inventory' else None):raise ValueError('ORIGINAL_EVENT_FILTER_CHANGED')
    expected=spec['wiseExpected']
    if not spec['events'] or expected is None:raise ValueError('THIS_CASE_USES_ORIGINAL_UI_ORACLE_NOT_WISE_FIELDS')
    if captured.get('complete') is not True or not captured.get('window',{}).get('recordingId') or not captured['window'].get('evidenceRefs'): raise ValueError('SEALED_COMPLETE_RECORDING_RESULT_REQUIRED')
    if captured['count']!=len(captured['requests']): raise ValueError('CAPTURE_COUNT_MISMATCH')
    rows=[]; flow_ids=set(); number_rows=[]; upload_count=0
    for request in captured['requests']:
        flow=request['flow']; url=urlsplit(flow['url'])
        if url.hostname!='cm.bilibili.com' or url.path!='/cm/api/fees/wise': raise ValueError('ORIGINAL_WISE_ENDPOINT_REQUIRED')
        # NetworkFlowFact carries requestComplete, not the raw Flow's hash/size.
        # captured.complete is produced only after Engine verifies those retained
        # request bytes; response lifecycle/error fields describe the exchange.
        if not flow.get('flowId') or flow['flowId'] in flow_ids or flow.get('requestComplete') is not True: raise ValueError('UNIQUE_COMPLETE_REQUEST_REQUIRED')
        if not request.get('evidenceRefs'): raise ValueError('FLOW_EVIDENCE_REQUIRED')
        flow_ids.add(flow['flowId']); raw=base64.b64decode(request['bodyBase64'],validate=True); body=raw
        encodings=[v for k,vs in request['headers'].items() if k.lower()=='content-encoding' for v in vs]
        if len(encodings)>1: raise ValueError('COMPOUND_ENCODING_REQUIRES_EXPLICIT_REVIEW')
        encoding=encodings[0].lower() if encodings else 'identity'
        if encoding=='gzip': body=gzip.decompress(body)
        elif encoding=='br':
            command=[a.node,'-e',"process.stdout.write(require('node:zlib').brotliDecompressSync(require('node:fs').readFileSync(0)))"]
            body=subprocess.run(command,input=body,capture_output=True,check=True).stdout
        elif encoding not in ('identity',''): raise ValueError('UNSUPPORTED_CONTENT_ENCODING: '+encoding)
        ordinary=json.loads(body); lexical=json.loads(body,parse_int=NumberToken,parse_float=NumberToken)
        if not isinstance(ordinary,dict) or not isinstance(ordinary.get('uploads'),list): raise ValueError('WISE_UPLOADS_REQUIRED')
        for index,(value,lex) in enumerate(zip(ordinary['uploads'],lexical['uploads'])):
            if not isinstance(value,dict): raise ValueError('WISE_UPLOAD_OBJECT_REQUIRED')
            upload_count+=1
            if value.get('ad_cb')!=spec['adCb'] or (spec['sourceId'] is not None and value.get('src_id')!=spec['sourceId']) or value.get('event') not in spec['events']: continue
            values=[]
            for field,expectation in expected.items():
                present=field in value
                actual=value.get(field)
                comparison={'field':field,'present':present,'expectedPythonString':str(expectation),'actualPythonString':str(actual),'pythonType':type(actual).__name__,'matches':present and str(actual)==str(expectation)}
                if present:
                    raw_token=token(lex[field]);js=subprocess.run([a.node,'-e',"const v=JSON.parse(require('node:fs').readFileSync(0,'utf8'));process.stdout.write(String(v))"],input=raw_token.encode(),capture_output=True,check=True).stdout.decode()
                    comparison.update(rawJsonToken=raw_token,actualJSString=js,pythonAndJSStringEqual=str(actual)==js)
                    if isinstance(lex[field],NumberToken): number_rows.append({'flowId':flow['flowId'],'uploadIndex':index,**comparison,'unsafeInteger':type(actual) is int and abs(actual)>9007199254740991})
                values.append(comparison)
            rows.append({'flowId':flow['flowId'],'uploadIndex':index,'event':value['event'],'rawBodySha256':sha(raw),'decodedBodySha256':sha(body),'contentEncoding':encoding,'evidenceRefs':request['evidenceRefs'],'fieldComparisons':values,'originalFieldSubsetMatches':all(v['matches'] for v in values)})
    counts={event:sum(row['event']==event for row in rows) for event in spec['events']}
    result={'format':'vilox.original-popular-wise-numeric-audit/v1','case':spec['originalCase'],'sourceRevision':spec['sourceRevision'],'capture':{'path':str(a.captured),'sha256':sha(capture_raw),'window':captured['window'],'complete':True},'expected':{'frozenPlan':str(a.plan),'planSha256':sha(plan_raw),'fields':expected,'originalProtocolMigrationSha256':sha(migration_raw)},'counts':counts,'allUploadsInspected':upload_count,'matchingReports':rows,'numberTokens':number_rows,'originalAssertionsSatisfiedInThisWindow':all(v==1 for v in counts.values()) and all(row['originalFieldSubsetMatches'] for row in rows),'pythonRuntime':platform.python_version(),'notes':['Uses standard json.loads and str to reproduce the original helper scalar comparison; never imports or executes old pytest/helper code.','All uploads are retained instead of silently dropping uploads after index zero.','The input closed recording boundary requires separate parent review; no inference is made outside it.','Numeric audit cannot turn a partial/absent capture into business acceptance.']}
    result['businessChecks'] = [{'id':'original_'+event+'_exact_one','kind':'raw-wise-count','expected':1,'actual':counts[event],'passed':counts[event]==1} for event in spec['events']]
    result['businessChecks'] += [{'id':'original_'+row['event']+'_'+value['field'],'kind':'raw-wise-python-string-subset','flowId':row['flowId'],'uploadIndex':row['uploadIndex'],'expected':value['expectedPythonString'],'actual':value['actualPythonString'],'passed':value['matches']} for row in rows for value in row['fieldComparisons']]
    result['runtimeBusinessAccepted'] = False
    a.output.parent.mkdir(parents=True,exist_ok=True)
    a.output.write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n'); print(json.dumps({'counts':counts,'matchingReports':len(rows),'numericTokens':len(number_rows),'assertionsSatisfiedInThisWindow':result['originalAssertionsSatisfiedInThisWindow']}))
    raise SystemExit(0 if result['originalAssertionsSatisfiedInThisWindow'] else 65)
if __name__=='__main__':main()
