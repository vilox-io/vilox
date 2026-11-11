import { defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: { id: 'dev.vilox.lab' },
    ios: { id: 'dev.vilox.lab' },
    harmony: { id: 'dev.vilox.lab', abilityName: 'EntryAbility', launchType: 'singleton' },
  },
  run: { retry: { max: 0 } },
});
