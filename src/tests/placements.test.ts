import assert from 'node:assert/strict';
import test from 'node:test';
import { CaseSchema } from '../contracts.js';
import { placements, placementById } from '../placements.js';

test('advertising catalog separates placements from landing journeys and rejects unknown case attribution', () => {
  assert.equal(new Set(placements.map(p => p.id)).size, placements.length);
  assert.equal(placements.filter(p => p.kind === 'placement').length, 17);
  assert.equal(placements.filter(p => p.kind === 'journey').length, 6);
  for (const id of ['home_feed', 'splash', 'topview', 'under_player', 'pause_ad', 'search', 'story', 'story_selection', 'story_subcard', 'dynamic', 'comment', 'popular', 'personal_space', 'live_tab', 'mini_game', 'mini_app', 'h5', 'landing_site', 'business_h5', 'imax']) assert.ok(placementById(id), id);
  const base = { id:'case', title:'example', goal:'example', steps:['observe'], checks:[{id:'ui',kind:'ui_text',description:'check',target:'ad',expected:'ad'}] };
  assert.equal(CaseSchema.parse({...base,placementId:'story'}).placementId,'story');
  assert.throws(()=>CaseSchema.parse({...base,placementId:'invented_placement'}),/Unknown advertising placement/);
});
