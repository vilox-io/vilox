#!/usr/bin/env python3
"""Exercise the production Demo client through real IPv4/IPv6 HTTP proxies."""
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import socket
import subprocess
import tempfile
import threading

HERE = Path(__file__).resolve().parent


class Proxy(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != 'http://vilox.invalid/profile':
            self.send_error(400)
            return
        body = b'{"ok":true}'
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


class IPv6Proxy(ThreadingHTTPServer):
    address_family = socket.AF_INET6


probe = '''import Foundation
enum ProxyAuthentication {
 struct Credential { let address:String; let token:String; let expiresAt:TimeInterval }
 enum Configuration { case none, invalid, credential(Credential) }
 static let configuration:Configuration = .none
}
@main struct Probe {
 struct Response:Decodable { let ok:Bool }
 static func main() async throws {
  setenv("VILOX_DEMO_API_ORIGIN", "http://vilox.invalid", 1)
  setenv("VILOX_DEMO_PROXY_URL", CommandLine.arguments[1], 1)
  let client = try DemoNetworkClient()
  let response:Response = try await client.request("GET", path:"/profile")
  precondition(response.ok)
  client.close()
 }
}
'''

with tempfile.TemporaryDirectory(prefix='vilox-demo-proxy-') as directory:
    root = Path(directory)
    main = root / 'Probe.swift'
    main.write_text(probe)
    binary = root / 'probe'
    subprocess.run(['xcrun', 'swiftc', '-parse-as-library',
                    str(HERE.parent / 'Demo/NetworkClient.swift'), str(main),
                    '-o', str(binary)], check=True)
    for server_type, host, url_host in [(ThreadingHTTPServer, '127.0.0.1', '127.0.0.1'),
                                        (IPv6Proxy, '::1', '[::1]')]:
        server = server_type((host, 0), Proxy)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            subprocess.run([str(binary), f'http://{url_host}:{server.server_port}'],
                           check=True, timeout=20)
        finally:
            server.shutdown()
            server.server_close()
            thread.join()
print('production Demo client: real IPv4 and IPv6 proxy requests passed')
