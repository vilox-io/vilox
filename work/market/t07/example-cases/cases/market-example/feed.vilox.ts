import { expect, test } from '@vilox/test';
import { feedTitle } from './helpers/feed';

test('市场示例：推荐流可见', {
  platforms: ['android', 'harmony'],
}, async context => {
  await context.net.mock('market-feed', 'ready');
  await expect(context.ui.getByText(feedTitle()), 'feed').toBeVisible();
});
