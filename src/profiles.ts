import {GenericTestProfile, type TestProfile} from '@vela/wright';
import {BilibiliProfile} from '@vela/profile-bilibili';

const profiles: readonly TestProfile[] = Object.freeze([new GenericTestProfile(), new BilibiliProfile()]);

export function profileFor(id: string): TestProfile {
  const profile = profiles.find(candidate => candidate.id === id);
  if (!profile) throw new Error(`Unknown Vela test profile: ${id}`);
  return profile;
}

export function listProfiles() { return profiles.map(profile => ({id: profile.id, name: profile.name})); }
