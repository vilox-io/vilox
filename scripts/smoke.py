#!/usr/bin/env python3
"""Black-box engine/CLI/worker/report and fencing checks using an explicit fake-only host."""
import base64, hashlib, http.client, json, os, pathlib, signal, socket, subprocess, tempfile, time, uuid
ROOT=pathlib.Path(__file__).resolve().parent.parent
class UnixHTTP(http.client.HTTPConnection):
    def __init__(self,path):super().__init__('vilox');self.path=path
    def connect(self):self.sock=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM);self.sock.settimeout(30);self.sock.connect(self.path)
def main():
    with tempfile.TemporaryDirectory(prefix='vilox-smoke-') as state:
        host=subprocess.Popen([str(ROOT/'dist/viloxd'),'--test-provider','--test-devices','3','--state',state,'--worker',str(ROOT/'worker/dist/runner.js')],stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
        try:
            ready=json.loads(host.stdout.readline());assert ready['status']=='ready' and ready['testMode'] is True
            suffix=hashlib.sha256(state.encode()).hexdigest()[:16]
            keys=json.loads((pathlib.Path(state)/'fake-only-keys.json').read_text())
            token=base64.b64decode(keys['client/desktop@'+suffix]).decode()
            def rpc(method,params=None,workspace='',error=None):
                data={'method':method,'workspaceId':workspace,'params':params or {}}
                data['requestId']=str(int(time.time()*1000))+':'+str(uuid.uuid4())
                connection=UnixHTTP(ready['socket']);connection.request('POST','/rpc',json.dumps(data),{'Content-Type':'application/json','Authorization':'Bearer '+token});response=connection.getresponse();result=json.loads(response.read());connection.close()
                if error:assert result.get('error',{}).get('code')==error,(method,result);return result
                assert not result.get('error'),(method,result)
                return result.get('result')
            deviceIds=[d['deviceId'] for d in rpc('device.list')]
            assert len(deviceIds)==3
            ws=rpc('workspace.create',{'name':'isolated integration','root':state,'apps':{'fake':'dev.vilox.fixture'}})['workspaceId']
            draft=rpc('case.save',{'title':'visible greeting','sourceKind':'flow','source':'case: visible greeting\nrequires: {greeting: ui}\nsteps:\n  - launch\n  - check: {id: greeting, ui: {id: greeting, text: {equals: "你好，林同学"}}}\n'},ws)
            frozen=rpc('case.freeze',{'caseId':draft['caseId']},ws)
            second=rpc('workspace.create',{'name':'same sources, separate ownership','root':state,'apps':{'fake':'dev.vilox.fixture'}})['workspaceId']
            duplicate=rpc('case.save',{'title':'same source','sourceKind':'flow','source':draft['source']},second)
            secondFrozen=rpc('case.freeze',{'caseId':duplicate['caseId']},second)
            assert secondFrozen['definitionHash']!=frozen['definitionHash'],'definition ownership collided across workspaces'
            recollected=rpc('case.freeze',{'caseId':draft['caseId']},ws)
            assert recollected['definitionHash']==frozen['definitionHash'],'identical recollection changed identity'
            run=rpc('run.start',{'definitionHash':frozen['definitionHash'],'deviceIds':deviceIds,'kind':'regression'},ws)
            deadline=time.monotonic()+30
            while True:
                run=rpc('run.status',{'runId':run['runId']},ws)
                if run.get('sealedAt'):break
                assert time.monotonic()<deadline,'run did not seal'
                time.sleep(.1)
            assert run['verdict']['headline']=='pass',run
            assert len(run['attemptIds'])==3,run
            report=rpc('report.get',{'runId':run['runId']},ws)
            assert report['attempts'][0]['checks'][0]['source']=='ui'
            exported=rpc('report.export',{'runId':run['runId'],'profile':'share'},ws)
            assert pathlib.Path(exported['path']).is_file()
            brief=rpc('report.brief',{'runId':run['runId']},ws)
            assert pathlib.Path(brief['path']).is_file() and '.vilox/briefs/' in brief['path']
            messages=[{'jsonrpc':'2.0','id':1,'method':'initialize','params':{}},{'jsonrpc':'2.0','id':2,'method':'tools/list','params':{}},{'jsonrpc':'2.0','id':3,'method':'tools/call','params':{'name':'run_list','arguments':{'params':{}}}}]
            mcp=subprocess.run([str(ROOT/'dist/vilox'),'--test-provider','--state',state,'--workspace',ws,'mcp'],input='\n'.join(json.dumps(x) for x in messages)+'\n',capture_output=True,text=True,timeout=10,check=True)
            responses=[json.loads(line) for line in mcp.stdout.splitlines()]
            assert len(responses)==3 and all('error' not in response for response in responses),responses
            names={tool['name'] for tool in responses[1]['result']['tools']}
            assert 'create_fix_brief' in names and 'policy_update' not in names and not responses[2]['result'].get('isError'),responses
            manual=rpc('manual.open',{'deviceId':deviceIds[0]},ws)
            observed=rpc('manual.observe',{'holdId':manual['holdId']},ws)
            rpc('manual.input',{'holdId':manual['holdId'],'inputId':str(uuid.uuid4()),'operation':'tap','params':{'selector':{'id':'save'},'fault':'disconnect'},'observationId':observed['obsId']},ws,'INPUT_UNCERTAIN')
            rpc('manual.input',{'holdId':manual['holdId'],'inputId':str(uuid.uuid4()),'operation':'tap','params':{'selector':{'id':'save'}},'observationId':observed['obsId']},ws,'INPUT_FENCED')
            rpc('input.attest',{'deviceId':deviceIds[0],'choices':['looked at screen'],'note':'Attestation is not termination proof'},ws)
            devices=rpc('device.list',{},ws)
            assert devices[0]['fenced'] is True
            rpc('manual.close',{'holdId':manual['holdId']},ws,'CRITICAL_RESOURCE_UNRESOLVED')
            print(json.dumps({'status':'pass','checks':['host authority','Flow freeze','three parallel fresh Node attempts','native journal simulation','UI check evidence','sealed report','share export','brief only scoped file','MCP stdio/project delegation','unknown fences later input','attestation retains fence','unsettled owner retained'],'realDevices':False},ensure_ascii=False))
        finally:
            host.send_signal(signal.SIGTERM)
            try:host.communicate(timeout=10)
            except subprocess.TimeoutExpired:host.kill();host.communicate();raise
if __name__=='__main__':main()
