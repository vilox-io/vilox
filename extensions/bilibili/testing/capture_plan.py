#!/usr/bin/env python3
"""Materialize exact-endpoint capture drafts and source-linked migration inputs.

Offline only. A shared request can supply incoming bytes for several rewrites,
but never proves any of their separate business assertions. Source UI actions
are retained as evidence, not executed as legacy Python or guessed coordinates.
"""
import argparse
import ast
import hashlib
import json
from pathlib import Path


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


CAPTURE = '''import {test,expect} from '@vilox/test';
const app=__APP__;
const endpoint=__ENDPOINT__;
test(__TITLE__,{
  platforms:[__PLATFORM__],runtimeKinds:['simulator'],network:{},
  requires:{app_foreground:'value',exact_original_request:'value',closed_window:'value'},
},async context=>{
  const recording=await context.net.record({match:endpoint});
  await context.app.terminate({expectedApp:app});
  await context.app.launch({expectedApp:app});
  const observed=await context.ui.observe({projection:'tree'});
  const foreground=typeof observed==='object'&&observed!==null&&'appContext' in observed?observed.appContext:undefined;
  await expect(foreground,'app_foreground').toEqual(app);
  if(foreground!==app)throw new Error('ORIGINAL_APP_FOREGROUND_REQUIRED');
  await context.ui.getByText(__TAB__,{exact:true}).click({app});
  // Wait for the original endpoint only. A new /pgc/page/channel route cannot
  // be relabelled as this old /pgc/page/ incoming response.
  const request=await context.net.request(endpoint).wait({times:1});
  await expect(request.complete&&request.requests.length>0,'exact_original_request').toEqual(true);
  const closed=await recording.stop();
  const captured=await context.net.request(endpoint).wait({recordingId:closed.recordingId});
  await context.testInfo.attach(__ATTACHMENT__,{contentType:'application/json',body:JSON.stringify({closed,captured})});
  await expect(closed.state==='complete'&&captured.complete&&captured.window?.recordingId===closed.recordingId,'closed_window').toEqual(true);
});
'''


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--missing', required=True, type=Path)
    p.add_argument('--android-ogv-tab', required=True, help='current observed label for original 动画 entry')
    p.add_argument('--ios-app-id', help='inspected installed simulator App bundle ID')
    p.add_argument('--ios-popular-tab', help='original 热门 entry; verify current UI before running')
    p.add_argument('--ios-ogv-tab', help='original 追番 entry; verify current UI before running')
    p.add_argument('--output', required=True, type=Path)
    a = p.parse_args()
    raw = a.missing.read_bytes()
    missing = json.loads(raw)
    groups = {}
    for row in missing['cases']:
        source = row['availableOriginalSource']
        source_path = Path(source['path'])
        source_raw = source_path.read_bytes()
        if sha(source_raw) != source['sha256']:
            raise ValueError('ORIGINAL_SOURCE_BYTES_CHANGED: ' + str(source_path))
        tree = ast.parse(source_raw)
        function = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.lineno == source['lines'][0])
        actions = []
        for node in function.body:
            if isinstance(node, ast.FunctionDef):
                continue
            if any(isinstance(call, ast.Call) and ast.unparse(call.func).startswith(('helper.find', 'helper.滑动', 'pytest.driver.', 'test.')) for call in ast.walk(node)):
                actions.append({'line': node.lineno, 'source': ast.get_source_segment(source_raw.decode(), node)})
        identity = row['platform'] + ':' + row['endpoint']
        group = groups.setdefault(identity, {'platform': row['platform'], 'endpoint': row['endpoint'], 'match': row['match'], 'cases': [], 'runtimeBusinessAccepted': False})
        group['cases'].append({'caseKey': row['caseKey'], 'sourceRevision': row['sourceRevision'], 'source': source, 'originalUIActions': actions, 'originalExpectations': source['expectations'], 'bindingTemplate': row['bindingTemplate']})
    if len(missing['cases']) != 10 or len(groups) != 3:
        raise ValueError('EXACT_ORIGINAL_TEN_CASE_THREE_GROUP_SELECTION_REQUIRED')
    ios = (a.ios_app_id, a.ios_popular_tab, a.ios_ogv_tab)
    if any(ios) and not all(ios):
        raise ValueError('IOS_APP_AND_BOTH_ENTRY_LABELS_REQUIRED')
    a.output.mkdir()
    specs = [('android-ogv', 'android', 'tv.danmaku.bili', a.android_ogv_tab, {'host':'api.bilibili.com','path':'/pgc/page/'})]
    if all(ios):
        specs += [('ios-ogv', 'ios', a.ios_app_id, a.ios_ogv_tab, {'host':'api.bilibili.com','path':'/pgc/page/'}), ('ios-popular', 'ios', a.ios_app_id, a.ios_popular_tab, {'host':'grpc.biliapi.net','path':'/bilibili.app.show.v1.Popular/Index'})]
    drafts = []
    for identity, platform, app, tab, endpoint in specs:
        draft = CAPTURE
        for key, value in {'APP':app,'PLATFORM':platform,'TAB':tab,'ENDPOINT':endpoint,'TITLE':'Capture original '+identity+' incoming response','ATTACHMENT':'original-'+identity+'-incoming-window'}.items():
            draft = draft.replace('__'+key+'__', json.dumps(value, ensure_ascii=False))
        name = identity+'-incoming.vilox.ts'
        (a.output / name).write_text(draft)
        drafts.append({'entryPoint': name, 'sha256': sha(draft.encode()), 'platform':platform,'appId':app,'entryLabel':tab,'entryLabelEvidence':'current observed Android label' if platform=='android' else 'original source label; current UI must be inspected before dispatch','requestRules': [], 'runtimeExecuted': False})
    manifest = {
        'format': 'vilox.bilibili-original-incoming-capture-plan/v1',
        'missingSource': {'path': str(a.missing.resolve()), 'sha256': sha(raw)},
        'missingOriginalCases': 10,
        'groups': list(groups.values()),
        'captureDrafts': drafts,
        'export': {'method': 'network.recording.export', 'params': {'recordingId': 'FROM_THIS_ATTEMPT_ORIGINAL_INCOMING_WINDOW_ATTACHMENT'}, 'followup': 'Decode returned EvidencePayload.base64 unchanged into a local archive. Bind its exact archive SHA/flow IDs to the original source revision through migration/bind_capture.py. Never log or publish full signed request URLs.'},
        'captureAcceptance': ['original platform and App provenance', 'exact endpoint with incoming bytes before rewrite', 'closed complete nontruncated flow and raw response bytes', 'actual HTTP/gRPC status, headers and terminal trailers', 'actual sourceFlowId/sourceBindingId/evidenceRefs and archive SHA256'],
        'businessAcceptance': 'Separate fresh runs and original UI/Wise numeric oracles for each source case; acquisition alone is never business acceptance.',
        'iosPrerequisites': 'Real installed Bilibili iOS App on an explicitly selected supported device; observe current labels before dispatch. Original triggers are 热门 for Popular and 追番 for OGV. No Android-capture relabelling.',
        'runtimeBusinessAccepted': False,
    }
    (a.output / 'capture-plan.json').write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + '\n')
    print(json.dumps({'groups': len(groups), 'missingOriginalCases': 10, 'drafts': len(drafts), 'runtimeExecuted': False}))


if __name__ == '__main__':
    main()
