#!/usr/bin/env python3
"""Convert the six selected Android Popular assets to existing typed patch rules.

The old callback replaced its JSON dictionary, then Parse merged that dictionary
into the *existing* protobuf: repeated items replace, explicit config children
update, absent config/unknown wire fields survive. This is an offline migration,
not a protobuf implementation or a legacy-code executor.
"""
import argparse
import ast
import base64
import hashlib
import json
from pathlib import Path
import re
import subprocess


LOCKED_PARSER_SHA256 = 'e6843f17f504d41afa9600f09c42bb5f53b041d82b2633129025751f7d34d3d7'
REGULAR_FIXTURE_SHA256 = '6ab7965c879555be15f89fcd6a944b42ace6d31cec74f435e70232533f9b55b2'
COMMON_DESCRIPTOR_SOURCE_SHA256 = 'd49ffca12b5934b04978fcdbd928ff900a63e2ac3a4cfcf13f7d0c44ae0a61a3'
VERSION_LOCK_SHA256 = 'd860c33bc4b341b3616e9701c7be3f8b893cd6df619e97fe53b6fb06e54803f5'


def locked_source(root, parser_source):
    # Read and identify the old parser; never import or execute legacy code.
    parser = checked(parser_source, LOCKED_PARSER_SHA256)
    fixture = root / 'data/ad/popular_with_ad.json'
    checked(fixture, REGULAR_FIXTURE_SHA256)
    version_lock = root / 'requirements.txt'
    checked(version_lock, VERSION_LOCK_SHA256)
    common = root / 'bapis_python/bilibili/app/card/v1/common_pb2.py'
    checked(common, COMMON_DESCRIPTOR_SOURCE_SHA256)
    tree = ast.parse(parser)
    parser_class = next(n for n in tree.body if isinstance(n, ast.ClassDef) and n.name == '_Parser')
    methods = {n.name: n for n in parser_class.body if isinstance(n, ast.FunctionDef)}
    pairs = methods['_ConvertFieldValuePair']
    iteration = next(n for n in pairs.body if isinstance(n, ast.For) and ast.unparse(n.iter) == 'js')
    presence = next(n for n in ast.walk(pairs) if isinstance(n, ast.Call) and ast.unparse(n) == 'sub_message.SetInParent()')
    recurse = next(n for n in ast.walk(pairs) if isinstance(n, ast.Call) and ast.unparse(n) == 'self.ConvertMessage(value, sub_message)')
    return {'parser': {'path': str(parser_source), 'sha256': LOCKED_PARSER_SHA256,
                       'url': 'https://raw.githubusercontent.com/protocolbuffers/protobuf/v3.14.0/python/google/protobuf/json_format.py',
                       'lines': {'regularFieldIteration': iteration.lineno, 'singularPresence': presence.lineno, 'singularRecursion': recurse.lineno}},
            'versionLock': {'path': str(version_lock), 'sha256': VERSION_LOCK_SHA256, 'line': 1, 'value': 'protobuf==3.14.0'},
            'fixture': {'path': str(fixture), 'sha256': REGULAR_FIXTURE_SHA256},
            'descriptorSource': {'path': str(common), 'sha256': COMMON_DESCRIPTOR_SOURCE_SHA256,
                                 'field': 'bilibili.app.card.v1.Base.three_point_v4', 'line': 187, 'type': 11, 'label': 1, 'number': 18},
            'legacyCodeExecuted': False, 'parserSourceExecuted': False}


def translate_regular_fixture(value):
    changes = []
    for index in (1, 2, 3, 4):
        base = value['items'][index]['smallCoverV5']['base']
        if type(base['threePointV4']) is not list or base['threePointV4']:
            raise ValueError('LOCKED_FIXTURE_EMPTY_SINGULAR_MESSAGE_CHANGED')
        # In protobuf 3.14 this ordinary singular message is marked present,
        # then an empty iterable assigns no children. Its parent item is newly
        # created after repeated-items replacement, so {} preserves that exact
        # present-empty result. This is only the four source-hash-bound assets.
        base['threePointV4'] = {}
        changes.append({'path': f'/items/{index}/smallCoverV5/base/threePointV4',
                        'before': [], 'after': {}, 'presence': 'present_empty_message',
                        'basis': 'locked protobuf 3.14 SetInParent followed by zero field iterations'})
    return changes


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def checked(path, expected=None):
    raw = path.read_bytes()
    if expected and digest(raw) != expected:
        raise ValueError('SOURCE_BYTES_CHANGED: ' + str(path))
    return raw


def snake(value):
    return re.sub(r'(?<!^)(?=[A-Z])', '_', value).lower()


def wise(ad, av_id=None):
    # Exact seven-field helper.generate_wise_ad_info branch, including its
    # explicit omission of av_id unless the caller passes base.param.
    result = {'src_id': ad['source'], 'resource_id': ad['resource'], 'idx': ad['index'],
              'card_index': ad['cardIndex'], 'ip': ad['clientIp'], 'network': 'wifi',
              'is_ad': '1' if ad['isAd'] else '0'}
    if av_id is not None:
        result['av_id'] = av_id
    return result


def generate(args):
    migration = json.loads(args.migration.read_text())
    selected = [f for f in migration['files'] if f['output'] == 'test_popular_Android.vilox.ts']
    if len(selected) != 1 or len(selected[0]['tests']) != 6:
        raise ValueError('ORIGINAL_SIX_ANDROID_POPULAR_CASES_REQUIRED')
    file = selected[0]
    checked(args.migration.parent / file['original'], file['sha256'])
    source_proof = locked_source(Path(file['file']).parents[3], args.locked_parser_source)
    descriptor = checked(args.descriptor)
    descriptor_proof = json.loads(args.descriptor_verification.read_text())
    if digest(descriptor) != descriptor_proof['descriptorSetSHA256']:
        raise ValueError('ORIGINAL_DESCRIPTOR_BYTES_REQUIRED')
    message = descriptor_proof['output']['message']
    if message != 'bilibili.app.show.v1.PopularReply':
        raise ValueError('ORIGINAL_POPULAR_REPLY_REQUIRED')
    original_map = json.loads(args.case_map.read_text())
    maps = {row['case']: row for row in original_map['cases'] if row['platform'] == 'android' and row['family'] == 'popular'}
    output = args.output
    output.mkdir()
    rows = []
    for test in file['tests']:
        original_case = test['registration'].split(' [', 1)[0]
        origin = maps[original_case]
        rewrite = test['responseRewriters'][0]
        final = rewrite['finalData']
        value = json.loads(checked(args.migration.parent / final['path'], final['sha256']))
        inventory = original_case == 'test_热门cpt库存上报'
        translations = [] if inventory else translate_regular_fixture(value)
        marker = args.identifier + '-' + digest(original_case.encode())[:12]
        card_key = 'smallCoverV5' if inventory else 'smallCoverV5Ad'
        card = value['items'][5][card_key]
        card['base']['adInfo']['requestId'] = 'popular-' + marker
        if not inventory:
            card['base']['adInfo']['adCb'] = marker
        expected = None if original_case == 'test_热门vv改vt' else wise(card['base']['adInfo'], card['base']['param'] if inventory else None)
        if expected is not None:
            prior_expected = origin['expected']
            prior = json.loads(checked(Path(prior_expected['path']), prior_expected['sha256']))
            if prior != expected:
                raise ValueError('ORIGINAL_HELPER_EXPECTATION_CHANGED: ' + original_case)
        encoded_input = {'messageType': message, 'framed': True, 'encoding': 'gzip', 'message': value}
        command = [str(args.codec), 'grpc', 'encode', '--descriptor', str(args.descriptor)]
        readiness = subprocess.run(command, input=json.dumps(encoded_input, ensure_ascii=False).encode(), capture_output=True)
        case_id = digest(original_case.encode())[:12]
        row = {'case': original_case, 'registration': test['registration'], 'platform': 'android',
               'source': {'file': file['file'], 'sha256': file['sha256'], 'line': test['line'], 'endLine': test['endLine']},
               'sourceRevision': digest(json.dumps(test,ensure_ascii=False,sort_keys=True,separators=(',',':')).encode()),
               'fixtureTranslations': translations,
               'originalExpectations': test['expectations'], 'sourceDataSha256': final['sha256'],
               'identifier': marker, 'wiseExpected': expected, 'runtimeAccepted': False,
               'codecCommand': command, 'codecExit': readiness.returncode,
               'parseSemantics': {'items':'replace repeated field; incoming item unknown fields are intentionally replaced',
                                 'config':'merge only each explicitly supplied child; retain absent children/unknown wire',
                                 'ver':'set explicitly supplied scalar', 'unknownWire':'retain outside replaced field subtrees',
                                 'jsonUnknowns':'original Parse ignored unknown JSON fields; no unknown-field normalization is inferred',
                                 'emptySingularMessage':'only four hash-bound regular-fixture [] values translate to present-empty {} under the locked parser semantics'}}
        if readiness.returncode:
            row.update(status='blocked_original_fixture_codec', codecError=readiness.stderr.decode(),
                       nextEvidence='Resolve the original source fixture/locked schema/parser discrepancy; do not auto-normalize [] to {}.')
        else:
            patches = [{'path':['items'],'op':'set','value':value['items']}]
            for name, field in value['config'].items():
                patches.append({'path':['config',snake(name)],'op':'clear' if field is None else 'set', **({} if field is None else {'value':field})})
            patches.append({'path':['ver'],'op':'set','value':value['ver']})
            rule = {'id':'legacy_popular_'+case_id,'method':'POST','host':'grpc.biliapi.net',
                    'path':'/bilibili.app.show.v1.Popular/Index','action':'patch','direction':'response','grpc':True,
                    'messageType':message,'schemaDescriptorBase64':base64.b64encode(descriptor).decode(),
                    'patches':patches,'onError':'failClosed'}
            rule_path = 'popular-'+case_id+'.rule.json'
            (output/rule_path).write_text(json.dumps(rule,ensure_ascii=False,indent=2)+'\n')
            # Keep the source's response-only ack rewrites, rather than inventing
            # success responses or replacing their HTTP status/headers/body.
            before_each = [
                {'id':'legacy_wise_ack_'+case_id,'host':'cm.bilibili.com','path':'/cm/api/fees/wise','action':'jsonPatch','direction':'response','jsonPatches':[{'op':'add','path':'/code','value':0}],'onError':'failClosed'},
                {'id':'legacy_ui_ack_'+case_id,'host':'cm.bilibili.com','path':'/cm/api/conversion/mobile/v2','action':'jsonPatch','direction':'response','jsonPatches':[{'op':'add','path':'/code','value':0}],'onError':'failClosed'},
                {'id':'legacy_splash_list_'+case_id,'host':'app.bilibili.com','path':'/x/v2/splash/list','action':'jsonPatch','direction':'response','jsonPatches':[{'op':'add','path':'/data/list','value':[]}],'onError':'failClosed'},
                {'id':'legacy_splash_show_'+case_id,'host':'app.bilibili.com','path':'/x/v2/splash/show','action':'jsonPatch','direction':'response','jsonPatches':[{'op':'add','path':'/data/show','value':[]}],'onError':'failClosed'},
            ]
            (output/('popular-'+case_id+'.setup.json')).write_text(json.dumps(before_each,ensure_ascii=False,indent=2)+'\n')
            (output/('popular-'+case_id+'.target.json')).write_text(json.dumps(value,ensure_ascii=False,indent=2)+'\n')
            row.update(status='typed_patch_generated_runtime_pending', ruleAsset=rule_path,
                       setupAsset='popular-'+case_id+'.setup.json', targetAsset='popular-'+case_id+'.target.json',
                       title=card['base']['title'], oracle={'ad_cb':'','source_id':5321,'events':{'show':1,'strict_show':1},'comparison':'original helper coerces every expected/actual field with str then compares subset'} if inventory else {'originalSourceMustBeReviewed':True})
        rows.append(row)
    report = {'format':'vilox.bilibili-popular-original-patches/v1','migrationSha256':digest(args.migration.read_bytes()),
              'descriptorSha256':digest(descriptor),'lockedSource':source_proof,
              'codecBinarySha256':digest(args.codec.read_bytes()),'cases':rows,
              'legacyCodeExecuted':False,'runtimeAccepted':False}
    (output/'popular-migration.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n')
    print(json.dumps({'cases':len(rows),'generated':sum(row['status']=='typed_patch_generated_runtime_pending' for row in rows),
                      'blocked':sum(row['status']=='blocked_original_fixture_codec' for row in rows),'runtimeAccepted':False}))
    return report


def main():
    p=argparse.ArgumentParser(description=__doc__)
    for name in ('migration','descriptor','descriptor-verification','case-map','codec','output'):
        p.add_argument('--'+name,type=Path,required=True)
    p.add_argument('--locked-parser-source',type=Path,required=True)
    p.add_argument('--identifier',required=True)
    args=p.parse_args()
    report=generate(args)
    raise SystemExit(65 if any(row['status'].startswith('blocked') for row in report['cases']) else 0)


if __name__=='__main__':
    main()
