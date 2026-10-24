#include <cassert>
#include <atomic>
#include <cerrno>
#include <cstdarg>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <thread>
#include <vector>
#include <fcntl.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <netinet/in.h>
#include <unistd.h>
#ifndef MSG_NOSIGNAL
#define MSG_NOSIGNAL 0
#endif
namespace {
int ScreenshotMemfdCreate(const char *name, unsigned flags);
int ScreenshotClose(int fd);
off_t ScreenshotSeek(int fd, off_t offset, int whence);
ssize_t ScreenshotRead(int fd, void *buffer, size_t count);
int ScreenshotSocket(int domain, int type, int protocol);
int ScreenshotBind(int fd, const struct sockaddr *address, socklen_t length);
int ScreenshotListen(int fd, int backlog);
}
// Only this translation unit remaps syscalls. The production Screenshot/Call/
// Base64/Serve functions execute unchanged; there is no product testing flag.
#define memfd_create ScreenshotMemfdCreate
#define close ScreenshotClose
#define lseek ScreenshotSeek
#define read ScreenshotRead
#define socket ScreenshotSocket
#define bind ScreenshotBind
#define listen ScreenshotListen
#include "../uitest/uitest_bridge.cpp"
#undef memfd_create
#undef close
#undef lseek
#undef read
#undef socket
#undef bind
#undef listen
namespace {
enum class Scenario { Success, PartialRead, Create, Platform, Fatal, EmptyReply, LargeReply,
    ApiFalse, ApiShape, EmptyImage, SizeShort, SizeExact, SizeLimit, Seek, SeekPosition,
    Read, ReadAfterPartial, Signature, Close };
Scenario scenario = Scenario::Success;
std::string temporaryRoot, backingPath;
int screenshotFD = -1;
int creates = 0, closes = 0, calls = 0, reads = 0;
size_t bytesRead = 0, lastReadRequest = 0;
int listenerCreates = 0, listenerBinds = 0, listenerListens = 0;
int listenerFD = -1;
int diagnosticResult = 0;
struct Diagnostic { LogType type; LogLevel level; unsigned int domain; std::string tag, format, message; };
std::vector<Diagnostic> diagnosticMessages;
std::atomic<size_t> checks{0};
void Require(bool value) { ++checks; assert(value); }
// Valid 1x1 RGBA PNG, including independently calculated chunk CRCs.
const unsigned char png[] = {
    0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a,0x00,0x00,0x00,0x0d,0x49,0x48,0x44,0x52,
    0x00,0x00,0x00,0x01,0x00,0x00,0x00,0x01,0x08,0x06,0x00,0x00,0x00,0x1f,0x15,0xc4,
    0x89,0x00,0x00,0x00,0x0d,0x49,0x44,0x41,0x54,0x78,0x9c,0x63,0x60,0x60,0x60,0xf8,
    0x0f,0x00,0x01,0x04,0x01,0x00,0x5f,0xe5,0xc3,0x4b,0x00,0x00,0x00,0x00,0x49,0x45,
    0x4e,0x44,0xae,0x42,0x60,0x82
};
const std::string expectedPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAX+XDSwAAAABJRU5ErkJggg==";
const std::string privateReply = "{\"exception\":{\"message\":\"PRIVATE_PLATFORM_REPLY_MUST_NOT_LOG\"}}";

int ScreenshotSocket(int domain, int type, int protocol) {
    Require(domain == AF_INET && type == SOCK_STREAM && protocol == 0);
    ++listenerCreates; listenerFD = ::socket(domain, type, protocol);
    Require(listenerFD >= 0); return listenerFD;
}
int ScreenshotBind(int fd, const struct sockaddr *address, socklen_t length) {
    Require(fd == listenerFD && length == sizeof(sockaddr_in));
    const auto *value = reinterpret_cast<const sockaddr_in *>(address);
    Require(value->sin_family == AF_INET && value->sin_addr.s_addr == htonl(INADDR_LOOPBACK) && ntohs(value->sin_port) == 37192);
    ++listenerBinds; return 0;
}
int ScreenshotListen(int fd, int backlog) {
    Require(fd == listenerFD && backlog == 4); ++listenerListens; return 0;
}
int ScreenshotMemfdCreate(const char *name, unsigned flags) {
    ++creates;
    Require(name && std::string(name) == "vilox-screenshot" && flags == MFD_CLOEXEC);
    if (scenario == Scenario::Create) { errno = EACCES; return -1; }
    // Darwin has no memfd_create. Implement only the host test's link boundary
    // with an already-unlinked file; production never sees or operates a path.
    backingPath = temporaryRoot + "/host-anonymous-XXXXXX";
    screenshotFD = ::mkstemp(backingPath.data()); Require(screenshotFD >= 0);
    Require(::unlink(backingPath.c_str()) == 0);
    Require(::fcntl(screenshotFD, F_SETFD, FD_CLOEXEC) == 0);
    return screenshotFD;
}
int ScreenshotClose(int fd) {
    Require(fd == screenshotFD); ++closes;
    const int result = ::close(fd); Require(result == 0);
    // A failed close acknowledgment must not cause a second close of an fd
    // number that the OS may already have released and reused.
    if (scenario == Scenario::Close) { errno = EIO; return -1; }
    return result;
}
off_t ScreenshotSeek(int fd, off_t offset, int whence) {
    Require(fd == screenshotFD && offset == 0 && whence == SEEK_SET);
    if (scenario == Scenario::Seek) { errno = ESPIPE; return -1; }
    const off_t result = ::lseek(fd, offset, whence);
    if (scenario == Scenario::SeekPosition) { errno = EPERM; return 1; }
    return result;
}
ssize_t ScreenshotRead(int fd, void *buffer, size_t count) {
    Require(fd == screenshotFD); ++reads;
    Require(count > 0 && count <= 64 * 1024);
    lastReadRequest = count;
    if (scenario == Scenario::Read || (scenario == Scenario::ReadAfterPartial && reads > 1)) { errno = EIO; return -1; }
    if ((scenario == Scenario::PartialRead || scenario == Scenario::ReadAfterPartial) && count > 7) count = 7;
    const ssize_t result = ::read(fd, buffer, count);
    if (result > 0) bytesRead += static_cast<size_t>(result);
    return result;
}
std::string MaximumPNG() {
    // A valid ancillary tEXt chunk pads the original PNG to the exact limit.
    // Its independently computed CRC preserves actual PNG structure.
    constexpr size_t endChunk = 12;
    const size_t padding = MaxScreenshot - sizeof(png) - endChunk;
    std::string image(reinterpret_cast<const char *>(png), sizeof(png) - endChunk);
    for (const int shift : {24, 16, 8, 0}) image.push_back(static_cast<char>(padding >> shift));
    const size_t chunkStart = image.size();
    image += "tEXt";
    image.append("padding\0", 8);
    image.append(padding - 8, 'x');
    uint32_t crc = 0xffffffff;
    for (size_t i = chunkStart; i < image.size(); ++i) {
        crc ^= static_cast<unsigned char>(image[i]);
        for (int bit = 0; bit < 8; ++bit) crc = (crc >> 1) ^ ((crc & 1) ? 0xedb88320 : 0);
    }
    crc ^= 0xffffffff;
    for (const int shift : {24, 16, 8, 0}) image.push_back(static_cast<char>(crc >> shift));
    image.append(reinterpret_cast<const char *>(png) + sizeof(png) - endChunk, endChunk);
    Require(image.size() == MaxScreenshot);
    return image;
}
RetCode ScreenshotCall(Text input, ReceiveBuffer output, bool *fatal) {
    ++calls;
    Require(std::string(input.data, input.size) == "{\"api\":\"Driver.screenCap\",\"this\":\"Driver#1\",\"args\":[" + std::to_string(screenshotFD) + "]}");
    Require(creates == 1 && closes == 0);
    Require(::fcntl(screenshotFD, F_GETFD) == FD_CLOEXEC);
    struct stat info{};
    Require(::fstat(screenshotFD, &info) == 0 && info.st_nlink == 0);
    Require(::access(backingPath.c_str(), F_OK) == -1 && errno == ENOENT);
    std::string image(reinterpret_cast<const char *>(png), sizeof(png));
    if (scenario == Scenario::Signature) image[0] = 'x';
    if (scenario == Scenario::EmptyImage) image.clear();
    if (scenario == Scenario::SizeShort) image.resize(23);
    if (scenario == Scenario::SizeExact || scenario == Scenario::SizeLimit) image = MaximumPNG();
    if (scenario == Scenario::SizeLimit) image.push_back('x');
    Require(::write(screenshotFD, image.data(), image.size()) == static_cast<ssize_t>(image.size()));
    const std::string reply = scenario == Scenario::Platform ? privateReply
        : scenario == Scenario::ApiFalse ? "{\"result\":false}"
        : scenario == Scenario::ApiShape ? "{\"result\":true,\"private\":\"PRIVATE_PLATFORM_REPLY_MUST_NOT_LOG\"}"
        : "{\"result\":true}";
    Require(output.capacity > reply.size());
    std::memcpy(output.data, reply.data(), reply.size());
    *output.size = scenario == Scenario::EmptyReply ? 0 : scenario == Scenario::LargeReply ? MaxRequest + 1 : reply.size();
    *fatal = scenario == Scenario::Fatal;
    return scenario == Scenario::Platform ? RETCODE_FAIL : RETCODE_SUCCESS;
}
class Diagnostics {
public:
    Diagnostics() { diagnosticMessages.clear(); }
    std::string Finish() {
        std::string result;
        for (const auto &diagnostic : diagnosticMessages) {
            Require(diagnostic.type == LOG_APP && diagnostic.level == LOG_ERROR && diagnostic.domain == 0x3100 && diagnostic.tag == "ViloxUiTest");
            Require(diagnostic.format == "Vilox UiTest screenshot stage=%{public}s errno=%{public}d\n");
            result += diagnostic.message;
        }
        return result;
    }
};
void Reset(Scenario value) {
    scenario = value; backingPath.clear(); screenshotFD = -1;
    creates = closes = calls = reads = 0;
    bytesRead = lastReadRequest = 0;
}
void CheckFileClosed() {
    if (screenshotFD >= 0) {
        Require(closes == 1);
        Require(::fcntl(screenshotFD, F_GETFD) == -1 && errno == EBADF);
        Require(::access(backingPath.c_str(), F_OK) == -1 && errno == ENOENT);
    } else Require(closes == 0);
}
void Case(Scenario value, const std::string &stage, int systemError = 0) {
    Reset(value); Diagnostics diagnostics;
    std::string encoded = "STALE_IMAGE_MUST_NOT_ESCAPE";
    const bool ok = Screenshot("Driver#1", encoded);
    const std::string log = diagnostics.Finish();
    const bool success = value == Scenario::Success || value == Scenario::PartialRead || value == Scenario::SizeExact;
    Require(ok == success);
    if (value == Scenario::SizeExact) {
        Require(encoded.size() == 4 * ((MaxScreenshot + 2) / 3));
        Require(encoded.substr(0, 16) == expectedPNG.substr(0, 16));
        Require(encoded.substr(encoded.size() - 16) == expectedPNG.substr(expectedPNG.size() - 16));
    } else Require(encoded == (success ? expectedPNG : ""));
    Require(log == (success ? "" : "Vilox UiTest screenshot stage=" + stage + " errno=" + std::to_string(systemError) + "\n"));
    Require(log.find("PRIVATE_PLATFORM_REPLY") == std::string::npos && log.find(expectedPNG) == std::string::npos);
    Require(log.find(preparationId) == std::string::npos && log.find("vilox-shot-") == std::string::npos);
    Require(creates == 1 && calls == (value == Scenario::Create ? 0 : 1));
    if (value == Scenario::PartialRead) Require(reads == 11 && bytesRead == sizeof(png));
    if (value == Scenario::EmptyImage) Require(reads == 1 && bytesRead == 0);
    if (value == Scenario::SizeShort) Require(reads == 2 && bytesRead == 23);
    if (value == Scenario::ReadAfterPartial) Require(reads == 2 && bytesRead == 7);
    if (value == Scenario::SizeExact || value == Scenario::SizeLimit) {
        Require(reads == MaxScreenshot / (64 * 1024) + 1 && lastReadRequest == 1);
        Require(bytesRead == MaxScreenshot + (value == Scenario::SizeLimit ? 1 : 0));
    }
    CheckFileClosed();
}
std::string ExchangeScreenshot() {
    int sockets[2]; Require(::socketpair(AF_UNIX, SOCK_STREAM, 0, sockets) == 0);
    std::thread server([&]() { Serve(sockets[1]); Require(::close(sockets[1]) == 0); });
    const std::string request = "GET /" + preparationId + "/screenshot HTTP/1.1\r\nX-Vilox-Object: Driver#1\r\n\r\n";
    Require(::send(sockets[0], request.data(), request.size(), 0) == static_cast<ssize_t>(request.size()));
    Require(::shutdown(sockets[0], SHUT_WR) == 0);
    std::string response; char bytes[4096]; ssize_t count;
    while ((count = ::recv(sockets[0], bytes, sizeof(bytes), 0)) > 0) response.append(bytes, static_cast<size_t>(count));
    Require(count == 0 && ::close(sockets[0]) == 0); server.join();
    return response;
}
RetCode ScreenshotInitLowLevel(LowLevelFunctions *out) {
    Require(out && reinterpret_cast<size_t>(out->callThroughMessage) == sizeof(LowLevelFunctions));
    out->callThroughMessage = ScreenshotCall;
    out->startCapture = [](Text, DataCallback, Text) -> RetCode { return RETCODE_FAIL; };
    return RETCODE_SUCCESS;
}
}
// Link only the SDK logging boundary to this test sink. The production call,
// including its type/domain/public-format contract, executes unchanged.
extern "C" int OH_LOG_Print(LogType type, LogLevel level, unsigned int domain, const char *tag, const char *format, ...) {
    Require(tag && format);
    if (std::strcmp(format, "Vilox UiTest lifecycle stage=%{public}s errno=%{public}d\n") == 0) {
        Require(type == LOG_APP && level == LOG_ERROR && domain == 0x3100 && std::strcmp(tag, "ViloxUiTest") == 0);
        va_list arguments;
        va_start(arguments, format);
        const char *stage = va_arg(arguments, const char *);
        const int systemError = va_arg(arguments, int);
        va_end(arguments);
        Require(stage && std::strcmp(stage, "sdk") == 0 && systemError == 0);
        return diagnosticResult;
    }
    Require(std::strcmp(format, "Vilox UiTest screenshot stage=%{public}s errno=%{public}d\n") == 0);
    va_list arguments;
    va_start(arguments, format);
    const char *stage = va_arg(arguments, const char *);
    const int systemError = va_arg(arguments, int);
    va_end(arguments);
    Require(stage);
    char message[512]; const int size = std::snprintf(message, sizeof(message), "Vilox UiTest screenshot stage=%s errno=%d\n", stage, systemError);
    Require(size >= 0 && static_cast<size_t>(size) < sizeof(message));
    diagnosticMessages.push_back({type, level, domain, tag, format, std::string(message, static_cast<size_t>(size))});
    return diagnosticResult;
}
int main(int argc, char **argv) {
    Require(argc == 2); temporaryRoot = argv[1]; preparationId = std::string("prepare_") + std::string(32, 'b');
    signal(SIGPIPE, SIG_IGN);
    std::string portNumber = "37192";
    char *arguments[] = {preparationId.data(), portNumber.data()};
    UiTestPort port{};
    Require(UiTestExtension_OnInit(port, 2, arguments) == RETCODE_FAIL);
    Require(listenerCreates == 0 && listenerBinds == 0 && listenerListens == 0);
    port.initLowLevelFunctions = ScreenshotInitLowLevel;
    Require(UiTestExtension_OnInit(port, 2, arguments) == RETCODE_SUCCESS);
    Require(listenerCreates == 1 && listenerBinds == 1 && listenerListens == 1);
    // Logging no longer depends on UiTestPort.printLog. The initializer's
    // unbound test socket is closed here without claiming it is a screenshot.
    Require(::close(listenerFD) == 0); listener = listenerFD = -1;
    Case(Scenario::Success, ""); Case(Scenario::PartialRead, "");
    Case(Scenario::Create, "create", EACCES);
    for (const auto value : {Scenario::Platform, Scenario::Fatal, Scenario::EmptyReply, Scenario::LargeReply}) Case(value, "platform_call");
    Case(Scenario::ApiFalse, "api_confirmation"); Case(Scenario::ApiShape, "api_confirmation");
    Case(Scenario::EmptyImage, "size_short"); Case(Scenario::SizeShort, "size_short");
    Case(Scenario::SizeExact, ""); Case(Scenario::SizeLimit, "size_limit");
    Case(Scenario::Seek, "seek", ESPIPE); Case(Scenario::SeekPosition, "seek");
    Case(Scenario::Read, "read", EIO); Case(Scenario::ReadAfterPartial, "read", EIO);
    Case(Scenario::Signature, "png_signature"); Case(Scenario::Close, "close", EIO);
    diagnosticResult = -1;
    Case(Scenario::Platform, "platform_call");
    Require(diagnosticMessages.size() == 1); // No retry, stderr fallback or changed Screenshot result.
    diagnosticResult = 0;
    Reset(Scenario::Success);
    {
        Diagnostics diagnostics; std::string encoded = "STALE_IMAGE_MUST_NOT_ESCAPE";
        Require(!Screenshot("Component#1", encoded) && encoded.empty());
        Require(diagnostics.Finish() == "Vilox UiTest screenshot stage=caller errno=0\n");
        Require(creates == 0 && calls == 0 && closes == 0);
    }
    Reset(Scenario::Platform);
    {
        Diagnostics diagnostics; const std::string response = ExchangeScreenshot();
        Require(response.find("HTTP/1.1 503 Unavailable\r\n") == 0);
        Require(response.substr(response.find("\r\n\r\n") + 4) == "{}");
        Require(response.find("PRIVATE_PLATFORM_REPLY") == std::string::npos);
        Require(diagnostics.Finish() == "Vilox UiTest screenshot stage=platform_call errno=0\n");
        Require(calls == 1); CheckFileClosed();
    }
    std::printf("production Screenshot: %zu checks passed; no device execution\n", checks.load());
}
