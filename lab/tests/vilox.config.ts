import { defineConfig } from '@vilox/test';

// Vilox Lab suite. Ids and texts come from ../spec.yaml; the backend is ../server.
// ../prepare.py prepares authorized routes, collects/freezes labPreparation and
// closes those routes after the consumer exits. open() rejects stale/missing routes.
// Never load environment variables or a mutable endpoint file during attempts.
export default defineConfig({
  app: {
    android: { id: 'dev.vilox.lab' },
    ios: { id: 'dev.vilox.lab' },
    harmony: { id: 'dev.vilox.lab', abilityName: 'EntryAbility', launchType: 'singleton', webviewPort: 9222 },
  },
  policy: { flaky: 'strict' },
  // Lab preserves the first failure; explicit crash recovery is a scenario step.
  run: { retry: { max: 0 } },
});
