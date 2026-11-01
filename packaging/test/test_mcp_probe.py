"""Exercise the verifier's real stdio lifecycle without starting an Engine."""
from pathlib import Path
import asyncio
import json
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import plugin


class MCPProbeTests(unittest.TestCase):
    def probe(self, source, folder):
        child = Path(folder) / 'probe.py'
        child.write_text(source)
        return asyncio.run(plugin.probe_mcp(
            {'command': sys.executable, 'args': ['-u', str(child)]}, folder))

    def test_discovery_finishes_before_the_verifier_closes_its_session(self):
        source = '''import json,sys
request=json.loads(sys.stdin.readline())
assert request['method']=='initialize' and request['params']['clientInfo']
print(json.dumps({'jsonrpc':'2.0','id':request['id'],'result':{'serverInfo':{'version':'1.1.1'}}}),flush=True)
notification=json.loads(sys.stdin.readline())
assert notification['method']=='notifications/initialized' and 'id' not in notification
request=json.loads(sys.stdin.readline())
assert request['method']=='tools/list'
print(json.dumps({'jsonrpc':'2.0','id':request['id'],'result':{'tools':[]}}),flush=True)
assert sys.stdin.read()==''
'''
        with tempfile.TemporaryDirectory() as folder:
            replies = self.probe(source, folder)
        self.assertEqual([reply['id'] for reply in replies], [1, 2])

    def test_rpc_error_is_a_failed_probe_and_is_not_replayed(self):
        source = '''import json,sys
from pathlib import Path
request=json.loads(sys.stdin.readline())
Path('requests.json').write_text(json.dumps([request]))
print(json.dumps({'jsonrpc':'2.0','id':request['id'],'error':{'code':-32800,'message':'Request cancelled'}}),flush=True)
sys.stdin.read()
'''
        with tempfile.TemporaryDirectory() as folder:
            with self.assertRaisesRegex(SystemExit, 'Bundled MCP discovery failed:.*Request cancelled'):
                self.probe(source, folder)
            requests = json.loads((Path(folder) / 'requests.json').read_text())
        self.assertEqual([request['method'] for request in requests], ['initialize'])

    def test_early_child_exit_is_not_a_successful_discovery(self):
        with tempfile.TemporaryDirectory() as folder:
            with self.assertRaisesRegex(SystemExit, 'closed before its discovery response'):
                self.probe('import sys\nsys.stdin.readline()\n', folder)
