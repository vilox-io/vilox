#!/usr/bin/env python3
"""Disposable local fixture backend; never connects to a production account or database."""
import argparse,json,threading,uuid
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
users={};guard=threading.Lock()
class Handler(BaseHTTPRequestHandler):
    def log_message(self,*args):pass
    def reply(self,status,value):
        data=json.dumps(value,ensure_ascii=False).encode();self.send_response(status);self.send_header('Content-Type','application/json; charset=utf-8');self.send_header('Content-Length',str(len(data)));self.end_headers();self.wfile.write(data)
    def read(self):
        n=int(self.headers.get('Content-Length','0'))
        if n>1<<20:raise ValueError('fixture body too large')
        return json.loads(self.rfile.read(n) or '{}')
    def do_POST(self):
        try:body=self.read()
        except Exception:self.reply(400,{'error':'invalid fixture input'});return
        if self.path=='/qa/users':
            identifier=str(uuid.uuid4());user={'id':identifier,'username':'user-'+identifier[:8],'displayName':body.get('displayName','林同学'),'tier':body.get('tier','basic'),'password':body.get('password','')}
            with guard:users[identifier]=user
            self.reply(201,{k:v for k,v in user.items() if k!='password'})
        elif self.path=='/login':
            with guard:user=next((u for u in users.values() if u['username']==body.get('username') and u['password']==body.get('password')),None)
            if not user:self.reply(401,{'error':'fixture account missing'});return
            self.reply(200,{'displayName':user['displayName'],'tier':user['tier'],'label':'高级会员' if user['tier']=='premium' else '普通会员'})
        else:self.reply(404,{'error':'unknown fixture route'})
    def do_DELETE(self):
        if not self.path.startswith('/qa/users/'):self.reply(404,{});return
        with guard:users.pop(self.path.rsplit('/',1)[1],None)
        self.reply(200,{'deleted':True})
    def do_GET(self):
        if self.path=='/health':self.reply(200,{'fixture':True,'ready':True})
        elif self.path.startswith('/home'):self.reply(200,{'displayName':'林同学','label':'普通会员'})
        else:self.reply(404,{'error':'unknown fixture route'})
if __name__=='__main__':
    parser=argparse.ArgumentParser();parser.add_argument('--listen',default='127.0.0.1');parser.add_argument('--port',type=int,default=0);args=parser.parse_args()
    server=ThreadingHTTPServer((args.listen,args.port),Handler);print('http://'+server.server_address[0]+':'+str(server.server_address[1]),flush=True)
    try:server.serve_forever()
    finally:server.server_close()
