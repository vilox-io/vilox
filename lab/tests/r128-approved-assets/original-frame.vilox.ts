import {test,expect} from '@vilox/test';
import '../vilox.config';
test('R128 whole-frame baseline preserves actual changed pixels as a failure',{platforms:['android'],requires:{home:'ui',originalFrame:'visual'}},async c=>{
 await c.app.launch({expectedApp:'dev.vilox.lab',arguments:{labStartup:'off'}});
 await expect(c.ui.getByText('Login & Forms'),'home').toHaveText('Login & Forms');
 await expect.visual('originalFrame','R128 Android Lab home original frame').toMatch();
});
