import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { unzipSync, strFromU8 } from 'fflate';
import { XMLParser } from 'fast-xml-parser';
import { bytesHash } from './store.js';
import type { SourceDocument, SourceTopic } from './contracts.js';

export async function readSource(file: string): Promise<SourceDocument> {
  const data = await readFile(file);
  return parseSource(path.basename(file), data);
}
export function parseSource(name: string, bytes: Uint8Array): SourceDocument {
  if (bytes.byteLength > 30 * 1024 * 1024) throw new Error('Source exceeds 30 MB');
  const document: SourceDocument = { name, hash: bytesHash(bytes), topics: [], images: {} };
  if (!name.toLowerCase().endsWith('.xmind')) {
    document.topics.push({ id: 'text', text: strFromU8(bytes), path: [name] }); return document;
  }
  let inflated = 0;
  const files = unzipSync(bytes, { filter: info => {
    if (info.originalSize > 30 * 1024 * 1024 || (inflated += info.originalSize) > 80 * 1024 * 1024) throw new Error('XMind decompressed size limit');
    return true;
  } });
  const visit = (topic: any, ancestry: string[], sheet: string, xml = false) => {
    const title = String(topic.title ?? ''); const topicId = String(topic.id || `topic_${document.topics.length}`);
    const image = topic.image?.src ?? topic['xhtml:img']?.['xhtml:src'];
    const notes = topic.notes?.plain?.content ?? topic.notes?.plain ?? topic.notes?.['rich']?.['text'];
    const entry: SourceTopic = { id: `${sheet}:${topicId}`, text: title, path: [...ancestry, title] };
    if (typeof notes === 'string') entry.notes = notes;
    if (typeof image === 'string') entry.image = image;
    document.topics.push(entry);
    if (xml) {
      const groups = topic.children?.topics;
      for (const g of Array.isArray(groups) ? groups : groups ? [groups] : [])
        for (const child of Array.isArray(g.topic) ? g.topic : g.topic ? [g.topic] : []) visit(child, entry.path, sheet, true);
    } else for (const children of Object.values(topic.children ?? {}))
      if (Array.isArray(children)) for (const child of children) visit(child, entry.path, sheet);
  };
  if (files['content.json']) {
    const sheets = JSON.parse(strFromU8(files['content.json']));
    if (!Array.isArray(sheets)) throw new Error('Unsupported XMind JSON');
    for (const [i, sheet] of sheets.entries()) if (sheet.rootTopic) visit(sheet.rootTopic, [sheet.title ?? `Sheet ${i + 1}`], String(sheet.id ?? i));
  } else if (files['content.xml']) {
    const parsed = new XMLParser({ ignoreAttributes: false, attributeNamePrefix: '', processEntities: false }).parse(strFromU8(files['content.xml']));
    const sheets = parsed['xmap-content']?.sheet;
    for (const [i, sheet] of (Array.isArray(sheets) ? sheets : sheets ? [sheets] : []).entries()) if (sheet.topic) visit(sheet.topic, [sheet.title ?? `Sheet ${i + 1}`], String(sheet.id ?? i), true);
  } else throw new Error('XMind contains neither content.json nor content.xml');
  for (const [file, data] of Object.entries(files)) {
    if (file.startsWith('resources/') && /\.(png|jpe?g|webp)$/i.test(file)) document.images[file] = Buffer.from(data).toString('base64');
  }
  if (!document.topics.length) throw new Error('XMind contained no topics');
  return document;
}
