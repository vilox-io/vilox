#!/usr/bin/env python3
"""Actual engine/Node concurrency: device-local cancel must not cancel the other two simulated devices."""
import base64,hashlib,http.client,json,pathlib,signal,socket,subprocess,tempfile,time,uuid
ROOT=pathlib.Path(__file__).resolve().parent.parent
class Unix(http.client.HTTPConnection):
 def __init__(self,path):super().__init__('vilox');self.path=path
 def connect(self):self.sock=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM);self.sock.settimeout(30);self.sock.connect(self.path)
with tempfile.TemporaryDirectory(prefix='vilox-parallel-') as state:
 process=subprocess.Popen([str(ROOT/'dist/viloxd'),'--test-provider','--test-devices','3','--test-input-delay-ms','1000','--state',state,'--worker',str(ROOT/'worker/dist/runner.js')],stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
 try:
  info=json.loads(process.stdout.readline());assert info['status']=='ready';keys=json.loads((pathlib.Path(state)/'fake-only-keys.json').read_text());token=base64.b64decode(keys['client/desktop@'+hashlib.sha256(state.encode()).hexdigest()[:16]]).decode()
  def call(method,params={},workspace=''):
   connection=Unix(info['socket']);connection.request('POST','/rpc',json.dumps({'method':method,'workspaceId':workspace,'params':params,'requestId':str(int(time.time()*1000))+':'+str(uuid.uuid4())}),{'Authorization':'Bearer '+token,'Content-Type':'application/json'});response=json.loads(connection.getresponse().read());connection.close();assert not response.get('error'),response;return response.get('result')
  workspace=call('workspace.create',{'name':'device-local cancellation','root':state,'apps':{'fake':'dev.vilox.fixture'}})['workspaceId'];ids=[d['deviceId'] for d in call('device.list')];draft=call('case.save',{'title':'parallel','sourceKind':'flow','source':'case: parallel\nrequires: {greeting: ui}\nsteps:\n  - launch\n  - check: {id: greeting, ui: {id: greeting}}\n'},workspace);definition=call('case.freeze',{'caseId':draft['caseId']},workspace)['definitionHash'];run=call('run.start',{'definitionHash':definition,'deviceIds':ids,'kind':'regression'},workspace)
  deadline=time.monotonic()+15
  while True:
   current=call('device.list',{},workspace)
   if sum(bool(d.get('activeInputId')) for d in current)>=2:break
   assert time.monotonic()<deadline,'parallel workers did not dispatch independently';time.sleep(.02)
  call('run.cancelDevice',{'runId':run['runId'],'deviceId':ids[0]},workspace)
  while True:
   run=call('run.status',{'runId':run['runId']},workspace)
   if run.get('sealedAt'):break
   assert time.monotonic()<deadline,'cancelled run did not close';time.sleep(.05)
  report=call('report.get',{'runId':run['runId']},workspace);outcomes={a['deviceId']:a['verdict']['headline'] for a in report['attempts']};assert outcomes[ids[0]]=='incomplete',outcomes
  assert all(outcomes[d]=='pass' for d in ids[1:]),outcomes
  assert not run.get('cancelRequested') and run['cancelledDeviceIds']==[ids[0]],run
  assert all(not d.get('holdId') and not d['fenced'] for d in call('device.list',{},workspace))
  print(json.dumps({'status':'pass','deviceLocalCancel':True,'otherDevicesContinue':True,'runExitCode':run['verdict']['exitCode'],'outcomes':outcomes,'physicalDevices':False}))
 finally:
  process.send_signal(signal.SIGTERM)
  try:process.communicate(timeout=10)
  except subprocess.TimeoutExpired:process.kill();process.communicate();raise
