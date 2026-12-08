#!/usr/bin/env python3
"""Observe Darwin URLSession against a real isolated TLS HTTP/2 gRPC peer.

The ephemeral peer's certificate is explicitly anchored only in this test's
URLSession delegate. Hostname verification remains enabled; no device, shared
service, system trust store, or production trust policy is changed.
"""
from pathlib import Path
import json
import subprocess
import tempfile

SWIFT = r'''
import Foundation
import Security

final class Trust: NSObject, URLSessionDelegate, @unchecked Sendable {
    let certificate: SecCertificate
    init(_ bytes: Data) { certificate = SecCertificateCreateWithData(nil, bytes as CFData)! }
    func urlSession(_ session: URLSession, didReceive challenge: URLAuthenticationChallenge,
                    completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        guard challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              let trust = challenge.protectionSpace.serverTrust else {
            completionHandler(.performDefaultHandling, nil); return
        }
        SecTrustSetAnchorCertificates(trust, [certificate] as CFArray)
        SecTrustSetAnchorCertificatesOnly(trust, true)
        var failure: CFError?
        guard SecTrustEvaluateWithError(trust, &failure) else {
            FileHandle.standardError.write(Data("fixture trust failure: \(String(describing: failure))\n".utf8))
            completionHandler(.cancelAuthenticationChallenge, nil); return
        }
        completionHandler(.useCredential, URLCredential(trust: trust))
    }
}

@main struct Probe {
    static func main() async throws {
        let delegate = Trust(try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[2])))
        let configuration = URLSessionConfiguration.ephemeral
        configuration.timeoutIntervalForRequest = 5
        let session = URLSession(configuration: configuration, delegate: delegate, delegateQueue: nil)
        defer { session.invalidateAndCancel() }
        for scenario in ["normal", "nonzero", "trailers-only", "truncated"] {
            var request = URLRequest(url: URL(string: CommandLine.arguments[1] + "/" + scenario)!)
            request.httpMethod = "POST"; request.httpBody = Data([0, 0, 0, 0, 2, 10, 0])
            request.setValue("application/grpc", forHTTPHeaderField: "Content-Type")
            request.setValue("trailers", forHTTPHeaderField: "TE")
            var result: [String: Any] = ["scenario": scenario]
            do {
                let (bytes, response) = try await session.data(for: request)
                let http = response as! HTTPURLResponse
                result["httpStatus"] = http.statusCode; result["bodyBytes"] = bytes.count
                result["headers"] = Dictionary(uniqueKeysWithValues: http.allHeaderFields.map { (String(describing: $0.key).lowercased(), String(describing: $0.value)) })
            } catch { result["errorDomain"] = (error as NSError).domain; result["errorCode"] = (error as NSError).code }
            print(String(data: try JSONSerialization.data(withJSONObject: result, options: .sortedKeys), encoding: .utf8)!)
        }
    }
}
'''

NODE = r'''
const http2 = require('node:http2'), fs = require('node:fs');
const server = http2.createSecureServer({key: fs.readFileSync(process.argv[2]), cert: fs.readFileSync(process.argv[3]), allowHTTP1: false});
server.on('stream', (stream, headers) => {
  stream.on('error', () => {});
  const scenario = headers[':path'].slice(1);
  if (scenario === 'trailers-only') {
    stream.respond({':status':200, 'content-type':'application/grpc', 'grpc-status':'7', 'grpc-message':'trailers only', 'x-lab-trailer':'complete'}, {endStream:true}); return;
  }
  stream.respond({':status':200, 'content-type':'application/grpc'}, {waitForTrailers:true});
  if (scenario === 'truncated') {
    stream.write(Buffer.from([0,0,0,0,20,10]));
    setTimeout(() => stream.close(http2.constants.NGHTTP2_INTERNAL_ERROR), 20); return;
  }
  stream.on('wantTrailers', () => stream.sendTrailers({'grpc-status':scenario === 'nonzero' ? '7' : '0', 'grpc-message':scenario === 'nonzero' ? 'permission denied' : '', 'x-lab-trailer':'complete'}));
  stream.end(Buffer.from([0,0,0,0,2,10,0]));
});
server.listen(0, '127.0.0.1', () => console.log(JSON.stringify({port:server.address().port})));
'''

with tempfile.TemporaryDirectory(prefix='vilox-urlsession-trailers-') as directory:
    root = Path(directory)
    key, pem, der = (root / name for name in ['key.pem', 'cert.pem', 'cert.der'])
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
        '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost,IP:127.0.0.1',
        '-addext', 'extendedKeyUsage=serverAuth', '-addext', 'keyUsage=digitalSignature,keyEncipherment',
        '-keyout', str(key), '-out', str(pem)], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    subprocess.run(['openssl', 'x509', '-in', str(pem), '-outform', 'DER', '-out', str(der)], check=True)
    swift, peer, binary = root / 'probe.swift', root / 'peer.cjs', root / 'probe'
    swift.write_text(SWIFT); peer.write_text(NODE)
    subprocess.run(['xcrun', 'swiftc', '-parse-as-library', '-warnings-as-errors', str(swift), '-o', str(binary)], check=True)
    server = subprocess.Popen(['node', str(peer), str(key), str(pem)], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    try:
        port = json.loads(server.stdout.readline())['port']
        completed = subprocess.run([str(binary), f'https://127.0.0.1:{port}', str(der)], check=True, capture_output=True, text=True, timeout=30)
        rows = [json.loads(line) for line in completed.stdout.splitlines()]
        if completed.stderr: print(completed.stderr)
        assert len(rows) == 4, rows
        assert all(row.get('httpStatus') == 200 for row in rows[:3]), rows
        assert rows[2]['headers'].get('grpc-status') == '7', rows
        assert 'errorDomain' in rows[3], rows
        print(json.dumps({'runtime':'Darwin URLSession; isolated actual TLS HTTP/2 peer', 'results':rows}, indent=2))
    finally:
        server.terminate(); server.communicate(timeout=5)
