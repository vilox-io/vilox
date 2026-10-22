import concurrent.futures
import json
import threading
import unittest
import urllib.error
import urllib.request

from server import make_server


class FixtureBackendTest(unittest.TestCase):
    def setUp(self):
        self.server = make_server(nonce='isolated-fixture-test')
        self.thread = threading.Thread(target=self.server.serve_forever)
        self.thread.start()
        self.client = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()

    def request(self, method, path, body=None, token=None):
        request = urllib.request.Request(self.server.fixture_origin + path, method=method,
                                         data=json.dumps(body).encode() if body is not None else None,
                                         headers={'Content-Type': 'application/json', **({'Authorization': 'Bearer ' + token} if token else {})})
        try:
            response = self.client.open(request, timeout=3)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            return response.status, json.load(response)

    def test_login_uses_seeded_data_and_delete_revokes_session(self):
        status, user = self.request('POST', '/qa/users', {'displayName': '真实夹具姓名', 'tier': 'premium', 'password': 'fixture-only'})
        self.assertEqual(status, 201)
        self.assertNotIn('password', user)
        self.assertEqual(user['apiOrigin'], self.server.fixture_origin)
        self.assertEqual(self.request('POST', '/login', {'username': user['username'], 'password': 'wrong'})[0], 401)
        status, login = self.request('POST', '/login', {'username': user['username'], 'password': 'fixture-only'})
        self.assertEqual(status, 200)
        token = login['sessionToken']
        self.assertEqual(self.request('GET', '/home', token=token), (200, {'displayName': '真实夹具姓名', 'greeting': '你好，真实夹具姓名'}))
        self.assertEqual(self.request('GET', '/profile', token=token), (200, {'tier': 'premium', 'label': '高级会员'}))
        status, results = self.request('GET', '/search?q=Vilox', token=token)
        self.assertEqual(status, 200)
        self.assertEqual([item['id'] for item in results['items']], ['basics', 'advanced'])
        self.assertEqual(self.request('GET', '/qa/users/' + user['id'] + '/state'), (200, {'exists': True, 'displayName': '真实夹具姓名', 'tier': 'premium', 'loginCount': 1, 'homeCount': 1, 'profileCount': 1, 'searchCount': 1}))
        self.assertEqual(self.request('DELETE', '/qa/users/' + user['id'])[0], 200)
        self.assertEqual(self.request('GET', '/qa/users/' + user['id'] + '/state'), (200, {'exists': False}))
        self.assertEqual(self.request('GET', '/home', token=token)[0], 401)

    def test_concurrent_accounts_do_not_share_business_state(self):
        def seed(index):
            _, user = self.request('POST', '/qa/users', {'displayName': 'user-' + str(index)})
            _, login = self.request('POST', '/login', {'username': user['username'], 'password': 'fixture-only'})
            _, home = self.request('GET', '/home', token=login['sessionToken'])
            return user, home
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as executor:
            results = list(executor.map(seed, range(8)))
        self.assertEqual(len({user['id'] for user, _ in results}), 8)
        for index, (user, home) in enumerate(results):
            self.assertEqual(home['greeting'], '你好，user-' + str(index))
            _, state = self.request('GET', '/qa/users/' + user['id'] + '/state')
            self.assertEqual((state['loginCount'], state['homeCount'], state['profileCount']), (1, 1, 0))

    def test_unknown_routes_and_unseeded_sessions_never_return_business_defaults(self):
        self.assertEqual(self.request('GET', '/profile')[0], 401)
        self.assertEqual(self.request('GET', '/home')[0], 401)
        self.assertEqual(self.request('GET', '/search')[0], 401)
        self.assertEqual(self.request('GET', '/qa/users/missing/state'), (200, {'exists': False}))
        self.assertEqual(self.request('GET', '/does-not-exist')[0], 404)
        self.assertEqual(self.request('GET', '/health'), (200, {'fixture': True, 'ready': True, 'nonce': 'isolated-fixture-test'}))


if __name__ == '__main__':
    unittest.main()
