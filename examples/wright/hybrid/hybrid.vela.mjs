import {test,expect} from '@vela/wright';

test('Native and DOM share the same App, assertions and report',{platform:'android'},async({screen,device})=>{
 await device.openUrl('vela-demo://hybrid');
 await expect(screen.getByTestId('vela-hybrid-host')).toBeVisible();
 const page=await screen.webview({url:'file:///android_asset/hybrid.html'});
 await expect(page.getByTestId('web-disabled')).not.toBeEnabled();
 await expect(page.getByTestId('web-aria-disabled')).not.toBeEnabled();
 await page.getByTestId('web-name').fill('Vela');
 await expect(page.getByTestId('web-name')).toHaveValue('Vela');
 await device.execute({operation:'keyboard.hide'});
 await page.getByTestId('web-submit').click();
 await expect(page.getByTestId('web-result')).toHaveText('Submitted: Vela');
 const frame=await page.frame('#frame','about:srcdoc');
 await frame.getByTestId('frame-button').click();
 await expect(frame.getByTestId('frame-button')).toHaveText('Frame done');
 const shadow=await page.shadow('#shadow');
 await shadow.getByTestId('shadow-button').click();
 await expect(shadow.getByTestId('shadow-button')).toHaveText('Shadow done');
 await page.getByTestId('web-navigate').click();
 const changed=await screen.webview({url:'file:///android_asset/hybrid.html#changed'});
 await expect(changed.getByTestId('web-result')).toHaveText('Submitted: Vela');
 await expect(screen.getByTestId('vela-close-hybrid')).toBeVisible();
});
