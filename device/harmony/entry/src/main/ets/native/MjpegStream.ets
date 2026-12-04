import image from '@ohos.multimedia.image';
import socket from '@ohos.net.socket';
import util from '@ohos.util';
import { UiTestBackend } from './UiTestBackend';

function frameBytes(jpeg: ArrayBuffer): ArrayBuffer {
  const header = new util.TextEncoder().encodeInto('--vilox\r\nContent-Type: image/jpeg\r\nContent-Length: ' +
    String(jpeg.byteLength) + '\r\n\r\n');
  const bytes = new ArrayBuffer(header.byteLength + jpeg.byteLength + 2);
  const output = new Uint8Array(bytes);
  output.set(header, 0);
  output.set(new Uint8Array(jpeg), header.byteLength);
  output[header.byteLength + jpeg.byteLength] = 13;
  output[header.byteLength + jpeg.byteLength + 1] = 10;
  return bytes;
}

class MjpegClient {
  private connection: socket.TCPSocketConnection;
  private interval: number;
  private maxSide: number;
  private ready: boolean = false;
  private sending: boolean = false;
  private pending?: ArrayBuffer;
  private next: number = 0;
  private closed: boolean = false;
  private onClose: () => void;

  constructor(connection: socket.TCPSocketConnection, fps: number, maxSide: number, onClose: () => void) {
    this.connection = connection;
    this.interval = 1000 / fps;
    this.maxSide = maxSide;
    this.onClose = onClose;
  }

  start(): void {
    this.connection.send({ data: 'HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=vilox\r\n' +
      'Cache-Control: no-store\r\nConnection: close\r\n\r\n' }).then((): void => {
      this.ready = true;
      this.pump();
    }).catch((): void => this.close());
  }

  due(now: number): boolean {
    if (now < this.next) { return false; }
    this.next = now + this.interval;
    return true;
  }

  enqueue(jpeg: ArrayBuffer): void {
    this.pending = jpeg;
    this.pump();
  }

  async scaledJPEG(png: ArrayBuffer): Promise<ArrayBuffer> {
    const source = image.createImageSource(png);
    let pixel: image.PixelMap | undefined;
    let packer: image.ImagePacker | undefined;
    try {
      const info = await source.getImageInfo();
      const width = info.size.width;
      const height = info.size.height;
      if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1 ||
        width > 8192 || height > 8192) {
        throw new Error('mjpeg screenshot geometry invalid');
      }
      const scale = Math.min(1, this.maxSide / Math.max(width, height));
      const targetWidth = Math.max(1, Math.round(width * scale));
      const targetHeight = Math.max(1, Math.round(height * scale));
      pixel = await source.createPixelMap({ desiredSize: { width: targetWidth, height: targetHeight },
        desiredPixelFormat: image.PixelMapFormat.RGBA_8888 });
      packer = image.createImagePacker();
      return await packer.packToData(pixel, { format: 'image/jpeg', quality: 70 });
    } finally {
      if (packer !== undefined) { await packer.release(); }
      if (pixel !== undefined) { await pixel.release(); }
      await source.release();
    }
  }

  close(): void {
    if (this.closed) { return; }
    this.closed = true;
    this.pending = undefined;
    this.onClose();
    this.connection.close().catch((): void => {});
  }

  private pump(): void {
    if (this.closed || !this.ready || this.sending || this.pending === undefined) { return; }
    const jpeg = this.pending;
    this.pending = undefined;
    this.sending = true;
    this.connection.send({ data: frameBytes(jpeg) }).then((): void => {
      this.sending = false;
      this.pump();
    }).catch((): void => this.close());
  }
}

export class MjpegStream {
  private driver: UiTestBackend;
  private clients: Map<number, MjpegClient> = new Map<number, MjpegClient>();
  private sequence: number = 0;
  private running: boolean = false;
  private stopped: boolean = false;
  private epoch: number = 0;

  constructor(driver: UiTestBackend) {
    this.driver = driver;
  }

  add(connection: socket.TCPSocketConnection, fps: number, maxSide: number): void {
    if (this.stopped) { return; }
    const id = ++this.sequence;
    const client = new MjpegClient(connection, fps, maxSide, (): void => {
      this.clients.delete(id);
      if (this.clients.size === 0) {
        this.running = false;
        this.epoch += 1;
      }
    });
    connection.on('close', (): void => client.close());
    this.clients.set(id, client);
    client.start();
    if (!this.running) {
      this.running = true;
      this.epoch += 1;
      this.capture(this.epoch);
    }
  }

  async close(): Promise<void> {
    this.stopped = true;
    this.running = false;
    this.epoch += 1;
    for (const client of this.clients.values()) { client.close(); }
    this.clients.clear();
  }

  private capture(token: number): void {
    if (token !== this.epoch) { return; }
    if (!this.running || this.clients.size === 0 || this.stopped) {
      this.running = false;
      return;
    }
    const started = Date.now();
    // A screenshot and input share the official UiTest lane. DirectUiTest
    // rejects the concurrent call, so this frame is simply dropped.
    this.driver.screenshot().then(async (png: ArrayBuffer): Promise<void> => {
      // One screenshot per cycle; each receiver gets its requested maxSide.
      for (const client of Array.from(this.clients.values())) {
        if (!client.due(started)) { continue; }
        // A slow client keeps at most one pending frame; the next cycle wins.
        client.scaledJPEG(png).then((jpeg: ArrayBuffer): void => client.enqueue(jpeg)).catch((): void => {
          // The next capture retries; a busy lane is not a stream failure.
        });
      }
    }).catch((): void => {
      // Input owns the lane; drop this screenshot and keep the stream alive.
    }).finally((): void => {
      if (token === this.epoch && this.running && !this.stopped) {
        setTimeout((): void => this.capture(token), 1000 / 15);
      }
    });
  }
}
