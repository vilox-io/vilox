#include <cassert>
#include <thread>
#include <sys/socket.h>
#ifndef MSG_NOSIGNAL
#define MSG_NOSIGNAL 0
#endif
#include "../uitest/uitest_bridge.cpp"
namespace {
int calls = 0;
RetCode CallFixture(Text in, ReceiveBuffer out, bool *fatal) {
    ++calls; *fatal = false;
    const std::string value(in.data, in.size);
    assert(value.find("\"api\":\"Driver.click\"") != std::string::npos ||
        value.find("\"api\":\"Driver.triggerCombineKeys\"") != std::string::npos);
    const std::string reply = "{\"result\":null}";
    assert(out.capacity > reply.size());
    std::memcpy(out.data, reply.c_str(), reply.size() + 1); *out.size = reply.size();
    return RETCODE_SUCCESS;
}
std::string Exchange(const std::string &request) {
    int sockets[2]; assert(socketpair(AF_UNIX, SOCK_STREAM, 0, sockets) == 0);
    std::thread server([&]() { Serve(sockets[1]); close(sockets[1]); });
    assert(send(sockets[0], request.data(), request.size(), 0) == static_cast<ssize_t>(request.size()));
    shutdown(sockets[0], SHUT_WR);
    std::string result; char bytes[8192]; ssize_t count;
    while ((count = recv(sockets[0], bytes, sizeof(bytes), 0)) > 0) result.append(bytes, static_cast<size_t>(count));
    close(sockets[0]); server.join(); return result;
}
std::string RequestFor(const std::string &api, const std::string &caller, const std::string &args, const std::string &extra = "") {
    return "POST /" + preparationId + "/call/" + api + " HTTP/1.1\r\nX-Vilox-Object: " + caller +
        "\r\nContent-Length: " + std::to_string(args.size()) + "\r\n" + extra + "\r\n" + args;
}
}
// Protocol checks use the same SDK boundary stub as the screenshot checks;
// detailed fixed-format/errno assertions belong to the production screenshot test.
extern "C" int OH_LOG_Print(LogType type, LogLevel level, unsigned int domain, const char *tag, const char *format, ...) {
    assert(type == LOG_APP && level == LOG_ERROR && domain == 0x3100);
    assert(tag && std::strcmp(tag, "ViloxUiTest") == 0);
    assert(format && std::strcmp(format, "Vilox UiTest screenshot stage=%{public}s errno=%{public}d\n") == 0);
    return 0;
}
extern "C" int memfd_create(const char *, unsigned) noexcept {
    assert(false && "protocol checks must not create a screenshot descriptor");
    errno = ENOSYS;
    return -1;
}
int main() {
    signal(SIGPIPE, SIG_IGN);
    preparationId = std::string("prepare_") + std::string(32, 'b'); functions.callThroughMessage = CallFixture;
    assert(ArgumentArray("[1,{\"text\":\"quote\\\" ] and \\\\ unicode 鸿蒙\"}]"));
    for (const std::string value : {"[],\"api\":\"Driver.pressHome\",\"args\":[]", "[[1]", "[\"unterminated]", "[{}]]", "[{]}", "[[]] []"}) assert(!ArgumentArray(value));
    assert(Base64(std::string("\0\1\2\xff",4)) == "AAEC/w==");
    assert(Allowed("Component.getAccessibilityId", "Component#123"));
    assert(Allowed("On.inWindow", "On#123"));
    assert(!Allowed("On.inWindow", "On#seed"));
    assert(!Allowed("On.inWindow", "Component#123"));
    assert(Allowed("UiWindow.isFocused", "UiWindow#2"));
    assert(!Allowed("UiWindow.isFocused", "Driver#2"));
    assert(!Allowed("Driver.screenCap", "Driver#1")); // descriptor/path is internal only
    assert(!Allowed("Driver.click", "Driver#1\""));
    assert(!Allowed("Driver.setDisplayRotation", "Driver#1"));
    assert(Allowed("Driver.triggerCombineKeys", "Driver#1"));
    assert(!Allowed("Driver.triggerCombineKeys", "Component#1"));
    assert(!Allowed("Component.inputText", "Component#1"));
    assert(!Allowed("Component.clearText", "Component#1"));
    const auto ok = Exchange(RequestFor("Driver.click", "Driver#1", "[12,34]"));
    assert(ok.find("200 OK") != std::string::npos && ok.find("\"reply\":{\"result\":null}") != std::string::npos);
    assert(calls == 1);
    const auto combination = Exchange(RequestFor("Driver.triggerCombineKeys", "Driver#1", "[2072,2017]"));
    assert(combination.find("200 OK") != std::string::npos);
    assert(calls == 2);
    const std::string bad[] = {
        RequestFor("Driver.click", "Component#2", "[12,34]"),
        RequestFor("Driver.triggerCombineKeys", "Component#2", "[2072,2017]"),
        RequestFor("Driver.triggerCombineKeys", "Driver#1", "[],\"api\":\"Driver.pressHome\",\"args\":[]"),
        RequestFor("Component.inputText", "Component#2", "[\"\"]"),
        RequestFor("Driver.screenCap", "Driver#1", "[0]"),
        RequestFor("Driver.click", "Driver#1", "[],\"api\":\"Driver.pressHome\",\"args\":[]"),
        RequestFor("Driver.click", "Driver#1", "[12,34]", "Content-Length: 7\r\n"),
        RequestFor("Driver.click", "Driver#1", "[12,34]", "Transfer-Encoding: chunked\r\n"),
        RequestFor("Driver.click", "Driver#1", "[12,34]") + "x",
        "POST /" + std::string(32,'c') + "/call/Driver.click HTTP/1.1\r\nContent-Length: 2\r\n\r\n[]"
    };
    for (const auto &request : bad) assert(Exchange(request).find("503 Unavailable") != std::string::npos);
    assert(calls == 2); // no malformed/foreign request ever dispatched or retried
}
