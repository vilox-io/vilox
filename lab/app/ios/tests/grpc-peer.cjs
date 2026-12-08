const http2 = require('node:http2');
const fs = require('node:fs');
const sessions = new Set();
function attach(server) {
  server.on('session', s => { sessions.add(s); s.on('close', () => sessions.delete(s)); s.on('error', () => {}); });
  server.on('stream', (stream, headers) => {
    stream.on('error', () => {});
    const chunks = [];
    stream.on('data', data => chunks.push(data));
    stream.on('end', () => {
      const request = Buffer.concat(chunks), path = headers[':path'];
      if (path === '/hold') return;
      if (path === '/trailers-only') {
        stream.respond({ ':status': 200, 'content-type': 'application/grpc', 'grpc-status': '7',
          'grpc-message': 'trailers%20only', 'x-final': 'trailers-only' }, {endStream: true});
        return;
      }
      if (headers['x-lab-client'] !== 'ios' || headers['x-lab-run'] !== 'loopback' ||
          headers['x-lab-server-instance'] !== 'fixture' || headers['te'] !== 'trailers' ||
          request.length < 5 || request[0] !== 0 || request.readUInt32BE(1) !== request.length - 5) {
        stream.respond({ ':status': 400 }); stream.end(); return;
      }
      stream.respond({ ':status': 200, 'content-type': 'application/grpc' }, {waitForTrailers: path !== '/missing-status' && path !== '/truncated'});
      if (path === '/truncated') {
        stream.write(request.subarray(0, 3), () => stream.close(http2.constants.NGHTTP2_INTERNAL_ERROR)); return;
      }
      if (path !== '/missing-status') stream.on('wantTrailers', () => {
        const trailers = {'grpc-status': path === '/nonzero' ? '7' : '0',
          'x-final': path === '/nonzero' ? 'denied' : 'complete',
          'x-binary-bin': 'AQIDBA==', 'x-repeat': ['first', 'second']};
        if (path === '/nonzero') trailers['grpc-message'] = 'permission%20denied%20%F0%9F%90%88';
        if (path === '/large') trailers['x-large'] = 'x'.repeat(7_000);
        stream.sendTrailers(trailers);
      });
      stream.end(path === '/bad-length' ? Buffer.from([0, 0, 0, 0, 8, 10, 1, 65]) : request);
    });
  });
}
const plain = http2.createServer();
const secure = http2.createSecureServer({key: fs.readFileSync(process.argv[2]), cert: fs.readFileSync(process.argv[3]), allowHTTP1: false});
attach(plain); attach(secure);
Promise.all([plain, secure].map(s => new Promise(resolve => s.listen(0, '127.0.0.1', resolve)))).then(() => {
  process.stdout.write(JSON.stringify({origin: `http://127.0.0.1:${plain.address().port}`, tls: `https://127.0.0.1:${secure.address().port}`}) + '\n');
});
process.on('SIGTERM', () => { for (const s of sessions) s.destroy(); plain.close(); secure.close(); });
