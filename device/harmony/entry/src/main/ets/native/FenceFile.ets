import fs from '@ohos.file.fs';
import util from '@ohos.util';
import { BusinessError } from '@ohos.base';

export function validEpoch(value: string): boolean { return /^[1-9][0-9]{0,18}$/.test(value); }
export function compareEpoch(left: string, right: string): number {
  if (!validEpoch(left) || !validEpoch(right)) { throw new Error('invalid epoch'); }
  if (left.length !== right.length) { return left.length < right.length ? -1 : 1; }
  return left === right ? 0 : left < right ? -1 : 1;
}
export function incrementEpoch(value: string): string {
  if (!validEpoch(value)) { throw new Error('invalid epoch'); }
  let carry = 1;
  let result = '';
  for (let i = value.length - 1; i >= 0; i--) {
    const digit = Number(value[i]) + carry;
    result = String(digit % 10) + result;
    carry = Math.floor(digit / 10);
  }
  if (carry > 0) { result = '1' + result; }
  if (!validEpoch(result)) { throw new Error('epoch exhausted'); }
  return result;
}

/** Shared by the application and test process, never held across a native await. */
export class FenceFile {
  private directory: string;
  private path: string;
  private lockPath: string;
  constructor(directory: string) {
    this.directory = directory;
    this.path = directory + '/vilox-native-epoch';
    this.lockPath = directory + '/vilox-native-epoch.lock';
  }
  locked<T>(body: () => T): T {
    const lock = fs.openSync(this.lockPath, fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    let owned = false;
    try { lock.tryLock(true); owned = true; return body(); }
    finally { if (owned) { lock.unlock(); } fs.closeSync(lock); }
  }
  existsUnlocked(): boolean {
    try { fs.statSync(this.path); return true; }
    catch (error) { if ((error as BusinessError).code === 13900002) { return false; } throw new Error('local fence I/O unavailable'); }
  }
  readUnlocked(): string {
    const size = fs.statSync(this.path).size;
    if (size < 1 || size > 19) { throw new Error('fence integrity unknown'); }
    const value = fs.readTextSync(this.path);
    if (!validEpoch(value)) { throw new Error('fence integrity unknown'); }
    return value;
  }
  writeUnlocked(value: string): void {
    if (!validEpoch(value)) { throw new Error('invalid epoch'); }
    const temporary = this.directory + '/.vilox-native-epoch-' + util.generateRandomUUID(true);
    const file = fs.openSync(temporary, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
    try {
      const bytes = new util.TextEncoder().encodeInto(value);
      let offset = 0;
      while (offset < bytes.byteLength) {
        const count = fs.writeSync(file.fd, bytes.slice(offset).buffer);
        if (count <= 0) { throw new Error('fence short write'); }
        offset += count;
      }
      fs.fsyncSync(file.fd);
    } finally { fs.closeSync(file); }
    try {
      fs.renameSync(temporary, this.path);
      const directory = fs.openSync(this.directory, fs.OpenMode.READ_ONLY | fs.OpenMode.DIR);
      try { fs.fsyncSync(directory.fd); } finally { fs.closeSync(directory); }
    } finally {
      try { fs.unlinkSync(temporary); }
      catch (error) { if ((error as BusinessError).code !== 13900002) { throw new Error('local fence I/O unavailable'); } }
    }
  }
  async localStop(): Promise<string> {
    const lock = fs.openSync(this.lockPath, fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    let owned = false;
    try {
      await lock.lock(true); owned = true;
      // A fresh UI shell must not claim that an executor was initialized.
      const next = incrementEpoch(this.readUnlocked());
      this.writeUnlocked(next);
      return next;
    } finally { if (owned) { lock.unlock(); } fs.closeSync(lock); }
  }
}
