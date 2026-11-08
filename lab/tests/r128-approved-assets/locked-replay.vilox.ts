import {expect,test} from '@vilox/test';
import '../vilox.config';
test('R128 reviewed portable AI lock replays real navigation without model', {platforms:['android'],requires:{home:'ui',form:'ui',echo:'ui',restored:'value'}}, async c=>{
 await c.app.launch({expectedApp:'dev.vilox.lab',arguments:{labStartup:'off'}});
 await expect(c.ui.getByText('Login & Forms'),'home').toHaveText('Login & Forms');
 await c.app.ai.tap('The home screen button labelled Login & Forms',{app:'dev.vilox.lab'});
 const nickname=c.ui.locator({id:'lab-login-nickname'});
 await expect(nickname,'form').toBeVisible();
 const original=await nickname.inputValue();
 await nickname.fill('R128 locked replay 小明🙂',{app:'dev.vilox.lab'});
 await expect(c.ui.locator({id:'lab-login-nickname-echo'}),'echo').toHaveText('Nickname: R128 locked replay 小明🙂');
 await nickname.fill(original,{app:'dev.vilox.lab'});
 await expect(await nickname.inputValue(),'restored').toEqual(original);
});
