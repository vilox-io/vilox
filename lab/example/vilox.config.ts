import { defineConfig } from '@vilox/test';

const id = 'dev.vilox.lab';

export default defineConfig({
  app: {
    android: { id, artifact: { simulator: 'apps/app-webviewAcceptance.apk' } },
    ios: { id, artifact: { simulator: 'apps/ViloxLab.app' } },
    harmony: {
      id,
      abilityName: 'EntryAbility',
      launchType: 'singleton',
      artifact: { simulator: 'apps/entry-default-unsigned.hap' },
    },
  },
});
