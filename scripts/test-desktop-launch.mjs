import {_electron as electron,expect} from '@playwright/test';
import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const executablePath=path.resolve(process.argv[2]??path.join(root,'release/desktop/mac-arm64/Vela.app/Contents/MacOS/Vela'));
const output=path.resolve(process.env.VELA_DESKTOP_LAUNCH_REPORT_DIR??path.join(root,'release/desktop/launch-acceptance'));
await mkdir(output,{recursive:true});
const home=await mkdtemp(path.join(os.tmpdir(),'vela-desktop-launch-'));
const report={executablePath,startedAt:new Date().toISOString(),status:'running',pages:[],errors:[],closed:false};
let app;
try{
 const env={...process.env,VELA_HOME:home};delete env.ELECTRON_RUN_AS_NODE;
 app=await electron.launch({executablePath,env,timeout:60000});
 const page=await app.firstWindow();page.on('pageerror',error=>report.errors.push(String(error)));
 await expect(page.getByRole('navigation',{name:'工作台导航'})).toBeVisible({timeout:30000});
 await expect(page.getByLabel('工作环境').locator('option')).not.toHaveCount(0);
 for(const name of ['调试现场','自动验证','运行结果']){
  await page.getByRole('navigation').getByRole('button',{name,exact:true}).click();
  await expect(page.getByRole('navigation').getByRole('button',{name,exact:true})).toHaveClass('selected');
  report.pages.push({name,text:(await page.locator('body').innerText()).slice(0,5000)});
  await page.screenshot({path:path.join(output,`${report.pages.length}.png`)});
 }
 if(report.errors.length)throw Error('Renderer errors: '+report.errors.join('; '));
 report.runtime=await app.evaluate(({app})=>({isPackaged:app.isPackaged,version:app.getVersion(),appPath:app.getAppPath()}));
 if(!report.runtime.isPackaged||!report.runtime.appPath.endsWith('app.asar'))throw Error('Not running packaged application');
 await app.close();app=undefined;report.closed=true;report.status='passed';
}catch(error){report.status='failed';report.failure=String(error.stack??error);process.exitCode=1;}
finally{
 if(app){await app.close();report.closed=true;}
 if(report.closed)await rm(home,{recursive:true,force:true});
 report.finishedAt=new Date().toISOString();await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2));
 console.log(JSON.stringify({status:report.status,output,closed:report.closed,failure:report.failure}));
}
