import fs from '@ohos.file.fs';
import util from '@ohos.util';
import crypto from '@ohos.security.cryptoFramework';
import { BusinessError } from '@ohos.base';
export interface PublicInstallation { installationKey: string; }
interface StoredInstallation { privateKey: string; publicKey: string; }
export class Installation {
  static async prepare(directory: string, report?: (stage: string) => Promise<void>): Promise<PublicInstallation> {
    if (report) { await report('key_lock'); }
    const lock = fs.openSync(directory + '/vilox-key.lock', fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    let locked = false;
    try {
      lock.tryLock(true); locked = true;
      const path = directory + '/vilox-installation.json';
      let exists = false;
      try { fs.statSync(path); exists = true; } catch (e) { if ((e as BusinessError).code !== 13900002) { throw new Error('native key storage unavailable'); } }
      if (!exists) {
        if (report) { await report('key_generate'); }
        const key = await crypto.createAsyKeyGenerator('ECC256').generateKeyPair();
        const base64 = new util.Base64Helper();
        const stored: StoredInstallation = { privateKey: base64.encodeToStringSync(key.priKey.getEncoded().data), publicKey: base64.encodeToStringSync(key.pubKey.getEncoded().data) };
        if (report) { await report('key_persist'); }
        const temporary = directory + '/vilox-installation-' + util.generateRandomUUID(true) + '.tmp';
        const file = fs.openSync(temporary, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
        try { fs.writeSync(file.fd, JSON.stringify(stored)); fs.fsyncSync(file.fd); } finally { fs.closeSync(file); }
        fs.renameSync(temporary, path);
      }
      const stored = JSON.parse(fs.readTextSync(path)) as StoredInstallation;
      if (!stored.privateKey || !stored.publicKey) { throw new Error('installation identity is incomplete'); }
      // Verify that both halves of the committed identity can be imported.
      const base64 = new util.Base64Helper();
      await crypto.createAsyKeyGenerator('ECC256').convertKey({ data: base64.decodeSync(stored.publicKey) }, { data: base64.decodeSync(stored.privateKey) });
      return { installationKey: stored.publicKey };
    } finally { if (locked) { lock.unlock(); } fs.closeSync(lock); }
  }
  static privatePEM(directory: string): string {
    const stored = JSON.parse(fs.readTextSync(directory + '/vilox-installation.json')) as StoredInstallation;
    const encoded = stored.privateKey;
    return '-----BEGIN PRIVATE KEY-----\n' + encoded.match(/.{1,64}/g)!.join('\n') + '\n-----END PRIVATE KEY-----\n';
  }
}
