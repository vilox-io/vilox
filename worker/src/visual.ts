import { deflateSync, inflateSync } from "node:zlib";

// Pure-TypeScript PNG raster codec. Decodes PNG input and re-encodes PNG for
// template matching and visual health measurement. No native modules: the
// only codecs required in practice are PNG screenshots produced by the
// device executors.

interface Raster {
  width: number;
  height: number;
  channels: number;
  data: Buffer;
}

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function paeth(a: number, b: number, c: number): number {
  const p = a + b - c;
  const pa = Math.abs(p - a);
  const pb = Math.abs(p - b);
  const pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

export function decodePng(input: Buffer): Raster {
  if (input.length < 8 || !input.subarray(0, 8).equals(PNG_SIGNATURE)) throw new Error("PNG_SIGNATURE_INVALID");
  let offset = 8;
  let width = 0;
  let height = 0;
  let bitDepth = 0;
  let colorType = 0;
  let palette: Buffer | undefined;
  let transparency: Buffer | undefined;
  const idat: Buffer[] = [];
  while (offset + 12 <= input.length) {
    const length = input.readUInt32BE(offset);
    const type = input.toString("ascii", offset + 4, offset + 8);
    const body = input.subarray(offset + 8, offset + 8 + length);
    if (type === "IHDR") {
      width = body.readUInt32BE(0);
      height = body.readUInt32BE(4);
      bitDepth = body[8];
      colorType = body[9];
      if (body[12] !== 0) throw new Error("PNG_INTERLACE_UNSUPPORTED");
    } else if (type === "PLTE") {
      palette = body;
    } else if (type === "tRNS") {
      transparency = body;
    } else if (type === "IDAT") {
      idat.push(Buffer.from(body));
    } else if (type === "IEND") {
      break;
    }
    offset += 12 + length;
  }
  if (!width || !height) throw new Error("PNG_IHDR_MISSING");
  const indexed = colorType === 3;
  const depths = indexed ? [1, 2, 4, 8] : [8, 16];
  if (!depths.includes(bitDepth)) throw new Error("PNG_BIT_DEPTH_UNSUPPORTED:" + bitDepth);
  const sourceChannels = colorType === 6 ? 4 : colorType === 2 ? 3 : colorType === 0 || indexed ? 1 : 0;
  if (!sourceChannels) throw new Error("PNG_COLOR_TYPE_UNSUPPORTED:" + colorType);
  const bytesPerSample = bitDepth === 16 ? 2 : 1;
  const sampleWidth = sourceChannels * bytesPerSample;
  const stride = indexed ? Math.ceil(width * bitDepth / 8) : width * sampleWidth;
  const inflated = inflateSync(Buffer.concat(idat));
  const expected = (stride + 1) * height;
  if (inflated.length < expected) throw new Error("PNG_DATA_TRUNCATED");
  // 16-bit samples are filtered at full sample width; we unfilter the full row
  // and keep the high byte of each sample so PNG output stays 8-bit clean.
  const data = Buffer.allocUnsafe(stride * height);
  for (let y = 0; y < height; y++) {
    const filter = inflated[y * (stride + 1)];
    const rowIn = y * (stride + 1) + 1;
    const rowOut = y * stride;
    for (let x = 0; x < stride; x++) {
      const raw = inflated[rowIn + x];
      const left = x >= sampleWidth ? data[rowOut + x - sampleWidth] : 0;
      const up = y > 0 ? data[rowOut + x - stride] : 0;
      const upLeft = y > 0 && x >= sampleWidth ? data[rowOut + x - stride - sampleWidth] : 0;
      let value: number;
      switch (filter) {
        case 0: value = raw; break;
        case 1: value = raw + left; break;
        case 2: value = raw + up; break;
        case 3: value = raw + ((left + up) >> 1); break;
        case 4: value = raw + paeth(left, up, upLeft); break;
        default: throw new Error("PNG_FILTER_UNSUPPORTED:" + filter);
      }
      data[rowOut + x] = value & 0xff;
    }
  }
  if (indexed) {
    if (!palette || !palette.length || palette.length % 3 || palette.length > 3 * (1 << bitDepth))
      throw new Error("PNG_PALETTE_INVALID");
    const rgba = Buffer.allocUnsafe(width * height * 4);
    const mask = (1 << bitDepth) - 1;
    for (let y = 0; y < height; y++) {
      for (let x = 0; x < width; x++) {
        // Indexed rows are byte-aligned and pack the leftmost pixel in the high bits.
        const bit = x * bitDepth;
        const packed = data[y * stride + Math.floor(bit / 8)];
        const index = (packed >> (8 - bitDepth - bit % 8)) & mask;
        if (index * 3 >= palette.length) throw new Error("PNG_PALETTE_INDEX_INVALID");
        const offset = (y * width + x) * 4;
        rgba[offset] = palette[index * 3];
        rgba[offset + 1] = palette[index * 3 + 1];
        rgba[offset + 2] = palette[index * 3 + 2];
        rgba[offset + 3] = transparency?.[index] ?? 255;
      }
    }
    return { width, height, channels: 4, data: rgba };
  }
  if (bitDepth === 8) return { width, height, channels: sourceChannels, data };
  const channels = sourceChannels;
  const outStride = width * channels;
  const compact = Buffer.allocUnsafe(outStride * height);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < outStride; x++) {
      compact[y * outStride + x] = data[y * stride + x * 2];
    }
  }
  return { width, height, channels, data: compact };
}

function crc32(buf: Buffer): number {
  let table = crc32.table;
  if (!table) {
    table = new Int32Array(256);
    for (let n = 0; n < 256; n++) {
      let c = n;
      for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
      table[n] = c;
    }
    crc32.table = table;
  }
  let crc = -1;
  for (let i = 0; i < buf.length; i++) crc = (crc >>> 8) ^ table[(crc ^ buf[i]) & 0xff];
  return (crc ^ -1) >>> 0;
}
crc32.table = undefined as Int32Array | undefined;

function pngChunk(type: string, data: Buffer): Buffer {
  const length = Buffer.alloc(4);
  length.writeUInt32BE(data.length, 0);
  const typed = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(typed), 0);
  return Buffer.concat([length, typed, crc]);
}

export function encodePng(raster: Raster): Buffer {
  const { width, height, channels, data } = raster;
  const colorType = channels === 4 ? 6 : channels === 3 ? 2 : 0;
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;
  ihdr[9] = colorType;
  const stride = width * channels;
  const rawscan = Buffer.allocUnsafe((stride + 1) * height);
  for (let y = 0; y < height; y++) {
    rawscan[y * (stride + 1)] = 0;
    data.copy(rawscan, y * (stride + 1) + 1, y * stride, (y + 1) * stride);
  }
  return Buffer.concat([
    PNG_SIGNATURE,
    pngChunk("IHDR", ihdr),
    pngChunk("IDAT", deflateSync(rawscan, { level: 6 })),
    pngChunk("IEND", Buffer.alloc(0)),
  ]);
}
