import { expect, test } from '@vilox/test';
import { backendState, id, open } from './lab';

test('业务流：浏览、详情、加购、下单、订单列表，后端有订单', {
  timeoutMs: 180000,
  requires: { price: 'ui', badge: 'ui', total: 'ui', placed: 'ui', listed: 'ui', backend: 'value' },
}, async context => {
  const run = await open(context, 'shop');
  const product = id(context, 'lab-product-p03');
  await product.scrollIntoViewIfNeeded({ container: id(context, 'lab-shop-list') });
  await product.click();
  await expect(id(context, 'lab-detail-price'), 'price').toHaveText('¥11.90');
  await id(context, 'lab-detail-add').click();
  await id(context, 'lab-detail-add').click();
  await expect(id(context, 'lab-cart-badge'), 'badge').toHaveText('Cart: 2');
  await id(context, 'lab-cart-open').click();
  await expect(id(context, 'lab-cart-total'), 'total').toHaveText('Total: ¥23.80');
  await id(context, 'lab-cart-checkout').click();
  // Wait on the UI confirmation first so the backend read cannot race the POST.
  await id(context, 'lab-order-success').waitFor({ timeoutMs: 30000 });
  const state = await backendState(context, run);
  if (state.orders.length !== 1) throw new Error('LAB_ORDER_NOT_RECEIVED');
  const orderId = state.orders[0].id;
  await expect(id(context, 'lab-order-success'), 'placed').toHaveText('Order ' + orderId + ' placed');
  await id(context, 'lab-back').click();
  await id(context, 'lab-orders-open').click();
  await expect(id(context, 'lab-order-' + orderId), 'listed').toHaveText(orderId + ' · ¥23.80');
  await expect(state.orders[0].totalCents, 'backend').toEqual(2380);
});
