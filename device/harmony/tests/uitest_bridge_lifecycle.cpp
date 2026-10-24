#include <cassert>
#include <atomic>
#include <cerrno>
#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <string>
#include <thread>
#include <vector>
#include <fcntl.h>
#include <sys/socket.h>
#include <sys/wait.h>
#include <netinet/in.h>
#include <unistd.h>
#ifndef MSG_NOSIGNAL
#define MSG_NOSIGNAL 0
#endif
namespace {
int LifecycleSocket(int domain, int type, int protocol);
int LifecycleSetSockOpt(int fd, int level, int option, const void *value, socklen_t length);
int LifecycleBind(int fd, const sockaddr *address, socklen_t length);
int LifecycleListen(int fd, int backlog);
int LifecycleClose(int fd);
}
// Failure injection is confined to this translation unit. Successful cases use
// actual loopback TCP and the production OnInit/OnRun/Serve implementations.
#define socket LifecycleSocket
#define setsockopt LifecycleSetSockOpt
#define bind LifecycleBind
#define listen LifecycleListen
#define close LifecycleClose
#include "../uitest/uitest_bridge.cpp"
#undef socket
#undef setsockopt
#undef bind
#undef listen
#undef close
namespace {
enum class Failure { None, Socket, Reuse, Bind, Listen };
enum class SDK { Success, Fail, MissingCapture, MissingCall, UnchangedCall };
Failure failure = Failure::None;
SDK sdk = SDK::Success;
int socketCalls = 0, sdkCalls = 0, platformCalls = 0, candidateFD = -1, candidateCloses = 0;
int logResult = 0;
std::vector<std::string> events;
struct Diagnostic { std::string stage; int systemError; };
std::vector<Diagnostic> diagnostics;
std::atomic<size_t> checks{0};
void Check(bool condition, int line) {
    ++checks;
    if (!condition) { std::fprintf(stderr, "Lifecycle assertion failed at line %d\n", line); std::abort(); }
}
#define Require(...) Check((__VA_ARGS__), __LINE__)

int LifecycleSocket(int domain, int type, int protocol) {
    Require(domain == AF_INET && type == SOCK_STREAM && protocol == 0);
    ++socketCalls; events.push_back("socket");
    if (failure == Failure::Socket) { errno = EMFILE; return -1; }
    candidateFD = ::socket(domain, type, protocol);
    Require(candidateFD >= 0);
    return candidateFD;
}
int LifecycleSetSockOpt(int fd, int level, int option, const void *value, socklen_t length) {
    if (option == SO_REUSEADDR) {
        Require(fd == candidateFD && level == SOL_SOCKET && length == sizeof(int));
        Require(value && *static_cast<const int *>(value) == 1);
        Require(events == std::vector<std::string>{"socket"});
        events.push_back("reuseaddr");
        if (failure == Failure::Reuse) { errno = EACCES; return -1; }
    } else {
        Require(level == SOL_SOCKET && (option == SO_RCVTIMEO || option == SO_SNDTIMEO));
    }
    return ::setsockopt(fd, level, option, value, length);
}
int LifecycleBind(int fd, const sockaddr *address, socklen_t length) {
    Require(fd == candidateFD && length == sizeof(sockaddr_in));
    const auto *target = reinterpret_cast<const sockaddr_in *>(address);
    Require(target->sin_family == AF_INET && target->sin_addr.s_addr == htonl(INADDR_LOOPBACK));
    Require(ntohs(target->sin_port) >= 1024);
    Require(events == (std::vector<std::string>{"socket", "reuseaddr"}));
    events.push_back("bind");
    if (failure == Failure::Bind) { errno = EADDRINUSE; return -1; }
    return ::bind(fd, address, length);
}
int LifecycleListen(int fd, int backlog) {
    Require(fd == candidateFD && backlog == 4);
    Require(events == (std::vector<std::string>{"socket", "reuseaddr", "bind"}));
    events.push_back("listen");
    if (failure == Failure::Listen) { errno = EOPNOTSUPP; return -1; }
    return ::listen(fd, backlog);
}
int LifecycleClose(int fd) {
    if (fd == candidateFD) ++candidateCloses;
    const int result = ::close(fd);
    // Successful cleanup must not overwrite the original failing syscall's
    // diagnostic errno, and a closed fd must never be closed a second time.
    Require(result == 0);
    errno = ENOTTY;
    return result;
}
RetCode CallFixture(Text, ReceiveBuffer, bool *) {
    ++platformCalls;
    assert(false && "lifecycle hello/close must never dispatch a platform API");
    return RETCODE_FAIL;
}
RetCode CaptureFixture(Text, DataCallback, Text) {
    ++platformCalls;
    assert(false && "lifecycle hello/close must never capture a layout");
    return RETCODE_FAIL;
}
RetCode InitFixture(LowLevelFunctions *out) {
    ++sdkCalls;
    Require(out && reinterpret_cast<size_t>(out->callThroughMessage) == sizeof(LowLevelFunctions));
    // A new initialization must not inherit a function from the last owner.
    Require(!out->startCapture && !out->atomicTouch && !out->stopCapture);
    if (sdk == SDK::Fail) { errno = EACCES; return RETCODE_FAIL; }
    if (sdk != SDK::UnchangedCall) out->callThroughMessage = sdk == SDK::MissingCall ? nullptr : CallFixture;
    if (sdk != SDK::MissingCapture) out->startCapture = CaptureFixture;
    return RETCODE_SUCCESS;
}
UiTestPort Port() { UiTestPort port{}; port.initLowLevelFunctions = InitFixture; return port; }
void Reset() {
    Require(listener == -1);
    failure = Failure::None; sdk = SDK::Success;
    socketCalls = sdkCalls = platformCalls = candidateCloses = 0;
    candidateFD = -1; logResult = 0; events.clear(); diagnostics.clear();
}
void ExpectDiagnostic(const std::string &stage, int systemError = 0) {
    Require(diagnostics.size() == 1 && diagnostics[0].stage == stage && diagnostics[0].systemError == systemError);
}
int FreePort() {
    const int fd = ::socket(AF_INET, SOCK_STREAM, 0); Require(fd >= 0);
    sockaddr_in address{}; address.sin_family = AF_INET; address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    Require(::bind(fd, reinterpret_cast<sockaddr *>(&address), sizeof(address)) == 0);
    socklen_t size = sizeof(address);
    Require(::getsockname(fd, reinterpret_cast<sockaddr *>(&address), &size) == 0 && size == sizeof(address));
    const int port = ntohs(address.sin_port); Require(port >= 1024);
    Require(::close(fd) == 0);
    return port;
}
RetCode Initialize(UiTestPort port, std::string &controller, std::string &number) {
    char *arguments[]{controller.data(), number.data()};
    return UiTestExtension_OnInit(port, 2, arguments);
}
std::string Exchange(int port, const std::string &controller, const std::string &method) {
    const int client = ::socket(AF_INET, SOCK_STREAM, 0); Require(client >= 0);
    timeval timeout{3, 0};
    Require(::setsockopt(client, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) == 0);
    Require(::setsockopt(client, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout)) == 0);
    sockaddr_in address{}; address.sin_family = AF_INET; address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    address.sin_port = htons(static_cast<uint16_t>(port));
    Require(::connect(client, reinterpret_cast<sockaddr *>(&address), sizeof(address)) == 0);
    const std::string request = method + " /" + controller + (method == "GET" ? "/hello" : "/close") +
        " HTTP/1.1\r\nContent-Length: 0\r\n\r\n";
    size_t offset = 0;
    while (offset < request.size()) {
        const ssize_t count = ::send(client, request.data() + offset, request.size() - offset, MSG_NOSIGNAL);
        Require(count > 0); offset += static_cast<size_t>(count);
    }
    // Do not half-close the client first: the production server closes each
    // response, exercising its real TCP TIME_WAIT reuse on immediate re-open.
    std::string response; char bytes[1024]; ssize_t count;
    while ((count = ::recv(client, bytes, sizeof(bytes), 0)) > 0) response.append(bytes, static_cast<size_t>(count));
    Require(count == 0 && ::close(client) == 0);
    return response;
}
void ExpectResponse(const std::string &response, const std::string &controller, bool ok) {
    const std::string expected = ok ? "{\"sourceHash\":\"" + std::string(64, 'a') +
        "\",\"preparationId\":\"" + controller + "\",\"pid\":" + std::to_string(getpid()) + "}" : "{}";
    Require(response.find(ok ? "HTTP/1.1 200 OK\r\n" : "HTTP/1.1 503 Unavailable\r\n") == 0);
    const size_t split = response.find("\r\n\r\n"); Require(split != std::string::npos);
    Require(response.substr(split + 4) == expected);
    Require(response.find("Content-Length: " + std::to_string(expected.size()) + "\r\n") != std::string::npos);
}
void ArgumentsAndSDK() {
    std::string controller = std::string("prepare_") + std::string(32, 'b'), number = std::to_string(FreePort());
    const auto unchanged = functions;
    const std::string oldBinding = preparationId;
    for (const std::string stage : {"argc", "argv", "preparationId", "port"}) {
        Reset(); char *arguments[]{controller.data(), number.data()};
        RetCode result;
        if (stage == "argc") result = UiTestExtension_OnInit(Port(), 0, nullptr);
        else if (stage == "argv") result = UiTestExtension_OnInit(Port(), 2, nullptr);
        else if (stage == "preparationId") { arguments[0] = nullptr; result = UiTestExtension_OnInit(Port(), 2, arguments); }
        else { arguments[1] = nullptr; result = UiTestExtension_OnInit(Port(), 2, arguments); }
        Require(result == RETCODE_FAIL && listener == -1 && sdkCalls == 0 && socketCalls == 0);
        ExpectDiagnostic(stage);
    }
    for (std::string invalid : {"", "1023", "65536", "-1", "24x", "999999999999999999999999999999999999"}) {
        Reset(); Require(Initialize(Port(), controller, invalid) == RETCODE_FAIL);
        Require(listener == -1 && socketCalls == 0 && sdkCalls == 0); ExpectDiagnostic("port");
    }
    for (std::string invalid : std::vector<std::string>{"PRIVATE_ARGUMENT_MUST_NOT_LOG", std::string(32, 'B'), std::string(31, 'b')}) {
        Reset(); Require(Initialize(Port(), invalid, number) == RETCODE_FAIL);
        Require(listener == -1 && socketCalls == 0 && sdkCalls == 0); ExpectDiagnostic("preparationId");
    }
    Reset(); Require(Initialize(UiTestPort{}, controller, number) == RETCODE_FAIL);
    Require(socketCalls == 0 && sdkCalls == 0 && listener == -1); ExpectDiagnostic("sdk");
    for (const auto value : {SDK::Fail, SDK::MissingCapture, SDK::MissingCall, SDK::UnchangedCall}) {
        Reset(); sdk = value;
        Require(Initialize(Port(), controller, number) == RETCODE_FAIL);
        Require(listener == -1 && sdkCalls == 1 && socketCalls == 0); ExpectDiagnostic("sdk");
        Require(functions.callThroughMessage == unchanged.callThroughMessage && functions.startCapture == unchanged.startCapture && preparationId == oldBinding);
    }
}
void SocketFailures() {
    std::string controller = std::string("prepare_") + std::string(32, 'c'), number = std::to_string(FreePort());
    const auto unchanged = functions;
    const std::string oldBinding = preparationId;
    for (const auto value : {Failure::Socket, Failure::Reuse, Failure::Bind, Failure::Listen}) {
        Reset(); failure = value;
        Require(Initialize(Port(), controller, number) == RETCODE_FAIL);
        Require(listener == -1 && socketCalls == 1 && sdkCalls == 1);
        Require(functions.callThroughMessage == unchanged.callThroughMessage && functions.startCapture == unchanged.startCapture && preparationId == oldBinding);
        if (value == Failure::Socket) { ExpectDiagnostic("socket", EMFILE); Require(candidateCloses == 0); }
        else {
            Require(candidateCloses == 1 && ::fcntl(candidateFD, F_GETFD) == -1 && errno == EBADF);
            if (value == Failure::Reuse) ExpectDiagnostic("reuseaddr", EACCES);
            if (value == Failure::Bind) ExpectDiagnostic("bind", EADDRINUSE);
            if (value == Failure::Listen) ExpectDiagnostic("listen", EOPNOTSUPP);
        }
        Require(platformCalls == 0);
    }
    Reset(); failure = Failure::Socket; logResult = -1;
    Require(Initialize(Port(), controller, number) == RETCODE_FAIL && socketCalls == 1 && listener == -1);
    ExpectDiagnostic("socket", EMFILE);
}
void OccupiedPort(const char *executable, int port, int oldListener) {
    const pid_t child = ::fork(); Require(child >= 0);
    if (child == 0) {
        if (::close(oldListener) != 0) _exit(91);
        const std::string number = std::to_string(port);
        ::execl(executable, executable, "occupied", number.c_str(), nullptr);
        _exit(92);
    }
    int status = 0; Require(::waitpid(child, &status, 0) == child);
    Require(WIFEXITED(status) && WEXITSTATUS(status) == 0);
}
void TCPReopen(const char *executable) {
    const int portNumber = FreePort();
    std::string number = std::to_string(portNumber), controller = std::string("prepare_") + std::string(32, 'd'), nextController = std::string("prepare_") + std::string(32, 'e');
    Reset(); Require(Initialize(Port(), controller, number) == RETCODE_SUCCESS);
    Require(listener == candidateFD && diagnostics.empty());
    int reuse = 0; socklen_t length = sizeof(reuse);
    Require(::getsockopt(listener, SOL_SOCKET, SO_REUSEADDR, &reuse, &length) == 0 && reuse != 0);
    const int original = listener; const auto originalFunctions = functions;
    Require(Initialize(Port(), nextController, number) == RETCODE_FAIL);
    ExpectDiagnostic("listener_active");
    Require(listener == original && preparationId == controller && functions.callThroughMessage == originalFunctions.callThroughMessage && functions.startCapture == originalFunctions.startCapture);
    Require(socketCalls == 1 && sdkCalls == 1 && candidateCloses == 0);
    OccupiedPort(executable, portNumber, original);
    diagnostics.clear();
    RetCode result = RETCODE_FAIL;
    std::thread server([&]() { result = UiTestExtension_OnRun(); });
    ExpectResponse(Exchange(portNumber, controller, "GET"), controller, true);
    ExpectResponse(Exchange(portNumber, nextController, "GET"), nextController, false);
    ExpectResponse(Exchange(portNumber, controller, "POST"), controller, true);
    server.join();
    Require(result == RETCODE_SUCCESS && listener == -1 && candidateCloses == 1 && diagnostics.empty() && platformCalls == 0);
    Require(::fcntl(original, F_GETFD) == -1 && errno == EBADF);
    // The requested port stays fixed and the replacement has a new preparationId.
    // There is no fallback port, extra framework owner, or raw HDC call.
    Reset(); Require(Initialize(Port(), nextController, number) == RETCODE_SUCCESS);
    Require(preparationId == nextController && diagnostics.empty());
    std::thread replacement([&]() { result = UiTestExtension_OnRun(); });
    ExpectResponse(Exchange(portNumber, controller, "GET"), controller, false);
    ExpectResponse(Exchange(portNumber, nextController, "GET"), nextController, true);
    ExpectResponse(Exchange(portNumber, nextController, "POST"), nextController, true);
    replacement.join();
    Require(result == RETCODE_SUCCESS && listener == -1 && candidateCloses == 1 && diagnostics.empty() && platformCalls == 0);
}
}
extern "C" int OH_LOG_Print(LogType type, LogLevel level, unsigned int domain, const char *tag, const char *format, ...) {
    Require(type == LOG_APP && level == LOG_ERROR && domain == 0x3100 && tag && std::strcmp(tag, "ViloxUiTest") == 0);
    Require(format && std::strcmp(format, "Vilox UiTest lifecycle stage=%{public}s errno=%{public}d\n") == 0);
    va_list arguments; va_start(arguments, format);
    const char *stage = va_arg(arguments, const char *); const int systemError = va_arg(arguments, int);
    va_end(arguments);
    Require(stage);
    const std::vector<std::string> allowed{"listener_active", "argc", "argv", "preparationId", "port", "sdk", "socket", "reuseaddr", "bind", "listen"};
    bool fixed = false; for (const auto &name : allowed) fixed = fixed || name == stage;
    Require(fixed && systemError >= 0);
    diagnostics.push_back({stage, systemError});
    return logResult;
}
extern "C" int memfd_create(const char *, unsigned) noexcept {
    assert(false && "lifecycle checks must not request a screenshot descriptor");
    errno = ENOSYS; return -1;
}
int main(int argc, char **argv) {
    signal(SIGPIPE, SIG_IGN);
    if (argc == 3 && std::string(argv[1]) == "occupied") {
        Reset(); std::string controller = std::string("prepare_") + std::string(32, 'f'), number = argv[2];
        Require(Initialize(Port(), controller, number) == RETCODE_FAIL);
        ExpectDiagnostic("bind", EADDRINUSE);
        Require(listener == -1 && candidateCloses == 1 && ::fcntl(candidateFD, F_GETFD) == -1 && errno == EBADF);
        return 0;
    }
    Require(argc == 1);
    TCPReopen(argv[0]); ArgumentsAndSDK(); SocketFailures();
    std::printf("production OnInit/OnRun: %zu checks passed; real loopback TCP reopen, no device execution\n", checks.load());
}
