import { data, defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: { id: 'dev.vilox.demo' },
    ios: { id: 'dev.vilox.demo' },
    harmony: { id: 'dev.vilox.demo', abilityName: 'EntryAbility', launchType: 'singleton', webviewPort: 9222 },
  },
  assets: ['data/tiers.csv', 'mocks/demo.mockset.yaml', 'mocks/complex-session.json', 'mocks/complex-state.json'],
  mockScopes: {
    ...data.json<Record<string, unknown[]>>('mocks/complex-session.json'),
    ...data.json<Record<string, unknown[]>>('mocks/complex-state.json'),
  },
  network: { mockset: 'mocks/demo.mockset.yaml' },
  policy: { flaky: 'strict' },
  run: { retry: { max: 0 } },
});
