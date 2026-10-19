#!/usr/bin/env python3
"""Disposable fake-only host and UI servers for browser acceptance; Ctrl-C stops exact owned children."""
import base64,hashlib,http.client,json,pathlib,signal,socket,subprocess,tempfile,time,os,uuid
ROOT=pathlib.Path(__file__).resolve().parent.parent
class Unix(http.client.HTTPConnection):
 def __init__(self,path):super().__init__('vilox');self.path=path
 def connect(self):self.sock=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM);self.sock.settimeout(30);self.sock.connect(self.path)
children=[]
try:
 with tempfile.TemporaryDirectory(prefix='vilox-ui-') as state:
  host=subprocess.Popen([str(ROOT/'dist/viloxd'),'--test-provider','--test-devices','3','--state',state,'--worker',str(ROOT/'worker/dist/runner.js')],stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,text=True);children.append(host)
  ready=json.loads(host.stdout.readline());assert ready['status']=='ready';suffix=hashlib.sha256(state.encode()).hexdigest()[:16];keys=json.loads((pathlib.Path(state)/'fake-only-keys.json').read_text());token=base64.b64decode(keys['client/desktop@'+suffix]).decode()
  def rpc(method,params={},ws=''):
   con=Unix(ready['socket']);con.request('POST','/rpc',json.dumps({'method':method,'params':params,'workspaceId':ws,'requestId':str(int(time.time()*1000))+':'+str(uuid.uuid4())}),{'Authorization':'Bearer '+token,'Content-Type':'application/json'});res=json.loads(con.getresponse().read());con.close();assert not res.get('error'),res;return res.get('result')
  ws=rpc('workspace.create',{'name':'商城 · 三设备模拟回归','root':state,'apps':{'fake':'dev.vilox.fixture'}})['workspaceId'];devices=rpc('device.list');ids=[x['deviceId'] for x in devices]
  for index,device in enumerate(devices):rpc('device.alias',{'deviceId':device['deviceId'],'alias':['Android · 模拟设备','iOS · 模拟设备','Harmony · 模拟设备'][index]},ws)
  draft=rpc('case.save',{'title':'登录后首页姓名','sourceKind':'flow','source':'case: 登录后首页姓名\nrequires: {首页姓名: ui}\nsteps:\n  - launch\n  - check: {id: 首页姓名, ui: {id: greeting, text: {equals: "你好，林同学"}}}\n'},ws);frozen=rpc('case.freeze',{'caseId':draft['caseId']},ws);run=rpc('run.start',{'definitionHash':frozen['definitionHash'],'deviceIds':ids,'kind':'regression'},ws)
  for _ in range(100):
   value=rpc('run.status',{'runId':run['runId']},ws)
   if value.get('sealedAt'):break
   time.sleep(.1)
  assert value['verdict']['headline']=='pass',value
  bridge=subprocess.Popen([str(ROOT/'dist/vilox-dev-bridge'),'--state',state],stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,text=True);children.append(bridge);url=bridge.stdout.readline().strip();assert url.startswith('http://127.0.0.1:')
  environment={**os.environ,'VILOX_DEV_BRIDGE':url};vite=subprocess.Popen(['npm','run','dev'],cwd=ROOT/'desktop',env=environment,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,start_new_session=True);children.append(vite)
  (ROOT/'.checks/ui-stack.json').write_text(json.dumps({'state':state,'workspaceId':ws,'runId':run['runId'],'url':'http://127.0.0.1:5123','bridge':url,'realDevices':False},indent=2)+'\n')
  print('Fake-only UI stack ready: http://127.0.0.1:5123',flush=True)
  while all(c.poll() is None for c in children):time.sleep(1)
except KeyboardInterrupt:pass
finally:
 for process in reversed(children):
  if process.poll() is None:
   try:
    if process is children[-1] and len(children)==3:os.killpg(process.pid,signal.SIGTERM)
    else:process.terminate()
    process.wait(timeout=10)
   except subprocess.TimeoutExpired:process.kill();process.wait()
