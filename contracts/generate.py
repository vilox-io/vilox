#!/usr/bin/env python3
"""Generate Engine/native bindings from their owned schema roots. --check never writes."""
import hashlib, json, re, subprocess, sys
from pathlib import Path
ROOT=Path(__file__).resolve().parent.parent
from schema import compile_contracts, encode
schema, native_schema = compile_contracts(ROOT/'contracts')
raw, native_raw = encode(schema), encode(native_schema)
digest, native_digest = hashlib.sha256(raw).hexdigest(), hashlib.sha256(native_raw).hexdigest()
defs, native_defs = schema['$defs'], native_schema['$defs']
# The RPC consumes this one union. A declared operation omitted here would
# compile and generate client DTOs but be rejected at the real HTTP boundary.
wrappers={key for key,value in defs.items() if key.startswith('Attempt') and
          'const' in value.get('properties',{}).get('operation',{}) and
          'attemptId' in value.get('properties',{})}
request=defs.get('AttemptOperationRequest',{})
refs=[item.get('$ref','').removeprefix('#/$defs/') for item in request.get('oneOf',[])]
if set(refs)!=wrappers or len(refs)!=len(set(refs)) or schema['x-methods']['attempt.op']['params']!={'$ref':'#/$defs/AttemptOperationRequest'}:
    sys.exit('Attempt RPC operation union is incomplete or duplicated; update canonical schema.json')


def name(s):
    words=re.sub(r'([a-z0-9])([A-Z])',r'\1 \2',s).split()
    acr={'id':'ID','ids':'IDs','ui':'UI','api':'API','rpc':'RPC','url':'URL','ts':'TS','os':'OS'}
    return ''.join(acr.get(w.lower(),w[:1].upper()+w[1:]) for w in words)

def ts_type(s, inherited=None):
    """Render structural schema facts; numeric/string bounds stay RPC validation.

    Required-only composition branches inherit the enclosing property's type.
    This preserves the actual params union rather than treating it as a bag of
    unknown fields. Unsupported predicates never introduce an any escape hatch.
    """
    if s is True:return 'unknown'
    if s is False:return 'never'
    if '$ref' in s:return s['$ref'].split('/')[-1]
    if 'const' in s:return json.dumps(s['const'])
    if 'enum' in s:return ' | '.join(json.dumps(value) for value in s['enum']) or 'never'
    properties=s.get('properties',inherited or {})
    def union(values):return '('+' | '.join(values)+')'
    def negate(value):
        if 'required' in value:
            return union(['{ '+json.dumps(key)+'?: never }' for key in value['required']]) if value['required'] else 'never'
        if 'anyOf' in value:return '('+' & '.join(negate(item) for item in value['anyOf'])+')'
        return 'unknown'
    pieces=[];t=s.get('type')
    if isinstance(t,list):pieces.append(union([ts_type({**s,'type':item}) for item in t]))
    elif t=='null':pieces.append('null')
    elif t=='array':pieces.append('Array<'+ts_type(s.get('items',{}))+'>')
    elif t in ('string','boolean','integer','number'):pieces.append({'integer':'number'}.get(t,t))
    elif t=='object' or 'properties' in s or 'required' in s:
        keys=list(s.get('properties',{})) if 'properties' in s else s.get('required',[])
        fields=[json.dumps(key)+('' if key in s.get('required',[]) else '?')+': '+ts_type(properties.get(key,{})) for key in keys]
        if fields:pieces.append('{ '+'; '.join(fields)+' }')
        elif isinstance(s.get('additionalProperties'),dict):pieces.append('Record<string, '+ts_type(s['additionalProperties'])+'>')
        elif s.get('additionalProperties') is False:pieces.append('Record<string, never>')
        elif t=='object':pieces.append('Record<string, unknown>')
    for combinator in ('oneOf','anyOf'):
        if combinator in s:pieces.append(union([ts_type(item,properties) for item in s[combinator]]))
    for item in s.get('allOf',[]):pieces.append(ts_type(item,properties))
    if 'not' in s:pieces.append(negate(s['not']))
    condition=s.get('if')
    if condition and set(condition)=={'required'}:
        yes=ts_type({'allOf':[condition,s.get('then',{})]},properties)
        no='('+negate(condition)+' & '+ts_type(s.get('else',{}),properties)+')'
        pieces.append(union([yes,no]))
    pieces=[piece for piece in pieces if piece!='unknown']
    return '('+' & '.join(pieces)+')' if len(pieces)>1 else pieces[0] if pieces else 'unknown'

def typ(s,lang):
    if lang=='ts':return ts_type(s)
    if '$ref' in s:return s['$ref'].split('/')[-1]
    t=s.get('type')
    if isinstance(t,list):
        if lang=='ts':return ' | '.join('null' if value=='null' else typ({'type':value},lang) for value in t)
        return {'go':'any','kt':'JsonElement','swift':'JSONValue','ets':'Object'}[lang]
    if t=='array':
        a=typ(s['items'],lang)
        return {'go':'[]'+a,'ts':f'Array<{a}>','kt':f'List<{a}>','swift':f'[{a}]','ets':f'Array<{a}>'}[lang]
    if t=='object' and isinstance(s.get('additionalProperties'),dict):
        a=typ(s['additionalProperties'],lang)
        return {'go':f'map[string]{a}','ts':f'Record<string, {a}>','kt':f'Map<String, {a}>','swift':f'[String: {a}]','ets':f'Record<string, {a}>'}[lang]
    return {'go':{'string':'string','boolean':'bool','integer':'int64','number':'float64','object':'map[string]any'}.get(t,'any'),'ts':{'string':'string','boolean':'boolean','integer':'number','number':'number','object':'Record<string, unknown>'}.get(t,'unknown'),'kt':{'string':'String','boolean':'Boolean','integer':'Long','number':'Double'}.get(t,'JsonElement'),'swift':{'string':'String','boolean':'Bool','integer':'Int64','number':'Double'}.get(t,'JSONValue'),'ets':{'string':'string','boolean':'boolean','integer':'number','number':'number','object':'Object'}.get(t,'Object')}[lang]

out={}
g=['// Code generated by contracts/generate.py; DO NOT EDIT.','package contracts']
if any(v.get('x-go-raw-json') for d in defs.values() for v in d.get('properties',{}).values()):g.append('import "encoding/json"')
g += [f'const ProtocolVersion = {json.dumps(schema["protocolVersion"])}',f'const SchemaHash = "{digest}"', f'const NativeSchemaHash = "{native_digest}"', f'const NativeProtocolVersion = "{native_schema["protocolVersion"]}"']
for key,value in schema.get('x-limits',{}).items():g.append(f'const {name(key)} = {value}')
ts=['// Code generated by contracts/generate.py; DO NOT EDIT.',f'export const PROTOCOL_VERSION = "{schema["protocolVersion"]}";',f'export const SCHEMA_HASH = "{digest}";']
kt=['// Code generated by contracts/generate.py; DO NOT EDIT.','package dev.vilox.mobile.protocol','import kotlinx.serialization.Serializable','import kotlinx.serialization.json.JsonElement',f'const val PROTOCOL_VERSION = "{native_schema["protocolVersion"]}"']
sw=['// Code generated by contracts/generate.py; DO NOT EDIT.','import Foundation',f'let protocolVersion = "{native_schema["protocolVersion"]}"']
ets=['// Code generated by contracts/generate.py; DO NOT EDIT.',f'export const PROTOCOL_VERSION: string = "{native_schema["protocolVersion"]}";']
ts.append('export const RUNTIME_LIMITS = '+json.dumps(schema.get('x-limits',{}),separators=(',',':'))+' as const;')
rust=['// Code generated by contracts/generate.py; DO NOT EDIT.']
for key,value in schema.get('x-limits',{}).items():rust.append('pub const '+re.sub(r'([a-z0-9])([A-Z])',r'\1_\2',key).upper()+f': usize = {value};')
out['desktop/src-tauri/src/generated_limits.rs']=('\n'.join(rust)+'\n').encode()
def declaration(n, d, lang):
    if 'properties' not in d:
        primitive = d.get('type') in ('string', 'boolean', 'integer', 'number')
        value = typ(d, lang) if primitive or '$ref' in d or lang == 'ts' else {'go': 'any', 'kt': 'JsonElement', 'swift': 'JSONValue', 'ets': 'Object'}[lang]
        return [{'go': f'type {n} = {value}', 'ts': f'export type {n} = {value};',
                 'kt': f'typealias {n} = {value}', 'swift': f'typealias {n} = {value}',
                 'ets': f'export type {n} = {value};'}[lang]]
    props = d['properties']
    if lang == 'ts' and not props and d.get('additionalProperties') is False:
        return [f'export type {n} = Record<string, never>;']
    lines = [{'go': f'type {n} struct {{', 'ts': f'export interface {n} {{',
              'kt': f'@Serializable {"data class" if props else "class"} {n}(',
              'swift': f'struct {n}: Codable {{', 'ets': f'export interface {n} {{'}[lang]]
    for key, value in props.items():
        optional = key not in d.get('required', [])
        value_type = typ(value, lang)
        if lang == 'go':
            value_type = ('*' if optional and value.get('x-preserve-presence') else '') + ('json.RawMessage' if value.get('x-go-raw-json') else value_type)
            lines.append(f'{name(key)} {value_type} `json:"{key}{",omitempty,omitzero" if optional else ""}"`')
        elif lang == 'ts':
            lines.append(f'  {key}{"?" if optional else ""}: {value_type};')
        elif lang == 'kt': lines.append(f'  val `{key}`: {value_type}{"? = null" if optional else ""},')
        elif lang == 'swift': lines.append(f'  var `{key}`: {value_type}{"?" if optional else ""}')
        else: lines.append(f'  {key}{"?" if optional else ""}: {value_type};')
    return lines + [')' if lang == 'kt' else '}']

for n, d in defs.items():
    g.extend(declaration(n, d, 'go'))
    ts.extend(declaration(n, d, 'ts'))
for n, d in native_defs.items():
    kt.extend(declaration(n, d, 'kt'))
    sw.extend(declaration(n, d, 'swift'))
    ets.extend(declaration(n, d, 'ets'))
ts.append('export interface MethodParamsByName {')
for method,info in schema['x-methods'].items():
    ts.append('  '+json.dumps(method)+': '+ts_type(info['params'])+';')
ts.append('}')
ts.append('export interface MethodResultByName {')
for method,info in schema['x-methods'].items():
    ts.append('  '+json.dumps(method)+': '+ts_type(info.get('result',{}))+';')
ts.extend(['}', 'export type MethodName = keyof MethodParamsByName;',
           'export type MethodParams<M extends MethodName> = MethodParamsByName[M];',
           'export type MethodResult<M extends MethodName> = MethodResultByName[M];'])
ts.append('export const INPUT_OPERATIONS = ' + json.dumps(list(schema['x-input-operations']), separators=(',',':')) + ' as const;')
g.append('var InputRequiresObservation = map[string]bool{'+','.join(json.dumps(k)+':'+str(v['x-requires-observation']).lower() for k,v in schema['x-input-operations'].items())+'}')
methodmeta={k:{**{x:v[x] for x in ['scope','mutates','human','workspace','cli','mcp','mcpPolicy','description']}, 'lifetime':v.get('lifetime','rpc'), 'destructive':v.get('destructive',False)} for k,v in schema['x-methods'].items()}
if any(v['lifetime'] not in ['rpc','caller'] for v in methodmeta.values()):sys.exit('Invalid method lifetime')
if any(type(v['destructive']) is not bool or v['destructive'] and not v['mutates'] for v in methodmeta.values()):sys.exit('Invalid destructive method metadata')
for field in ['cli']:
    values=[v[field] for v in methodmeta.values() if v[field]]
    if len(values)!=len(set(values)):sys.exit('Duplicate public operation '+field)
if any(v['workspace'] not in ['required','optional'] or v['mcp'] and not re.fullmatch(r'vilox_[a-z0-9_]+',v['mcp']) for v in methodmeta.values()):
    sys.exit('Invalid public operation metadata')
policy_scopes={'view':{'view'}, 'device':{'device.manage','control.manual'}, 'network':{'network.manual'}, 'run':{'run'}, 'freeze':{'run'}}
for method,info in methodmeta.items():
    if bool(info['mcp']) != bool(info['mcpPolicy']) or info['mcp'] and (info['scope'] not in policy_scopes.get(info['mcpPolicy'],set()) or info['human'] and info['mcpPolicy']!='freeze'):
        sys.exit('Invalid MCP policy metadata: '+method)
operation_lines = ['# Generated Vilox operation catalog', '', 'Source: `contracts/schema.json`. MCP names identify canonical tools; the declared project policy and delegated scope determine exposure. Empty entries are internal, require interactive approval, or are served by a local lifecycle command.', '', '| Engine method | CLI | MCP | MCP policy | Workspace | Scope |', '|---|---|---|---|---|---|']
for method, info in sorted(methodmeta.items()):
    operation_lines.append('| `' + method + '` | ' + ('`vilox ' + info['cli'] + '`' if info['cli'] else '—') + ' | ' + ('`' + info['mcp'] + '`' if info['mcp'] else '—') + ' | ' + (info['mcpPolicy'] or '—') + ' | ' + info['workspace'] + ' | `' + info['scope'] + '` |')
out['contracts/generated/operations.md'] = ('\n'.join(operation_lines) + '\n').encode()
g += ['type MethodInfo struct { Scope string; Mutates bool; Human bool; Workspace string; CLI string; MCP string; MCPPolicy string; Description string; Lifetime string; Destructive bool }','var Methods = map[string]MethodInfo{']
for k,v in methodmeta.items():g.append(f'{json.dumps(k)}: {{{json.dumps(v["scope"])}, {str(v["mutates"]).lower()}, {str(v["human"]).lower()}, '+', '.join(json.dumps(v[x]) for x in ['workspace','cli','mcp','mcpPolicy','description','lifetime'])+', '+str(v['destructive']).lower()+'},')
g.append('}')
gofmt=subprocess.run(['gofmt'],input='\n'.join(g).encode(),stdout=subprocess.PIPE,check=True).stdout
out['engine/internal/contracts/generated.go']=gofmt
out['engine/internal/contracts/schema.json']=raw
out['contracts/generated/protocol.ts']=('\n'.join(ts)+'\n'+f'export const METHODS = {json.dumps(methodmeta,separators=(",",":"))} as const;\n').encode()
out['contracts/generated/schema.json']=raw
out['contracts/generated/native-schema.json']=native_raw
out['worker/src/generated/protocol.ts']=out['contracts/generated/protocol.ts']
out['worker/src/generated/schema.json']=raw
out['desktop/src/generated/protocol.ts']=out['contracts/generated/protocol.ts']
# The JSON rule editor must narrow parsed unknown values before typed RPC calls.
# Copy only the authoritative reference closure; fail generation on a predicate
# the editor's structural validator does not implement.
structure_keywords={'$ref','type','const','enum','properties','required','additionalProperties','propertyNames','items','allOf','anyOf','oneOf','not','if','then','else','minLength','maxLength','pattern','minimum','maximum','minItems','maxItems','minProperties','maxProperties'}
structure_defs={}
def structure_node(node):
    if isinstance(node,bool):return node
    result={}
    for key,value in node.items():
        if key.startswith('x-') or key in {'description','title','default'}:continue
        if key not in structure_keywords:sys.exit('Unsupported editor structural predicate: '+key)
        if key=='$ref':
            if not value.startswith('#/$defs/'):sys.exit('Unsupported editor reference: '+value)
            target=value.split('/')[-1]
            if target not in structure_defs:
                structure_defs[target]={}
                structure_defs[target]=structure_node(defs[target])
        if key=='properties':value={k:structure_node(v) for k,v in value.items()}
        elif key in {'additionalProperties','propertyNames','items','not','if','then','else'}:value=structure_node(value)
        elif key in {'allOf','anyOf','oneOf'}:value=[structure_node(v) for v in value]
        result[key]=value
    return result
structure_node({'$ref':'#/$defs/NetworkRule'})
out['desktop/src/generated/network-rule-schema.ts']=('// Code generated by contracts/generate.py; DO NOT EDIT.\nexport const NETWORK_RULE_STRUCTURE = '+json.dumps(structure_defs,separators=(',',':'),ensure_ascii=False)+' as const;\n').encode()

out['device/android/app/src/main/java/dev/vilox/mobile/protocol/Generated.kt']=('\n'.join(kt)+'\n').encode()
out['device/android/app/src/main/assets/schema.json']=native_raw
out['device/ios/Shared/Generated.swift']=('\n'.join(sw)+'\n').encode()
out['device/ios/Shared/schema.json']=native_raw
out['device/harmony/entry/src/main/ets/protocol/Generated.ets']=('\n'.join(ets)+'\n').encode()
out['device/harmony/entry/src/main/resources/rawfile/schema.json']=native_raw
# Embed an identity of the actual native source/build graph. Identity source files
# are excluded from their own digest; generated protocol/schema bytes use this run's outputs.
native_patterns={
 'android':['engine/internal/providers/android/assets/app-command.sh','device/android/app/src/main/**/*.png','device/android/app/src/main/**/*.kt','device/android/app/src/main/**/*.java','device/android/app/src/main/**/*.xml','device/android/app/src/main/**/*.json','device/android/app/build.gradle.kts','device/android/build.gradle.kts','device/android/settings.gradle.kts','device/android/gradle.properties','device/android/vpntunnel/build.py','engine/internal/vpntunnel/go.mod','engine/internal/vpntunnel/go.sum','engine/internal/vpntunnel/**/*.go','engine/internal/vpntunnel/**/*.c','engine/internal/vpntunnel/**/*.h'],
 'ios':['device/ios/Assets.xcassets/**/*','device/ios/brand-runner.py','device/ios/Runner/**/*.m','device/ios/Runner/**/*.h','device/ios/Runner/**/*.swift','device/ios/Shared/**/*.swift','device/ios/Shared/**/*.json','device/ios/Runner/*.entitlements','device/ios/generate-project.py','device/ios/Vilox.xcodeproj/project.pbxproj'],
 # The application-level build profile owns SDK aliases and signing material.
 # Those values affect how a HAP is built or signed, not its runtime protocol.
 # scripts/build-harmony.py is the host-side build orchestrator. It decides how
 # the compiler is invoked, not what runs on the device, so it is not part of
 # the runtime identity. Android and iOS likewise exclude their top-level build
 # drivers. Only device-resident sources and resources belong here.
 'harmony':['device/harmony/uitest/*.cpp','device/harmony/uitest/*.h','device/harmony/AppScope/**/*.png','device/harmony/entry/src/main/resources/**/*.png','device/harmony/AppScope/**/*.json5','device/harmony/AppScope/**/*.json','device/harmony/entry/src/main/**/*.ets','device/harmony/entry/src/main/**/*.json5','device/harmony/entry/src/main/**/*.json','device/harmony/entry/src/ohosTest/**/*.ets','device/harmony/entry/src/ohosTest/module.json5','device/harmony/entry/build-profile.json5','device/harmony/entry/oh-package.json5','device/harmony/oh-package.json5','device/harmony/hvigor/hvigor-config.json5']}
native_patterns['ios'] += [
 'device/ios/AgentApp/**/*.swift',
 'device/ios/AgentApp/**/*.plist',
 'device/ios/AgentApp/**/*.entitlements',
 'device/ios/PacketTunnel/**/*.swift',
 'device/ios/PacketTunnel/**/*.plist',
 'device/ios/PacketTunnel/**/*.entitlements',
]
native_patterns['harmony'] += [
 'device/harmony/entry/src/main/cpp/**/*.cpp',
 'device/harmony/entry/src/main/cpp/**/*.h',
 'device/harmony/entry/src/main/cpp/**/*.hpp',
 'device/harmony/entry/src/main/cpp/**/CMakeLists.txt',
 'device/harmony/entry/src/main/cpp/**/*.cmake',
 'device/harmony/entry/src/main/cpp/**/*.d.ts',
]
identity_paths={'android':'device/android/app/src/main/java/dev/vilox/mobile/NativeIdentity.kt','ios':'device/ios/Shared/NativeIdentity.swift','harmony':'device/harmony/entry/src/main/ets/native/NativeIdentity.ets'}
native_hashes={};native_manifest={}
for platform,patterns in native_patterns.items():
 paths=set()
 for pattern in patterns:paths.update(p.relative_to(ROOT).as_posix() for p in ROOT.glob(pattern) if p.is_file())
 if platform=='android':paths={path for path in paths if not path.endswith('_test.go')}
 paths.discard(identity_paths[platform]);items=[]
 for path in sorted(paths):
  content=out[path] if path in out else (ROOT/path).read_bytes()
  items.append({'path':path,'sha256':hashlib.sha256(content).hexdigest()})
 source_hash=hashlib.sha256(json.dumps(items,separators=(',',':')).encode()).hexdigest();native_hashes[platform]=source_hash;native_manifest[platform]={'sourceHash':source_hash,'files':items}
 header='// Code generated by contracts/generate.py; DO NOT EDIT.\n'
 if platform=='android':content=header+'package dev.vilox.mobile\nobject NativeIdentity { const val schemaHash="'+native_digest+'"; const val sourceHash="'+source_hash+'"; const val gestureDurationMs: Long = '+str(schema['x-platform-input-defaults']['android']['gesture']['durationMs'])+'L }\n'
 elif platform=='ios':content=header+'enum NativeIdentity { static let schemaHash="'+native_digest+'"; static let sourceHash="'+source_hash+'" }\n'
 else:content=header+'export class NativeIdentity { static readonly schemaHash: string="'+native_digest+'"; static readonly sourceHash: string="'+source_hash+'"; }\n'
 out[identity_paths[platform]]=content.encode()
out['contracts/generated/native-source-manifest.json']=(json.dumps(native_manifest,indent=2)+'\n').encode()
native_go='\nvar NativeSourceHashes=map[string]string{'+','.join(json.dumps(k)+':'+json.dumps(v) for k,v in native_hashes.items())+'}\n'
out['engine/internal/contracts/generated.go']=subprocess.run(['gofmt'],input=out['engine/internal/contracts/generated.go']+native_go.encode(),stdout=subprocess.PIPE,check=True).stdout
manifest={p:hashlib.sha256(b).hexdigest() for p,b in out.items()}
out['contracts/generated/manifest.json']=(json.dumps({'schemaHash':digest,'protocolVersion':schema['protocolVersion'],'nativeSchemaHash':native_digest,'nativeProtocolVersion':native_schema['protocolVersion'],'files':manifest},indent=2)+'\n').encode()
bad=[]
for p,b in out.items():
    f=ROOT/p
    if '--check' in sys.argv:
        if not f.exists() or f.read_bytes()!=b:bad.append(p)
    elif not f.exists() or f.read_bytes()!=b:f.parent.mkdir(parents=True,exist_ok=True);f.write_bytes(b)
if bad:sys.exit('Generated protocol differs: '+', '.join(bad))
print(('Checked' if '--check' in sys.argv else 'Generated'),len(out),'files;',digest)
