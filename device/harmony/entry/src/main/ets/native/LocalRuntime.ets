import fs from '@ohos.file.fs';
import util from '@ohos.util';
import { NativeIdentity } from './NativeIdentity';

interface RuntimeDiagnostic { phase: string; sourceHash: string; }
/** Last recorded local phase is diagnostic data, never proof of connectivity. */
export class LocalRuntime {
  static record(directory: string, phase: string): void {
    const temporary = directory + '/.vilox-runtime-' + util.generateRandomUUID(true);
    const value: RuntimeDiagnostic = { phase: phase, sourceHash: NativeIdentity.sourceHash };
    const bytes = new util.TextEncoder().encodeInto(JSON.stringify(value));
    const file = fs.openSync(temporary, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
    try {
      let offset = 0;
      while (offset < bytes.byteLength) {
        const count = fs.writeSync(file.fd, bytes.slice(offset).buffer);
        if (count <= 0) { throw new Error('diagnostic short write'); }
        offset += count;
      }
      fs.fsyncSync(file.fd);
    } finally { fs.closeSync(file); }
    fs.renameSync(temporary, directory + '/vilox-native-runtime.json');
    const dir = fs.openSync(directory, fs.OpenMode.READ_ONLY | fs.OpenMode.DIR);
    try { fs.fsyncSync(dir.fd); } finally { fs.closeSync(dir); }
  }
  static describe(directory: string): string {
    try {
      const path = directory + '/vilox-native-runtime.json';
      if (fs.statSync(path).size > 1024) { return '本机诊断记录不可读'; }
      const value = JSON.parse(fs.readTextSync(path)) as RuntimeDiagnostic;
      if (['prepared', 'listening', 'closed'].indexOf(value.phase) < 0 || !/^[a-f0-9]{64}$/.test(value.sourceHash)) {
        return '本机诊断记录不可读';
      }
      const phase = value.phase === 'listening' ? '已监听' : value.phase === 'closed' ? '已关闭' : '已准备';
      return '上次程序阶段：' + phase + ' · ' + value.sourceHash.substring(0, 12) + '；当前可用性由电脑检查';
    } catch (error) { return '尚无本机程序记录；请在电脑准备测试'; }
  }
}
