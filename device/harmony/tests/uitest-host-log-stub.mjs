import fs from 'node:fs';
import path from 'node:path';

// Host tests supply the documented SDK logging and anonymous-fd boundaries.
// Official cross builds use the installed SDK headers and libraries unchanged.
export function createUiTestSDKTestInclude(directory) {
  const include=path.join(directory,'include');
  fs.mkdirSync(path.join(include,'hilog'),{recursive:true});
  fs.writeFileSync(path.join(include,'hilog/log.h'),'#pragma once\nenum LogType { LOG_APP = 0 };\nenum LogLevel { LOG_ERROR = 6 };\nextern "C" int OH_LOG_Print(LogType, LogLevel, unsigned int, const char *, const char *, ...);\n');
  fs.mkdirSync(path.join(include,'sys'),{recursive:true});
  fs.writeFileSync(path.join(include,'sys/mman.h'),'#pragma once\n#include_next <sys/mman.h>\n#if defined(__APPLE__)\n#define MFD_CLOEXEC 0x0001U\nextern "C" int memfd_create(const char *, unsigned) noexcept;\n#endif\n');
  return include;
}
