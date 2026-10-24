#include <cassert>
#include <condition_variable>
#include <mutex>
#include <thread>
#include <sys/socket.h>
#include "../uitest/uitest_bridge.cpp"

namespace {
std::mutex gate;
std::condition_variable changed;
bool firstEntered = false;
bool releaseFirst = false;
bool firstFinished = false;
int calls = 0;
RetCode FrameworkCall(Text in, ReceiveBuffer out, bool *fatal) {
    const std::string request(in.data, in.size);
    std::string reply;
    {
        std::unique_lock<std::mutex> lock(gate);
        ++calls;
        if (request.find("\"api\":\"Driver.create\"") != std::string::npos) {
            assert(calls == 1);
            firstEntered = true; changed.notify_all();
            changed.wait(lock, [] { return releaseFirst; });
            firstFinished = true;
            reply = "{\"result\":\"Driver#1\"}";
        } else {
            assert(request.find("\"api\":\"BackendObjectsCleaner\"") != std::string::npos);
            assert(request.find("\"args\":[]") != std::string::npos);
            assert(calls == 2 && firstFinished);
            reply = "{\"result\":null}";
        }
    }
    *fatal = false;
    assert(out.capacity > reply.size());
    std::memcpy(out.data, reply.c_str(), reply.size() + 1); *out.size = reply.size();
    return RETCODE_SUCCESS;
}
int Connect(const sockaddr_in &address) {
    const int client = socket(AF_INET, SOCK_STREAM, 0); assert(client >= 0);
    assert(connect(client, reinterpret_cast<const sockaddr *>(&address), sizeof(address)) == 0);
    return client;
}
void Write(int client, const std::string &request) {
    assert(send(client, request.data(), request.size(), 0) == static_cast<ssize_t>(request.size()));
}
std::string Read(int client) {
    std::string result; char bytes[8192]; ssize_t count;
    while ((count = recv(client, bytes, sizeof(bytes), 0)) > 0) result.append(bytes, static_cast<size_t>(count));
    assert(count == 0); close(client); return result;
}
std::string Request(const std::string &api) {
    return "POST /" + preparationId + "/call/" + api + " HTTP/1.1\r\nX-Vilox-Object: \r\nContent-Length: 2\r\n\r\n[]";
}
}
extern "C" int OH_LOG_Print(LogType, LogLevel, unsigned int, const char *, const char *, ...) {
    assert(false && "drain proof must not invoke screenshot logging"); return 0;
}
extern "C" int memfd_create(const char *, unsigned) noexcept {
    assert(false && "drain proof must not create screenshot descriptors"); errno = ENOSYS; return -1;
}

int main() {
    signal(SIGPIPE, SIG_IGN);
    preparationId = std::string("prepare_") + std::string(32, 'b'); functions.callThroughMessage = FrameworkCall;
    listener = socket(AF_INET, SOCK_STREAM, 0); assert(listener >= 0);
    sockaddr_in address{}; address.sin_family = AF_INET; address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    assert(bind(listener, reinterpret_cast<sockaddr *>(&address), sizeof(address)) == 0);
    socklen_t length = sizeof(address); assert(getsockname(listener, reinterpret_cast<sockaddr *>(&address), &length) == 0);
    assert(listen(listener, 4) == 0);
    std::thread server([] { assert(UiTestExtension_OnRun() == RETCODE_SUCCESS); });
    const int original = Connect(address); Write(original, Request("Driver.create"));
    {
        std::unique_lock<std::mutex> lock(gate);
        assert(changed.wait_for(lock, std::chrono::seconds(2), [] { return firstEntered; }));
    }
    // The outer SDK may already have lost this response. Closing its socket
    // must not interrupt the synchronous native call or let a second Serve run.
    shutdown(original, SHUT_RDWR); close(original);
    const int cleaner = Connect(address); Write(cleaner, Request("BackendObjectsCleaner"));
    {
        std::lock_guard<std::mutex> lock(gate);
        assert(calls == 1 && !firstFinished);
        releaseFirst = true; changed.notify_all();
    }
    const std::string drained = Read(cleaner);
    assert(drained.find("200 OK") != std::string::npos);
    assert(drained.find("\"reply\":{\"result\":null}") != std::string::npos);
    { std::lock_guard<std::mutex> lock(gate); assert(calls == 2 && firstFinished); }
    const int stop = Connect(address);
    Write(stop, "POST /" + preparationId + "/close HTTP/1.1\r\nContent-Length: 0\r\n\r\n");
    assert(Read(stop).find("200 OK") != std::string::npos);
    server.join(); assert(listener == -1);
}
