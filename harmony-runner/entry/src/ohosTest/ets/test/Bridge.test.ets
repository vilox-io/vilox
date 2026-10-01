import { describe, it } from '@ohos/hypium';
import { abilityDelegatorRegistry, Driver, ON } from '@kit.TestKit';
import socket from '@ohos.net.socket';
import util from '@ohos.util';

interface Bounds { left: number; top: number; right: number; bottom: number }
interface Request {
  id: number;
  token: string;
  op: string;
  bundle?: string;
  by?: string;
  value?: string;
  expectedBounds?: Bounds;
  text?: string;
  x?: number;
  y?: number;
  x2?: number;
  y2?: number;
  durationMs?: number;
  expectedWidth?: number;
  expectedHeight?: number;
}
interface Response {
  id: number;
  ok: boolean;
  protocol?: number;
  found?: boolean;
  bounds?: Bounds;
  text?: string;
  error?: string;
}

function checkedBundle(value?: string): string {
  if (!value || !/^[A-Za-z0-9_.-]{1,200}$/.test(value)) { throw new Error('Invalid bundle'); }
  return value;
}

function checkedPoint(x?: number, y?: number): void {
  if (!Number.isInteger(x) || !Number.isInteger(y) || x! < 0 || y! < 0 || x! > 10000 || y! > 10000) {
    throw new Error('Invalid point');
  }
}

function checkedSelector(request: Request) {
  const bundle = checkedBundle(request.bundle);
  if (!request.value || request.value.length > 256) { throw new Error('Invalid selector value'); }
  let on = ON.id(request.value);
  if (request.by === 'text') { on = ON.text(request.value); }
  else if (request.by === 'description') { on = ON.description(request.value); }
  else if (request.by === 'type') { on = ON.type(request.value); }
  else if (request.by !== 'id') { throw new Error('Unsupported selector'); }
  return on.inWindow(bundle);
}

async function checkedWindow(driver: Driver, bundle?: string): Promise<void> {
  const window = await driver.findWindow({ bundleName: checkedBundle(bundle) });
  if (!window || !(await window.isFocused())) { throw new Error('Target App is not focused'); }
}

async function checkedDisplay(driver: Driver, request: Request): Promise<void> {
  if (!Number.isInteger(request.expectedWidth) || !Number.isInteger(request.expectedHeight)) { throw new Error('Display geometry is missing'); }
  const size = await driver.getDisplaySize();
  if (size.x !== request.expectedWidth || size.y !== request.expectedHeight) { throw new Error('Display geometry changed'); }
}

async function uniqueTarget(driver: Driver, request: Request) {
  await checkedWindow(driver, request.bundle);
  const matches = await driver.findComponents(checkedSelector(request));
  if (matches.length > 1) { throw new Error('Target is ambiguous'); }
  return matches[0];
}

function sameBounds(actual: Bounds, expected?: Bounds): boolean {
  if (!expected) { return true; }
  return Math.abs(actual.left - expected.left) < 4 && Math.abs(actual.top - expected.top) < 4 &&
    Math.abs(actual.right - expected.right) < 4 && Math.abs(actual.bottom - expected.bottom) < 4;
}

async function execute(driver: Driver, request: Request): Promise<Response> {
  const result: Response = { id: request.id, ok: true };
  if (request.op === 'health') { result.protocol = 1; return result; }
  if (request.op === 'stop') { return result; }
  if (request.op === 'query' || request.op === 'tap' || request.op === 'fill') {
    const target = await uniqueTarget(driver, request);
    if (!target) {
      if (request.op === 'query') { result.found = false; return result; }
      throw new Error('Target is missing');
    }
    const rect = await target.getBounds();
    const bounds: Bounds = { left: rect.left, top: rect.top, right: rect.right, bottom: rect.bottom };
    if (!sameBounds(bounds, request.expectedBounds)) { throw new Error('Target moved'); }
    if (request.op === 'query') {
      result.found = true;
      result.bounds = bounds;
      result.text = await target.getText();
    } else if (request.op === 'tap') {
      await target.click();
    } else {
      if (typeof request.text !== 'string' || request.text.length > 4000) { throw new Error('Invalid input'); }
      await target.clearText();
      if (request.text) { await target.inputText(request.text, { paste: true }); }
      if ((await target.getText()) !== request.text) { throw new Error('Input readback mismatch'); }
    }
    return result;
  }
  await checkedWindow(driver, request.bundle);
  if (request.op === 'back') { await driver.pressBack(); return result; }
  await checkedDisplay(driver, request);
  checkedPoint(request.x, request.y);
  if (request.op === 'tapPoint') { await driver.click(request.x!, request.y!); return result; }
  if (request.op === 'doubleTapPoint') { await driver.doubleClick(request.x!, request.y!); return result; }
  if (request.op === 'longPressPoint') {
    if (!request.durationMs || request.durationMs < 1500 || request.durationMs > 3000) {
      throw new Error('Long press duration must be 1500–3000 ms');
    }
    await driver.longClickAt({ x: request.x!, y: request.y! }, request.durationMs);
    return result;
  }
  if (request.op === 'swipe') {
    checkedPoint(request.x2, request.y2);
    if (!request.durationMs || request.durationMs < 100 || request.durationMs > 3000) {
      throw new Error('Invalid swipe duration');
    }
    const distance = Math.hypot(request.x2! - request.x!, request.y2! - request.y!);
    const speed = Math.round(distance * 1000 / request.durationMs);
    if (speed < 200 || speed > 40000) { throw new Error('Requested swipe duration is unsupported for this distance'); }
    await driver.swipe(request.x!, request.y!, request.x2!, request.y2!, speed);
    return result;
  }
  throw new Error('Unsupported operation');
}

export default function bridgeTest(): void {
  describe('VelaBridge', () => {
    it('serve', 0, async () => {
      const delegator = abilityDelegatorRegistry.getAbilityDelegator();
      const args = abilityDelegatorRegistry.getArguments().parameters;
      const token = args['-s token'];
      const port = Number(args['-s port']);
      if (!token || !/^[a-f0-9]{64}$/.test(token) || !Number.isInteger(port) || port < 1024 || port > 65535) {
        throw new Error('Bridge startup parameters are invalid');
      }
      // TestKit must be created inside a running Hypium case. Creating it in onRun returns null.
      const driver = Driver.create();
      if (!driver) { throw new Error('TestKit driver is unavailable'); }
      const server = socket.constructTCPSocketServerInstance();
      let finish: () => void = () => {};
      let finished = false;
      const done = new Promise<void>((resolve: () => void) => {
        finish = () => { if (!finished) { finished = true; resolve(); } };
      });
      let owner: socket.TCPSocketConnection | undefined;
      const peers: socket.TCPSocketConnection[] = [];
      const handshakeTimeout = setTimeout(finish, 30000);
      server.on('connect', (client: socket.TCPSocketConnection) => {
        if (owner) { void client.close(); return; }
        peers.push(client);
        const authTimeout = setTimeout(() => { void client.close(); }, 5000);
        const decoder = util.TextDecoder.create('utf-8');
        let partial = '';
        let serial = Promise.resolve();
        client.on('close', () => {
          clearTimeout(authTimeout);
          const index = peers.indexOf(client);
          if (index >= 0) { peers.splice(index, 1); }
          if (owner === client) { void serial.then(finish, finish); }
        });
        client.on('message', (message: socket.SocketMessageInfo) => {
          partial += decoder.decodeToString(new Uint8Array(message.message), { stream: true });
          if (partial.length > 65536) { void client.close(); return; }
          let end = partial.indexOf('\n');
          while (end >= 0) {
            const line = partial.slice(0, end);
            partial = partial.slice(end + 1);
            serial = serial.then(async () => {
              let request: Request;
              try { request = JSON.parse(line) as Request; }
              catch (_) { await client.send({ data: JSON.stringify({ id: -1, ok: false, error: 'Invalid JSON' }) + '\n' }); await client.close(); return; }
              if (!request || !Number.isSafeInteger(request.id) || request.id < 0 || request.token !== token) {
                await client.send({ data: JSON.stringify({ id: -1, ok: false, error: 'Unauthorized request' }) + '\n' });
                await client.close();
                return;
              }
              if (owner && owner !== client) { await client.close(); return; }
              if (!owner) { owner = client; clearTimeout(authTimeout); clearTimeout(handshakeTimeout); }
              let response: Response;
              try { response = await execute(driver, request); }
              catch (error) { response = { id: request.id, ok: false, error: String(error).slice(0, 240) }; }
              await client.send({ data: JSON.stringify(response) + '\n' });
              if (request.op === 'stop' && response.ok) { finish(); }
            }).catch(() => { finish(); });
            end = partial.indexOf('\n');
          }
        });
      });
      await server.listen({ address: '127.0.0.1', port });
      await delegator.print('VELA_BRIDGE_READY ' + String(port));
      await done;
      clearTimeout(handshakeTimeout);
      for (const peer of peers) { await peer.close().catch(() => {}); }
      await server.close();
    });
  });
}
