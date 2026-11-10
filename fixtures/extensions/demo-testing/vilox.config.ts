import { defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: { id: 'dev.vilox.demo' },
    ios: { id: 'dev.vilox.demo' },
    harmony: { id: 'dev.vilox.demo', abilityName: 'EntryAbility', launchType: 'singleton' },
  },
  run: { retry: { max: 0 } },
});
