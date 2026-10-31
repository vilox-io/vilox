import { defineConfig } from '@vilox/test';

// Vilox Lab suite. Ids and texts come from ../spec.yaml; the backend is ../server.
export default defineConfig({
  app: {
    android: { id: 'dev.vilox.lab' },
    ios: { id: 'dev.vilox.lab' },
    harmony: { id: 'dev.vilox.lab', abilityName: 'EntryAbility', launchType: 'singleton', webviewPort: 9222 },
  },
  policy: { flaky: 'strict' },
  run: { retry: { max: 0 } },
});
