#!/usr/bin/env python3
"""Disposable Demo backend; in-memory fixture accounts never reach a real service."""
import argparse
import hashlib
import ipaddress
import json
import secrets
import socket
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit


class FixtureState:
    def __init__(self):
        self.users = {}
        self.sessions = {}
        self.lock = threading.RLock()

    def public_user(self, user):
        return {key: user[key] for key in ('id', 'username', 'displayName', 'tier')}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def reply(self, status, value):
        data = json.dumps(value, ensure_ascii=False, separators=(',', ':')).encode()
        self.send_response(status)
        self.send_header('Content-Type', 'application/json; charset=utf-8')
        self.send_header('Cache-Control', 'no-store')
        self.send_header('Content-Length', str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def read(self):
        size = int(self.headers.get('Content-Length', '0'))
        if size < 0 or size > 1 << 20:
            raise ValueError('fixture body budget')
        body = json.loads(self.rfile.read(size) or '{}')
        if not isinstance(body, dict):
            raise ValueError('fixture object required')
        return body

    def authenticated(self):
        prefix, _, token = self.headers.get('Authorization', '').partition(' ')
        if prefix != 'Bearer' or not token:
            return None
        state = self.server.fixture_state
        return state.users.get(state.sessions.get(token))

    def do_POST(self):
        try:
            body = self.read()
        except (ValueError, UnicodeError):
            self.reply(400, {'error': 'invalid fixture input'})
            return
        path = urlsplit(self.path).path
        state = self.server.fixture_state
        with state.lock:
            if path == '/qa/users':
                tier = body.get('tier', 'basic')
                display = body.get('displayName', '林同学')
                # Only synthetic test data is provisioned in this disposable server.
                password = body.get('password', 'fixture-only')
                if tier not in ('basic', 'premium') or not isinstance(display, str) or not 1 <= len(display) <= 100 or not isinstance(password, str) or not 1 <= len(password) <= 256:
                    self.reply(400, {'error': 'invalid fixture user'})
                    return
                try:
                    display.encode('utf-8')
                    password_bytes = password.encode('utf-8')
                except UnicodeError:
                    self.reply(400, {'error': 'invalid fixture user'})
                    return
                identifier = str(uuid.uuid4())
                user = {'id': identifier, 'username': 'user-' + identifier,
                        'displayName': display, 'tier': tier,
                        'passwordHash': hashlib.sha256(password_bytes).hexdigest(),
                        'counts': {'loginCount': 0, 'homeCount': 0, 'profileCount': 0, 'searchCount': 0}}
                state.users[identifier] = user
                self.reply(201, {**state.public_user(user), 'apiOrigin': self.server.fixture_origin})
                return
            if path == '/login':
                username, password = body.get('username'), body.get('password')
                try:
                    password_bytes = password.encode('utf-8') if isinstance(password, str) else b''
                except UnicodeError:
                    self.reply(401, {'error': 'fixture login rejected'})
                    return
                user = next((value for value in state.users.values() if value['username'] == username), None)
                if not user or not isinstance(password, str) or not secrets.compare_digest(user['passwordHash'], hashlib.sha256(password_bytes).hexdigest()):
                    self.reply(401, {'error': 'fixture login rejected'})
                    return
                token = secrets.token_urlsafe(32)
                state.sessions[token] = user['id']
                user['counts']['loginCount'] += 1
                self.reply(200, {'sessionToken': token, 'user': state.public_user(user)})
                return
        self.reply(404, {'error': 'unknown fixture route'})

    def do_DELETE(self):
        parts = urlsplit(self.path).path.strip('/').split('/')
        if len(parts) != 3 or parts[:2] != ['qa', 'users']:
            self.reply(404, {'error': 'unknown fixture route'})
            return
        state = self.server.fixture_state
        with state.lock:
            identifier = parts[2]
            state.users.pop(identifier, None)
            state.sessions = {token: user for token, user in state.sessions.items() if user != identifier}
        self.reply(200, {'deleted': True, 'id': identifier})

    def do_GET(self):
        url = urlsplit(self.path)
        if url.path == '/health':
            self.reply(200, {'fixture': True, 'ready': True, 'nonce': self.server.fixture_nonce})
            return
        if url.path == '/contract':
            self.reply(200, {'message': 'backend baseline'})
            return
        parts = url.path.strip('/').split('/')
        state = self.server.fixture_state
        with state.lock:
            if len(parts) in (3, 4) and parts[:2] == ['qa', 'users']:
                user = state.users.get(parts[2])
                if not user:
                    self.reply(200, {'exists': False})
                elif len(parts) == 4 and parts[3] == 'state':
                    self.reply(200, {'exists': True, 'displayName': user['displayName'], 'tier': user['tier'], **user['counts']})
                elif len(parts) == 3:
                    self.reply(200, {'exists': True, 'user': state.public_user(user)})
                else:
                    self.reply(404, {'error': 'unknown fixture route'})
                return
            user = self.authenticated()
            if url.path in ('/home', '/profile', '/search') and user is None:
                self.reply(401, {'error': 'fixture session required'})
                return
            if url.path == '/home':
                user['counts']['homeCount'] += 1
                self.reply(200, {'displayName': user['displayName'], 'greeting': '你好，' + user['displayName']})
                return
            if url.path == '/profile':
                user['counts']['profileCount'] += 1
                self.reply(200, {'tier': user['tier'], 'label': '高级会员' if user['tier'] == 'premium' else '普通会员'})
                return
            if url.path == '/search':
                query = parse_qs(url.query, keep_blank_values=True).get('q', [''])[0]
                if len(query) > 256:
                    self.reply(400, {'error': 'query too long'})
                    return
                user['counts']['searchCount'] += 1
                catalog = [{'id': 'basics', 'title': 'Vilox basics'}, {'id': 'advanced', 'title': 'Vilox advanced'}, {'id': 'other', 'title': 'Other item'}]
                items = [item for item in catalog if query.casefold() in item['title'].casefold()]
                self.reply(200, {'query': query, 'items': items, 'total': len(items)})
                return
        self.reply(404, {'error': 'unknown fixture route'})


def make_server(listen='127.0.0.1', port=0, advertise_host=None, nonce=None):
    address = ipaddress.ip_address(listen)
    advertised = ipaddress.ip_address(advertise_host or listen)
    if advertised.is_unspecified or advertised.is_multicast:
        raise ValueError('explicit fixture advertise address required')
    if not address.is_unspecified and address != advertised:
        raise ValueError('fixture advertise address must match its concrete bind address')
    server_class = ThreadingHTTPServer
    if address.version == 6:
        class IPv6Server(ThreadingHTTPServer):
            address_family = socket.AF_INET6
        server_class = IPv6Server
    server = server_class((listen, port), Handler)
    server.fixture_state = FixtureState()
    host = '[' + str(advertised) + ']' if advertised.version == 6 else str(advertised)
    server.fixture_origin = 'http://' + host + ':' + str(server.server_address[1])
    server.fixture_nonce = nonce or secrets.token_urlsafe(24)
    return server


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--listen', default='127.0.0.1')
    parser.add_argument('--port', type=int, default=0)
    parser.add_argument('--advertise-host')
    parser.add_argument('--nonce')
    args = parser.parse_args()
    server = make_server(args.listen, args.port, args.advertise_host, args.nonce)
    print(server.fixture_origin, flush=True)
    try:
        server.serve_forever()
    finally:
        server.server_close()
