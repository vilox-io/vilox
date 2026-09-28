import looksSame from 'looks-same';
import type { Observation } from './contracts.js';
import { Store, bytesHash, digest } from './store.js';

export interface DifferenceRegion {
  left: number; top: number; right: number; bottom: number;
  candidates: { id: string; label: string; resourceId: string }[];
}
export interface VisualDifference {
  algorithm: 'looks-same-10.0.1-strict';
  status: 'identical' | 'changed' | 'not_comparable';
  referenceHash: string; candidateHash: string;
  width: number; height: number;
  differentPixels?: number; totalPixels?: number;
  regions: DifferenceRegion[]; regionsTruncated: boolean;
  reason: string; durationMs: number; diffPath?: string;
}

export function pngSize(bytes: Buffer) {
  if (bytes.length < 33 || !bytes.subarray(0, 8).equals(Buffer.from([137,80,78,71,13,10,26,10])) || bytes.toString('ascii', 12, 16) !== 'IHDR') throw Error('视觉证据不是完整 PNG');
  const width = bytes.readUInt32BE(16), height = bytes.readUInt32BE(20);
  if (!width || !height || width * height > 16_000_000 || bytes.length > 64 * 1024 * 1024) throw Error('视觉证据尺寸超出本地比较预算');
  return { width, height };
}

/** Detects visual changes, never decides whether a business requirement passed. */
export async function comparePixels(reference: Buffer, candidate: Buffer, observation?: Observation): Promise<{ result: VisualDifference; diff?: Buffer }> {
  const start = performance.now(), old = pngSize(reference), current = pngSize(candidate);
  const base: VisualDifference = { algorithm: 'looks-same-10.0.1-strict', status: 'not_comparable', referenceHash: bytesHash(reference), candidateHash: bytesHash(candidate),
    ...current, regions: [], regionsTruncated: false, reason: '', durationMs: 0 };
  if (old.width !== current.width || old.height !== current.height) return { result: { ...base, reason: '图像尺寸不同，需要重新对齐观察条件；未缩放图片掩盖布局变化', durationMs: performance.now() - start } };
  if (base.referenceHash === base.candidateHash) return { result: { ...base, status: 'identical', differentPixels: 0, totalPixels: current.width * current.height, reason: '图像字节相同；不代表网络与业务检查通过', durationMs: performance.now() - start } };
  const compared = await looksSame(reference, candidate, { strict: true, ignoreAntialiasing: false, ignoreCaret: false, shouldCluster: true, clustersSize: 8, createDiffImage: true });
  const regions = compared.equal ? [] : compared.diffClusters;
  const canLink = observation && observation.width === current.width && observation.height === current.height && !observation.treeError;
  const result: VisualDifference = { ...base, status: compared.equal ? 'identical' : 'changed', differentPixels: compared.differentPixels, totalPixels: compared.totalPixels,
    regions: regions.slice(0, 100).map(region => ({ ...region, candidates: canLink ? observation.elements.filter(e => {
      const [left, top, right, bottom] = e.bounds;
      return e.visible !== false && right > left && bottom > top && left <= region.right && right > region.left && top <= region.bottom && bottom > region.top;
    }).sort((a, b) => (a.bounds[2]-a.bounds[0])*(a.bounds[3]-a.bounds[1]) - (b.bounds[2]-b.bounds[0])*(b.bounds[3]-b.bounds[1]))
      .slice(0, 6).map(e => ({ id: e.id, label: (e.text || e.description).slice(0, 200), resourceId: e.resourceId })) : [] })),
    regionsTruncated: regions.length > 100, reason: compared.equal ? '解码像素相同；不代表业务检查通过' : '存在可定位的像素变化；须结合输入、要求及可比条件判断', durationMs: performance.now() - start };
  return { result, diff: compared.diffImage ? await compared.diffImage.createBuffer('png') : undefined };
}

export async function saveVisualDifference(store: Store, runId: string, reference: Buffer, candidate: Buffer, observation?: Observation) {
  const key = digest({ algorithm: 'looks-same-10.0.1-strict', old: bytesHash(reference), current: bytesHash(candidate), observationId: observation?.id });
  try { return await store.get<VisualDifference>(`runs/${runId}`, 'diff-' + key); } catch (error: any) { if (error.code !== 'ENOENT') throw error; }
  const { result, diff } = await comparePixels(reference, candidate, observation);
  if (diff) {
    const file = `diff-${key}.png`;
    try { result.diffPath = await store.blob(runId, file, diff); }
    catch (error: any) { if (error.code !== 'EEXIST') throw error; result.diffPath = `runs/${runId}/${file}`; }
  }
  try { await store.put(`runs/${runId}`, 'diff-' + key, result, true); }
  catch (error: any) { if (error.code !== 'EEXIST') throw error; }
  await store.event(runId, 'visual_difference', { ...result, observationId: observation?.id });
  return result;
}
