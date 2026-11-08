// Adapter for the official UiTest extension API. One framework connection
// serves hierarchy, screenshots and the session-owned executor's primitives.
#include <cerrno>
#include <csignal>
#include <cstdlib>
#include <cstring>
#include <chrono>
#include <condition_variable>
#include <mutex>
#include <string>
#include <vector>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <netinet/in.h>
#include <unistd.h>
#include <hilog/log.h>
#include "extension_c_api.h"
#ifndef VILOX_NATIVE_SOURCE_SHA256
#error Native source identity must come from the generated manifest
#endif
using namespace OHOS::uitest;
namespace {
constexpr size_t MaxLayout = 8 * 1024 * 1024;
constexpr size_t MaxRequest = 1024 * 1024;
constexpr size_t MaxScreenshot = 16 * 1024 * 1024;
LowLevelFunctions functions{};
std::string preparationId;
std::string layout;
bool captured = false;
int listener = -1;
std::mutex eventMutex;
std::condition_variable eventChanged;
uint64_t eventGeneration = 0;
std::vector<std::string> componentEvents;
bool eventOverflow = false;
bool eventsAvailable = false;
void ReceiveComponentEvent(Text value) {
    std::lock_guard<std::mutex> lock(eventMutex);
    // The official callback is a JSON API message. Preserve its exact bytes for
    // the typed owner to validate; event text never enters diagnostics.
    if (!value.data || value.size == 0 || value.size > MaxRequest) eventOverflow = true;
    else componentEvents.emplace_back(value.data, value.size);
    ++eventGeneration;
    eventChanged.notify_all();
}
bool Decimal(const std::string &text, uint64_t &value) {
    if (text.empty() || text.size() > 20 || (text.size() > 1 && text.front() == '0') ||
        text.find_first_not_of("0123456789") != std::string::npos) return false;
    char *end = nullptr;
    errno = 0;
    value = std::strtoull(text.c_str(), &end, 10);
    return errno != ERANGE && end && !*end;
}
bool ReadEvents(const std::string &path, const std::string &caller, std::string &body);
bool ValidPreparation(const char *value) {
    return value && std::strlen(value) == 40 && std::strncmp(value, "prepare_", 8) == 0 &&
        std::strspn(value + 8, "0123456789abcdef") == 32;
}
void ReceiveLayout(Text value) {
    captured = value.data && value.size > 1 && value.size <= MaxLayout;
    if (captured) layout.assign(value.data, value.size);
}
void Timeout(int) { _exit(70); }
bool Send(int client, const std::string &body, bool ok) {
    const std::string header = std::string("HTTP/1.1 ") + (ok ? "200 OK" : "503 Unavailable") +
        "\r\nContent-Type: application/json\r\nContent-Length: " + std::to_string(body.size()) +
        "\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n";
    for (const auto *part : {&header, &body}) {
        size_t offset = 0;
        while (offset < part->size()) {
            const ssize_t count = send(client, part->data() + offset, part->size() - offset, MSG_NOSIGNAL);
            if (count <= 0) return false;
            offset += static_cast<size_t>(count);
        }
    }
    return true;
}
std::string Identity() {
    return std::string("\"sourceHash\":\"") + VILOX_NATIVE_SOURCE_SHA256 +
        "\",\"preparationId\":\"" + preparationId + "\",\"pid\":" + std::to_string(getpid());
}
bool Reference(const std::string &value, const std::string &kind) {
    const std::string prefix = kind + "#";
    return value.size() > prefix.size() && value.size() < 64 && value.compare(0, prefix.size(), prefix) == 0 &&
        value.find_first_not_of("0123456789", prefix.size()) == std::string::npos;
}
bool ReadEvents(const std::string &path, const std::string &caller, std::string &body) {
    if (!eventsAvailable || !Reference(caller, "UIEventObserver")) return false;
    const auto slash = path.find('/');
    uint64_t previous = 0, maximumMs = 0;
    if (slash == std::string::npos || !Decimal(path.substr(0, slash), previous) ||
        !Decimal(path.substr(slash + 1), maximumMs) || maximumMs > 100) return false;
    std::unique_lock<std::mutex> lock(eventMutex);
    eventChanged.wait_for(lock, std::chrono::milliseconds(maximumMs), [&]() { return eventGeneration != previous; });
    body = "\"eventGeneration\":\"" + std::to_string(eventGeneration) + "\",\"eventOverflow\":" +
        (eventOverflow ? "true" : "false") + ",\"events\":[";
    for (size_t i = 0; i < componentEvents.size(); i++) {
        if (i) body += ',';
        body += componentEvents[i];
    }
    body += ']';
    componentEvents.clear();
    eventOverflow = false;
    return true;
}
bool ArgumentArray(const std::string &value) {
    if (value.size() < 2 || value.front() != '[' || value.back() != ']') return false;
    std::string stack;
    bool quoted = false, escaped = false;
    for (size_t i = 0; i < value.size(); i++) {
        const unsigned char ch = value[i];
        if (quoted) {
            if (ch < 32) return false;
            if (escaped) escaped = false;
            else if (ch == '\\') escaped = true;
            else if (ch == '"') quoted = false;
            continue;
        }
        if (ch == '"') quoted = true;
        else if (ch == '[' || ch == '{') { if (stack.size() >= 128) return false; stack.push_back(ch); }
        else if (ch == ']' || ch == '}') {
            if (stack.empty() || stack.back() != (ch == ']' ? '[' : '{')) return false;
            stack.pop_back();
            if (stack.empty() && i + 1 != value.size()) return false;
        } else if (ch < 32 && ch != '\r' && ch != '\n' && ch != '\t') return false;
    }
    return !quoted && !escaped && stack.empty();
}
bool Allowed(const std::string &api, const std::string &caller) {
    if (api == "Driver.create" || api == "PointerMatrix.create" || api == "BackendObjectsCleaner") return caller.empty();
    if (api == "On.accessibilityId") return caller == "On#seed";
    if (api == "On.inWindow") return Reference(caller, "On");
    if (api == "PointerMatrix.setPoint") return Reference(caller, "PointerMatrix");
    if (api == "UiWindow.getBundleName" || api == "UiWindow.isFocused") return Reference(caller, "UiWindow");
    if (api == "UIEventObserver.once") return Reference(caller, "UIEventObserver");
    const std::string component[] = {"Component.getAccessibilityId", "Component.getText",
        "Component.isFocused", "Component.click"};
    for (const auto &name : component) if (api == name) return Reference(caller, "Component");
    const std::string driver[] = {"Driver.createUIEventObserver", "Driver.findWindow", "Driver.findComponents", "Driver.getDisplaySize",
        "Driver.getDisplayRotation", "Driver.click", "Driver.longClickAt", "Driver.doubleClickAt", "Driver.pressBack", "Driver.pressHome",
        "Driver.triggerKey", "Driver.triggerCombineKeys", "Driver.swipe", "Driver.drag", "Driver.waitForIdle", "Driver.injectMultiPointerAction"};
    for (const auto &name : driver) if (api == name) return Reference(caller, "Driver");
    return false;
}
bool Call(const std::string &api, const std::string &caller, const std::string &args, std::string &reply) {
    // Route and caller are validated independently of JSON. The framework
    // validates the exact API argument schema and backend object references.
    const std::string input = "{\"api\":\"" + api + "\",\"this\":\"" + caller + "\",\"args\":" + args + "}";
    std::vector<uint8_t> output(MaxRequest + 1);
    size_t count = 0;
    bool fatal = false;
    const int result = functions.callThroughMessage(Text{input.c_str(), input.size()},
        ReceiveBuffer{output.data(), output.size(), &count}, &fatal);
    if (count == 0 || count > MaxRequest) return false;
    reply.assign(reinterpret_cast<const char *>(output.data()), count);
    return result == RETCODE_SUCCESS && !fatal;
}
std::string Base64(const std::string &bytes) {
    constexpr char alphabet[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string result;
    result.reserve((bytes.size() + 2) / 3 * 4);
    for (size_t i = 0; i < bytes.size(); i += 3) {
        const size_t left = bytes.size() - i;
        const uint32_t value = static_cast<unsigned char>(bytes[i]) << 16 |
            (left > 1 ? static_cast<unsigned char>(bytes[i + 1]) << 8 : 0) |
            (left > 2 ? static_cast<unsigned char>(bytes[i + 2]) : 0);
        result.push_back(alphabet[value >> 18]); result.push_back(alphabet[value >> 12 & 63]);
        result.push_back(left > 1 ? alphabet[value >> 6 & 63] : '=');
        result.push_back(left > 2 ? alphabet[value & 63] : '=');
    }
    return result;
}
bool ScreenshotFailure(const char *stage, int systemError = 0) {
    // Stages are fixed call-site literals. Never log a reply, path, preparationId or
    // screenshot bytes; the existing HTTP failure remains an empty 503 object.
    OH_LOG_Print(LOG_APP, LOG_ERROR, 0x3100, "ViloxUiTest",
        "Vilox UiTest screenshot stage=%{public}s errno=%{public}d\n", stage, systemError);
    return false;
}
RetCode InitFailure(const char *stage, int systemError = 0) {
    // Only fixed call-site stages and syscall errors enter diagnostics.
    // Arguments, preparationIds and SDK replies must remain outside the log.
    OH_LOG_Print(LOG_APP, LOG_ERROR, 0x3100, "ViloxUiTest",
        "Vilox UiTest lifecycle stage=%{public}s errno=%{public}d\n", stage, systemError);
    return RETCODE_FAIL;
}
// Borrow the anonymous descriptor. Only Screenshot closes it, including
// every failed platform call, file read and image validation path.
bool ReadScreenshot(int fd, const std::string &caller, std::string &bytes) {
    std::string reply;
    if (!Call("Driver.screenCap", caller, "[" + std::to_string(fd) + "]", reply))
        return ScreenshotFailure("platform_call");
    if (reply != "{\"result\":true}") return ScreenshotFailure("api_confirmation");
    const off_t position = lseek(fd, 0, SEEK_SET);
    if (position != 0) return ScreenshotFailure("seek", position < 0 ? errno : 0);
    bytes.clear();
    char chunk[64 * 1024];
    for (;;) {
        const size_t remaining = MaxScreenshot - bytes.size();
        // At the exact limit, read only one byte to distinguish EOF from an
        // oversized image. That byte is never appended to the result.
        const size_t wanted = remaining < sizeof(chunk) ? remaining + 1 : sizeof(chunk);
        const ssize_t count = read(fd, chunk, wanted);
        if (count < 0) return ScreenshotFailure("read", errno);
        if (count == 0) break;
        if (static_cast<size_t>(count) > remaining) return ScreenshotFailure("size_limit");
        bytes.append(chunk, static_cast<size_t>(count));
    }
    if (bytes.size() < 24) return ScreenshotFailure("size_short");
    constexpr unsigned char signature[] = {137, 80, 78, 71, 13, 10, 26, 10};
    if (std::memcmp(bytes.data(), signature, sizeof(signature)) != 0) return ScreenshotFailure("png_signature");
    return true;
}
bool Screenshot(const std::string &caller, std::string &encoded) {
    encoded.clear();
    if (!Reference(caller, "Driver")) return ScreenshotFailure("caller");
    const int fd = memfd_create("vilox-screenshot", MFD_CLOEXEC);
    if (fd < 0) return ScreenshotFailure("create", errno);
    // screenCap writes this descriptor in the same UiTest process. The memory
    // file has no directory entry and is released when its sole fd is closed.
    std::string bytes;
    const bool ok = ReadScreenshot(fd, caller, bytes);
    if (close(fd) != 0) return ScreenshotFailure("close", errno);
    if (!ok) return false;
    encoded = Base64(bytes);
    return true;
}
struct Request { std::string line; std::string caller; std::string body; };
bool ReadRequest(int client, Request &out) {
    std::string request;
    char bytes[4096];
    size_t end = std::string::npos;
    while ((end = request.find("\r\n\r\n")) == std::string::npos) {
        if (request.size() > 8192) return false;
        const ssize_t count = recv(client, bytes, sizeof(bytes), 0);
        if (count <= 0) return false;
        request.append(bytes, static_cast<size_t>(count));
    }
    if (end > 8192) return false;
    const size_t lineEnd = request.find("\r\n");
    out.line = request.substr(0, lineEnd);
    size_t length = 0;
    bool lengthSeen = false, callerSeen = false;
    size_t offset = lineEnd + 2;
    while (offset < end) {
        const size_t next = request.find("\r\n", offset), colon = request.find(':', offset);
        if (next == std::string::npos || colon == std::string::npos || colon >= next) return false;
        std::string name = request.substr(offset, colon - offset);
        for (auto &ch : name) if (ch >= 'A' && ch <= 'Z') ch = static_cast<char>(ch - 'A' + 'a');
        const size_t start = request.find_first_not_of(" \t", colon + 1), last = request.find_last_not_of(" \t", next - 1);
        const std::string value = start < next && last >= start ? request.substr(start, last - start + 1) : "";
        if (name == "transfer-encoding") return false;
        if (name == "content-length") {
            if (lengthSeen || value.empty() || value.size() > 7 || value.find_first_not_of("0123456789") != std::string::npos) return false;
            length = std::strtoul(value.c_str(), nullptr, 10); lengthSeen = true;
        }
        if (name == "x-vilox-object") { if (callerSeen) return false; out.caller = value; callerSeen = true; }
        offset = next + 2;
    }
    if (length > MaxRequest) return false;
    while (request.size() < end + 4 + length) {
        const ssize_t count = recv(client, bytes, sizeof(bytes), 0);
        if (count <= 0) return false;
        request.append(bytes, static_cast<size_t>(count));
    }
    if (request.size() != end + 4 + length) return false;
    out.body = request.substr(end + 4);
    return true;
}
bool Serve(int client) {
    timeval timeout{5, 0};
    if (setsockopt(client, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) != 0 ||
        setsockopt(client, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout)) != 0) return false;
    Request request;
    if (!ReadRequest(client, request)) { Send(client, "{}", false); return false; }
    const std::string route = "/" + preparationId + "/";
    const bool hello = request.line == "GET " + route + "hello HTTP/1.1";
    const bool stop = request.line == "POST " + route + "close HTTP/1.1";
    if ((hello || stop) && request.body.empty()) { Send(client, "{" + Identity() + "}", true); return stop; }
    // A framework call is synchronous and never replayed. If it stalls, this
    // owned process exits; the Engine replaces the interrupted execution session.
    alarm(25);
    bool ok = false;
    std::string body;
    const bool windowLayout = request.line == "GET " + route + "window-layout HTTP/1.1";
    if ((request.line == "GET " + route + "layout HTTP/1.1" || windowLayout) && request.body.empty()) {
        layout.clear(); captured = false;
        // Editor identity inventory excludes neighboring-window occlusion;
        // pointer visibility still comes only from the merged layout route.
        const std::string options = windowLayout ? "{\"mergeWindow\":\"false\"}" : "{}";
        const int result = functions.startCapture(Text{"dumpLayout", 10}, ReceiveLayout, Text{options.data(), options.size()});
        ok = result == RETCODE_SUCCESS && captured;
        if (ok) body = "\"layout\":" + layout;
        layout.clear();
    } else if (request.line == "GET " + route + "screenshot HTTP/1.1" && request.body.empty()) {
        std::string encoded;
        ok = Screenshot(request.caller, encoded);
        if (ok) body = "\"screenshot\":\"" + encoded + "\"";
    } else {
        const std::string eventPrefix = "GET " + route + "events/", eventSuffix = " HTTP/1.1";
        if (request.body.empty() && request.line.compare(0, eventPrefix.size(), eventPrefix) == 0 &&
            request.line.size() > eventPrefix.size() + eventSuffix.size() &&
            request.line.compare(request.line.size() - eventSuffix.size(), eventSuffix.size(), eventSuffix) == 0) {
            ok = ReadEvents(request.line.substr(eventPrefix.size(), request.line.size() - eventPrefix.size() - eventSuffix.size()), request.caller, body);
        }
        const std::string prefix = "POST " + route + "call/", suffix = " HTTP/1.1";
        if (request.line.compare(0, prefix.size(), prefix) == 0 && request.line.size() > prefix.size() + suffix.size() &&
            request.line.compare(request.line.size() - suffix.size(), suffix.size(), suffix) == 0) {
            const std::string api = request.line.substr(prefix.size(), request.line.size() - prefix.size() - suffix.size());
            if (Allowed(api, request.caller) && ArgumentArray(request.body)) {
                std::string reply;
                // A framework exception is returned without a retry. Native
                // admission/settlement semantics stay with the App executor.
                const bool success = Call(api, request.caller, request.body, reply);
                ok = success || !reply.empty();
                if (ok) body = "\"reply\":" + reply;
            }
        }
    }
    alarm(0);
    Send(client, ok ? "{" + Identity() + "," + body + "}" : "{}", ok);
    return false;
}
}
extern "C" RetCode UiTestExtension_OnInit(UiTestPort port, size_t argc, char **argv) {
    if (listener >= 0) return InitFailure("listener_active");
    if (argc != 2) return InitFailure("argc");
    if (!argv) return InitFailure("argv");
    if (!ValidPreparation(argv[0])) return InitFailure("preparationId");
    if (!argv[1] || !*argv[1] || std::strspn(argv[1], "0123456789") != std::strlen(argv[1])) return InitFailure("port");
    char *tail = nullptr;
    errno = 0;
    const long value = std::strtol(argv[1], &tail, 10);
    if (errno == ERANGE || !tail || *tail || value < 1024 || value > 65535) return InitFailure("port");
    LowLevelFunctions candidateFunctions{};
    const auto sizeMarker = reinterpret_cast<decltype(candidateFunctions.callThroughMessage)>(sizeof(candidateFunctions));
    candidateFunctions.callThroughMessage = sizeMarker;
    if (!port.initLowLevelFunctions || port.initLowLevelFunctions(&candidateFunctions) != RETCODE_SUCCESS ||
        !candidateFunctions.startCapture || !candidateFunctions.callThroughMessage || candidateFunctions.callThroughMessage == sizeMarker)
        return InitFailure("sdk");
    signal(SIGALRM, Timeout);
    const int candidate = socket(AF_INET, SOCK_STREAM, 0);
    if (candidate < 0) return InitFailure("socket", errno);
    const int reuse = 1;
    if (setsockopt(candidate, SOL_SOCKET, SO_REUSEADDR, &reuse, sizeof(reuse)) != 0) {
        const int systemError = errno;
        close(candidate);
        return InitFailure("reuseaddr", systemError);
    }
    sockaddr_in address{};
    address.sin_family = AF_INET; address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    address.sin_port = htons(static_cast<uint16_t>(value));
    if (bind(candidate, reinterpret_cast<sockaddr *>(&address), sizeof(address)) != 0) {
        const int systemError = errno;
        close(candidate);
        return InitFailure("bind", systemError);
    }
    if (listen(candidate, 4) != 0) {
        const int systemError = errno;
        close(candidate);
        return InitFailure("listen", systemError);
    }
    preparationId = argv[0];
    functions = candidateFunctions;
    eventsAvailable = functions.setCallbackMessageHandler &&
        functions.setCallbackMessageHandler(ReceiveComponentEvent) == RETCODE_SUCCESS;
    listener = candidate;
    return RETCODE_SUCCESS;
}
extern "C" RetCode UiTestExtension_OnRun() {
    if (listener < 0) return RETCODE_FAIL;
    bool stop = false;
    while (!stop) {
        const int client = accept(listener, nullptr, nullptr);
        if (client < 0) { close(listener); listener = -1; return RETCODE_FAIL; }
        stop = Serve(client); close(client);
    }
    close(listener); listener = -1;
    return RETCODE_SUCCESS;
}
