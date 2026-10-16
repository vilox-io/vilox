import {PatchSchema, getField, patchValue, type Patch} from '@vilox/wright';

export function bilibiliPatchValue(input: unknown, patches: Patch[]): unknown {
  let output = structuredClone(input);
  for (const raw of patches) {
    const patch = PatchSchema.parse(raw);
    if (patch.op === 'assert_no_view_ad') {
      if (patch.path !== '/cm' || patch.value !== undefined) throw new Error('View ad guard requires /cm without a value');
      continue;
    }
    if (patch.op === 'assert_no_feed_ad') {
      if (!/^\/data\/items\/(0|[1-9]\d*)$/.test(patch.path) || patch.value !== undefined) throw new Error('Feed ad guard requires an item index without a value');
      continue;
    }
    if (patch.op === 'inject_feed_item') {
      if (!/^\/data\/items\/(0|[1-9]\d*)$/.test(patch.path)) throw new Error('Feed injection requires an item index');
      const current = getField(output, patch.path).value as any;
      if (!current || typeof current !== 'object' || current.idx === undefined || current.ad_info != null || current.adInfo != null) throw new Error('Feed slot is absent, occupied or lacks its cursor');
      if (!patch.value || typeof patch.value !== 'object' || Array.isArray(patch.value)) throw new Error('Feed injection requires an item');
      const candidate = structuredClone(patch.value) as Record<string, unknown>;
      candidate.idx = current.idx;
      output = patchValue(output, [{op: 'replace', path: patch.path, value: candidate}]);
      continue;
    }
    if (patch.op === 'inject_story_item') {
      if (!/^\/data\/items\/(0|[1-9]\d*)$/.test(patch.path)) throw new Error('Story injection requires an item index');
      const current = getField(output, patch.path).value as any;
      if (!current || typeof current !== 'object' || Array.isArray(current) || current.ad_info != null || current.adInfo != null) throw new Error('Story slot is absent or occupied');
      if (!patch.value || typeof patch.value !== 'object' || Array.isArray(patch.value) || !(patch.value as any).ad_info || typeof (patch.value as any).ad_info !== 'object' || Array.isArray((patch.value as any).ad_info)) throw new Error('Story injection requires an advertising item');
      output = patchValue(output, [{op: 'replace', path: patch.path, value: patch.value}]);
      continue;
    }
    output = patchValue(output, [patch]);
  }
  return output;
}
