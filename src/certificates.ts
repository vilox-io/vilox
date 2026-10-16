import { X509Certificate } from 'node:crypto';
import { readFile, writeFile } from 'node:fs/promises';
import type { Device } from '@vilox/wright';
import { AndroidDriver } from '@vilox/device/integration';
import { NetworkWorker } from './network.js';
import { Store } from './store.js';

export async function prepareCertificate(store:Store,worker:NetworkWorker,device?:Device){
  const info=await worker.start();
  const cert=new X509Certificate(await readFile(info.ca));
  if(!cert.ca)throw new Error('Certificate is not a CA');
  const local=store.file('network','Vilox-CA.crt');await writeFile(local,cert.raw,{mode:0o600});
  const remote='/sdcard/Download/Vilox-CA.crt';
  if(device){
    if(device.platform!=='android')throw new Error('This certificate setup currently supports Android');
    await new AndroidDriver(device).adb(['push',local,remote]);
  }
  return{subject:cert.subject,fingerprint256:cert.fingerprint256,validTo:cert.validTo,path:local,devicePath:device?remote:undefined,
    status:'installation-required',instructions:'在手机安全设置中选择安装 CA 证书，选择下载目录的 Vilox-CA.crt。系统身份验证由设备持有人完成。随后用被测 App 的真实 HTTPS 流量验证；证书安装不等于 App 已信任。'};
}
