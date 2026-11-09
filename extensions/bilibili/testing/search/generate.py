#!/usr/bin/env python3
"""Prepare original Search visual assertions offline; never qualify a case.

The small executable batch uses the existing fresh-pixel model-review check.
Comparative old-package expectations remain pending without their old evidence.
The revision-5 denominator is copied in full, without importing another Run's
outcomes or treating a successful source audit as business acceptance.
"""
import argparse
import hashlib
import json
from pathlib import Path


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def checked(source):
    raw = Path(source['path']).read_bytes()
    if digest(raw) != source['sha256']:
        raise ValueError('SOURCE_HASH_CHANGED: ' + source['path'])
    return raw


def dump(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--coverage', type=Path, required=True)
    parser.add_argument('--sources', type=Path, required=True)
    parser.add_argument('--issues', type=Path, required=True)
    parser.add_argument('--platform', choices=['android', 'ios'], required=True)
    parser.add_argument('--app', required=True)
    parser.add_argument('--query-field', choices=['text', 'label', 'value'], required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    # Native selectors publish text or label; value is not a Selector field.
    if args.query_field == 'value':
        raise ValueError('EXPLICIT_SUPPORTED_NATIVE_QUERY_SELECTOR_REQUIRED')
    if args.output.exists():
        raise FileExistsError(args.output)
    coverage_raw, sources_raw, issues_raw = [p.read_bytes() for p in [args.coverage, args.sources, args.issues]]
    coverage, sources, issues = [json.loads(raw) for raw in [coverage_raw, sources_raw, issues_raw]]
    requirements = coverage['revision']['manifest']['requirements']
    cells = []
    for requirement in requirements:
        for variant in requirement['variants']:
            for platform in requirement['platforms']:
                cells.append({'requirementId': requirement['id'], 'variantId': variant['id'],
                              'platform': platform, 'originalExpected': requirement['expected'],
                              'originalLocator': requirement['locator'], 'originalReadiness': variant['readiness'],
                              'originalReason': variant['reason'], 'status': 'not_run',
                              'businessResult': None})
    if len(cells) != 70:
        raise ValueError('EXPECTED_ORIGINAL_REVISION5_70_CELLS')
    issue_by_row = {issue['row']: issue for issue in issues}
    batch = []
    for key in ['58-long-button-r2', '59-long-button-r2', '108-long-tag-1-r2',
                '108-long-tag-2-r2', '108-long-tag-3-r2', '108-long-tag-1-valid-r8']:
        source = next(row for row in sources['inputs'] if row['key'] == key)
        body = json.loads(checked(source['source']))
        checked(source['jsonAsset'])
        checked(source['frameAsset'])
        # These preserved protobuf JSON fixtures explicitly escape the JSON
        # quote characters inside cm.jsonStr. Decode that field, not a request
        # or runtime response, and leave the original source bytes untouched.
        inner = json.loads(body['item'][0]['cm']['jsonStr'].replace('\\"', '"'))
        row = 45 if key.startswith(('58-', '59-')) else 74
        if row == 45:
            card = inner['brand_ad']['extra']['card']
            button = card['button']
            if button['type'] != 1 or len(button['text']) <= 4:
                raise ValueError('ORIGINAL_LONG_MAIN_BUTTON_REQUIRED: ' + key)
            detail = {'title': card['title'], 'button': button,
                      'pointer': '/item/0/cm/jsonStr -> /brand_ad/extra/card/button'}
            expectation = ('仅根据当前实际截图审查原 row45：本次原fixture搜索结果中的广告卡及其主按钮必须可见。'
                           f'该卡主按钮的原完整文案为「{button["text"]}」、type={button["type"]}。'
                           f'实际绘制文案应为前四字「{button["text"][:4]}」，末尾不得追加 … 或 ...。'
                           '必须检查实际可见字形；AX 完整文案不证明绘制结果。'
                           '卡或按钮被遮挡、无法定位、字形不清或无法区分时返回 unverified；不猜测。')
            remaining = ['运营选择按钮的同数据旧包宽度对照', '原要求的动态/视频中间态证据']
        else:
            card = inner['banner_ad_108']['extra']['card']
            tag = card['ad_tag_style']
            if len(tag['text']) <= 4:
                raise ValueError('ORIGINAL_LONG_TAG_REQUIRED: ' + key)
            detail = {'title': card['title'], 'tag': tag,
                      'pointer': '/item/0/cm/jsonStr -> /banner_ad_108/extra/card/ad_tag_style'}
            expectation = ('仅根据当前实际截图审查原 row74：本次原fixture搜索结果中的108广告卡及其广告标必须可见。'
                           f'其广告标原文以「{tag["text"][:20]}」开头，完整原文共{len(tag["text"])}个字符、type={tag["type"]}。'
                           '超长广告标在可用宽度内应显示末尾省略号 … 或 ...；'
                           '直接裁切而没有省略号、整串挤出标签边界均为不符合。'
                           '必须检查实际绘制；AX 完整字符串不证明末尾省略。'
                           '广告标不可见、被遮挡、无法区分省略与裁切时返回 unverified；不猜测。')
            remaining = ['row75 日夜间原颜色及同数据旧版对照不是本次 row74 断言']
        batch.append({'id': key, 'platform': args.platform, 'appId': args.app,
                      'keyword': source['keyword'], 'scope': source['scope'],
                      'originalIssue': issue_by_row[row], 'source': source['source'],
                      'jsonAsset': source['jsonAsset'], 'frameAsset': source['frameAsset'],
                      'details': detail, 'expectation': expectation,
                      'obligationId': 'original_row' + str(row) + '_visible_semantics',
                      'remaining': remaining, 'result': 'not_run'})
    args.output.mkdir(parents=True)
    for spec in batch:
        selector = {args.query_field: spec['keyword']}
        author = '''import {test,expect} from '@vilox/test';
// Run exactly this case on its already loaded, source-bound result page.
// No input, navigation, retry, baseline creation or network rewriting occurs.
const spec=__SPEC__;
test(__TITLE__,{platforms:[__PLATFORM__],runtimeKinds:['simulator'],requires:{
  original_app:'value',original_query:'ui',
  __OBLIGATION__:{source:'visual',sourceStrength:'model-review'}
}},async context=>{
  const observed=await context.ui.observe({projection:'tree'});
  const app=typeof observed==='object'&&observed!==null&&'appContext' in observed?observed.appContext:undefined;
  await expect(app,'original_app').toEqual(spec.appId);
  if(app!==spec.appId)throw new Error('ORIGINAL_APP_FOREGROUND_REQUIRED');
  const query=context.ui.locator(__SELECTOR__);
  await expect(query,'original_query').toBeVisible();
  if(await query.count()!==1)throw new Error('ORIGINAL_QUERY_IDENTITY_NOT_UNIQUE');
  await context.testInfo.attach('original-search-oracle-'+spec.id,{contentType:'application/json',body:JSON.stringify(spec)});
  await context.agent.check(spec.expectation,spec.obligationId);
});
'''
        for token, value in [('__SPEC__', spec), ('__TITLE__', '原搜索视觉 '+spec['id']+' '+args.platform),
                             ('__PLATFORM__', args.platform), ('__OBLIGATION__', spec['obligationId']),
                             ('__SELECTOR__', selector)]:
            author = author.replace(token, json.dumps(value, ensure_ascii=False))
        (args.output / (spec['id']+'.vilox.ts')).write_text(author)
    dump(args.output/'batch.json', {'format':'vilox.original-search-visual-batch/v1',
         'qualification':'not_run; requires parent source review, formal run and model-review evidence',
         'inputs':[{'path':str(path.resolve()),'sha256':digest(raw)} for path,raw in
                   zip([args.coverage,args.sources,args.issues],[coverage_raw,sources_raw,issues_raw])],
         'sourceAudit':'original bytes verified; not a runtime verdict', 'batch':batch})
    dump(args.output/'denominator70.json', {'format':'vilox.original-search-denominator/v1',
         'coverageRevision':coverage['revision'].get('revision',5),'cellCount':70,'cells':cells,
         'priorRun':'R227 16 loading cases passed in a distinct definition; no auto-rebinding or rerun requested',
         'rule':'No cell becomes pass from generation, source audit, query checks or an unrelated oracle.'})
    print(json.dumps({'output':str(args.output.resolve()),'authors':len(batch),'denominator':len(cells),
                      'runtimeExecuted':False,'businessPassed':0}))


if __name__ == '__main__':
    main()
