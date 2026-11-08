#include <napi/native_api.h>
#include <network/netmanager/net_connection.h>
#include <arpa/inet.h>
#include <sys/socket.h>
#include <poll.h>
#include <fcntl.h>
#include <unistd.h>
#include <array>
#include <atomic>
#include <cerrno>
#include <chrono>
#include <condition_variable>
#include <cstring>
#include <map>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#ifndef VILOX_NATIVE_SOURCE_SHA256
#error "Generated native source identity is required"
#endif
extern "C" __attribute__((used, visibility("default"))) const char vilox_capture_source_sha256[] = VILOX_NATIVE_SOURCE_SHA256;

namespace {
constexpr size_t MTU = 1500;
constexpr size_t MAX_HELLO = 16384;
struct Options {
    std::string id, host, handshake;
    int port = 0, networkId = 0;
};
struct Snapshot {
    std::string id, ack, error;
    bool acknowledged = false, active = false, tunClosed = false, carrierClosed = true, retired = false;
    uint64_t fromTun = 0, toTun = 0;
};
bool ValidPacket(const uint8_t *raw, size_t size)
{
    if (size < 20 || size > MTU) return false;
    if ((raw[0] >> 4) == 4) {
        const size_t header = (raw[0] & 15) * 4;
        return header >= 20 && header <= size && ((size_t(raw[2]) << 8) | raw[3]) == size;
    }
    return (raw[0] >> 4) == 6 && size >= 40 && (((size_t(raw[4]) << 8) | raw[5]) + 40) == size;
}
bool Nonblocking(int fd) { const int f = fcntl(fd, F_GETFL); return f >= 0 && fcntl(fd, F_SETFL, f | O_NONBLOCK) == 0; }
void CloseFD(int &fd, std::string &error)
{
    if (fd < 0) return;
    const int owned = fd;
    fd = -1;
    // A failed close is not retried: the integer may already have been reused.
    if (close(owned) != 0 && error.empty()) error = "HARMONY_CAPTURE_FD_CLOSE_UNCONFIRMED";
}
class Bridge {
public:
    Options options;
    explicit Bridge(int tun, Options value) : options(std::move(value)), tun_(tun) { snapshot_.id = options.id; }
    ~Bridge() { Cancel(); Join(-1); }
    void Abandon()
    {
        std::lock_guard<std::mutex> lock(mutex_);
        snapshot_.error = "HARMONY_CAPTURE_BRIDGE_THREAD_NOT_STARTED";
        std::string closeError; CloseFD(tun_, closeError);
        snapshot_.tunClosed = closeError.empty(); closeConfirmed_ = closeError.empty();
        if (!closeError.empty()) snapshot_.error = closeError;
        // No worker owns the duplicated TUN descriptor after admission failed.
        // Publish that terminal closure so the registry can release this exact
        // bridge instead of retaining an unreleasable failed entry forever.
        snapshot_.retired = snapshot_.tunClosed && snapshot_.carrierClosed && closeConfirmed_;
        exited_ = true; changed_.notify_all();
    }
    void Start()
    {
        std::lock_guard<std::mutex> lock(joinMutex_);
        try { worker_ = std::thread([this] { Run(); }); }
        catch (...) { Abandon(); }
    }
    Snapshot Ready()
    {
        std::unique_lock<std::mutex> lock(mutex_);
        changed_.wait(lock, [this] { return snapshot_.acknowledged || exited_; });
        lock.unlock();
        if (exited_) Join(-1);
        return Read();
    }
    Snapshot Read()
    {
        std::lock_guard<std::mutex> lock(mutex_);
        return snapshot_;
    }
    bool Activate()
    {
        std::lock_guard<std::mutex> lock(mutex_);
        if (!snapshot_.acknowledged || stopping_ || exited_ || accepted_) return false;
        accepted_ = true;
        snapshot_.active = true;
        changed_.notify_all();
        return true;
    }
    void Cancel()
    {
        std::lock_guard<std::mutex> lock(mutex_);
        stopping_ = true;
        if (cancel_[1] >= 0) { const uint8_t signal = 1; (void)write(cancel_[1], &signal, 1); }
        changed_.notify_all();
    }
    Snapshot Join(int64_t timeout)
    {
        const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout > 0 ? timeout : 0);
        std::unique_lock<std::mutex> lock(mutex_);
        if (timeout < 0) changed_.wait(lock, [this] { return exited_.load(); });
        else if (!exited_) changed_.wait_until(lock, deadline, [this] { return exited_.load(); });
        if (!exited_) return snapshot_;
        lock.unlock();
        std::lock_guard<std::mutex> joinLock(joinMutex_);
        if (worker_.joinable()) worker_.join();
        lock.lock();
        std::string closeError;
        CloseFD(cancel_[0], closeError);
        CloseFD(cancel_[1], closeError);
        if (!closeError.empty() && snapshot_.error.empty()) snapshot_.error = closeError;
        closeConfirmed_ = closeConfirmed_ && closeError.empty();
        snapshot_.retired = cancel_[0] < 0 && cancel_[1] < 0 && closeConfirmed_;
        return snapshot_;
    }
private:
    int tun_ = -1, carrier_ = -1;
    int cancel_[2] = {-1, -1};
    std::mutex mutex_, joinMutex_;
    std::condition_variable changed_;
    std::thread worker_;
    Snapshot snapshot_;
    std::atomic<bool> stopping_ {false};
    std::atomic<bool> exited_ {false};
    bool accepted_ = false, closeConfirmed_ = true;
    void Fail(const char *code) { std::lock_guard<std::mutex> lock(mutex_); if (snapshot_.error.empty()) snapshot_.error = code; }
    bool Poll(int fd, short events)
    {
        pollfd fds[2] {{cancel_[0], POLLIN, 0}, {fd, events, 0}};
        while (!stopping_) {
            const int n = poll(fds, 2, -1);
            if (n < 0 && errno == EINTR) continue;
            if (n < 0) { Fail("HARMONY_CAPTURE_POLL_FAILED"); return false; }
            if (fds[0].revents) return false;
            if (fds[1].revents & events) return true;
            if (fds[1].revents & (POLLERR | POLLHUP | POLLNVAL)) { Fail("HARMONY_CAPTURE_CARRIER_CLOSED"); return false; }
        }
        return false;
    }
    bool Transfer(uint8_t *bytes, size_t length, bool sendBytes)
    {
        size_t position = 0;
        while (position < length && !stopping_) {
            if (!Poll(carrier_, sendBytes ? POLLOUT : POLLIN)) return false;
            const ssize_t n = sendBytes ? send(carrier_, bytes + position, length - position, MSG_NOSIGNAL) :
                recv(carrier_, bytes + position, length - position, 0);
            if (n < 0 && (errno == EAGAIN || errno == EINTR)) continue;
            if (n <= 0) { Fail("HARMONY_CAPTURE_HANDSHAKE_IO_FAILED"); return false; }
            position += static_cast<size_t>(n);
        }
        return position == length;
    }
    bool Connect()
    {
        sockaddr_storage address {};
        socklen_t length = 0;
        auto *v4 = reinterpret_cast<sockaddr_in *>(&address);
        auto *v6 = reinterpret_cast<sockaddr_in6 *>(&address);
        if (inet_pton(AF_INET, options.host.c_str(), &v4->sin_addr) == 1) {
            v4->sin_family = AF_INET; v4->sin_port = htons(options.port); length = sizeof(*v4);
        } else if (inet_pton(AF_INET6, options.host.c_str(), &v6->sin6_addr) == 1) {
            v6->sin6_family = AF_INET6; v6->sin6_port = htons(options.port); length = sizeof(*v6);
        } else { Fail("HARMONY_CAPTURE_LITERAL_CARRIER_REQUIRED"); return false; }
        carrier_ = socket(address.ss_family, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
        if (carrier_ < 0) { Fail("HARMONY_CAPTURE_SOCKET_FAILED"); return false; }
        { std::lock_guard<std::mutex> lock(mutex_); snapshot_.carrierClosed = false; }
        NetConn_NetHandle network {options.networkId};
        if (OH_NetConn_BindSocket(carrier_, &network) != 0) { Fail("HARMONY_CAPTURE_NETWORK_BIND_FAILED"); return false; }
        if (connect(carrier_, reinterpret_cast<sockaddr *>(&address), length) != 0) {
            if (errno != EINPROGRESS || !Poll(carrier_, POLLOUT)) { Fail("HARMONY_CAPTURE_CONNECT_FAILED"); return false; }
            int result = 0; socklen_t size = sizeof(result);
            if (getsockopt(carrier_, SOL_SOCKET, SO_ERROR, &result, &size) != 0 || result != 0) {
                Fail("HARMONY_CAPTURE_CONNECT_FAILED"); return false;
            }
        }
        std::vector<uint8_t> hello(4 + options.handshake.size());
        const uint32_t count = htonl(static_cast<uint32_t>(options.handshake.size()));
        memcpy(hello.data(), &count, 4); memcpy(hello.data() + 4, options.handshake.data(), options.handshake.size());
        if (!Transfer(hello.data(), hello.size(), true)) return false;
        uint32_t prefix = 0;
        if (!Transfer(reinterpret_cast<uint8_t *>(&prefix), 4, false)) return false;
        const size_t ackSize = ntohl(prefix);
        if (ackSize == 0 || ackSize > MAX_HELLO) { Fail("HARMONY_CAPTURE_ACK_SIZE_INVALID"); return false; }
        std::vector<uint8_t> ack(ackSize);
        if (!Transfer(ack.data(), ack.size(), false)) return false;
        std::unique_lock<std::mutex> lock(mutex_);
        snapshot_.ack.assign(reinterpret_cast<char *>(ack.data()), ack.size()); snapshot_.acknowledged = true;
        changed_.notify_all();
        changed_.wait(lock, [this] { return accepted_ || stopping_; });
        return accepted_ && !stopping_;
    }
    void Pump()
    {
        // At most one packet is buffered in each direction; a slow peer stops
        // reading its producer rather than silently dropping captured traffic.
        std::array<uint8_t, MTU + 4> outbound {}, inbound {};
        size_t outLength = 0, outPosition = 0, inPosition = 0, inLength = 4;
        bool packetToTun = false;
        while (!stopping_) {
            pollfd fds[3] {{cancel_[0], POLLIN, 0}, {tun_, static_cast<short>(packetToTun ? POLLOUT : outLength == 0 ? POLLIN : 0), 0},
                {carrier_, static_cast<short>((!packetToTun ? POLLIN : 0) | (outLength ? POLLOUT : 0)), 0}};
            const int n = poll(fds, 3, -1);
            if (n < 0 && errno == EINTR) continue;
            if (n < 0) { Fail("HARMONY_CAPTURE_POLL_FAILED"); return; }
            if (fds[0].revents || stopping_) return;
            if (packetToTun && (fds[1].revents & POLLOUT)) {
                const ssize_t sent = write(tun_, inbound.data() + 4, inLength - 4);
                if (sent < 0 && (errno == EAGAIN || errno == EINTR)) continue;
                if (sent != static_cast<ssize_t>(inLength - 4)) { Fail("HARMONY_CAPTURE_TUN_WRITE_FAILED"); return; }
                { std::lock_guard<std::mutex> lock(mutex_); snapshot_.toTun++; }
                packetToTun = false; inPosition = 0; inLength = 4;
            }
            if (outLength == 0 && !packetToTun && (fds[1].revents & POLLIN)) {
                // The extra byte makes an over-MTU TUN packet observable.
                std::array<uint8_t, MTU + 1> packet {};
                const ssize_t size = read(tun_, packet.data(), packet.size());
                if (size < 0 && (errno == EAGAIN || errno == EINTR)) continue;
                if (size <= 0 || !ValidPacket(packet.data(), static_cast<size_t>(size))) { Fail("HARMONY_CAPTURE_TUN_PACKET_INVALID"); return; }
                const uint32_t prefix = htonl(static_cast<uint32_t>(size));
                memcpy(outbound.data(), &prefix, 4); memcpy(outbound.data() + 4, packet.data(), size);
                outLength = static_cast<size_t>(size) + 4; outPosition = 0;
            }
            if (outLength && (fds[2].revents & POLLOUT)) {
                const ssize_t size = send(carrier_, outbound.data() + outPosition, outLength - outPosition, MSG_NOSIGNAL);
                if (size < 0 && (errno == EAGAIN || errno == EINTR)) continue;
                if (size <= 0) { Fail("HARMONY_CAPTURE_CARRIER_WRITE_FAILED"); return; }
                outPosition += static_cast<size_t>(size);
                if (outPosition == outLength) { outLength = 0; std::lock_guard<std::mutex> lock(mutex_); snapshot_.fromTun++; }
            }
            if (!packetToTun && (fds[2].revents & POLLIN)) {
                const ssize_t size = recv(carrier_, inbound.data() + inPosition, inLength - inPosition, 0);
                if (size < 0 && (errno == EAGAIN || errno == EINTR)) continue;
                if (size <= 0) { Fail(inPosition == 0 ? "HARMONY_CAPTURE_CARRIER_CLOSED" : "HARMONY_CAPTURE_FRAME_TRUNCATED"); return; }
                inPosition += static_cast<size_t>(size);
                if (inPosition == 4 && inLength == 4) {
                    uint32_t prefix = 0; memcpy(&prefix, inbound.data(), 4);
                    const size_t payload = ntohl(prefix);
                    if (payload < 20 || payload > MTU) { Fail("HARMONY_CAPTURE_FRAME_SIZE_INVALID"); return; }
                    inLength = payload + 4;
                } else if (inPosition == inLength) {
                    if (!ValidPacket(inbound.data() + 4, inLength - 4)) { Fail("HARMONY_CAPTURE_IP_PACKET_INVALID"); return; }
                    packetToTun = true;
                }
            }
            if ((fds[1].revents | fds[2].revents) & (POLLERR | POLLHUP | POLLNVAL)) {
                Fail("HARMONY_CAPTURE_TRANSPORT_CLOSED"); return;
            }
        }
    }
    void Run()
    {
        int signals[2] {-1, -1};
        if (pipe2(signals, O_CLOEXEC | O_NONBLOCK) != 0) Fail("HARMONY_CAPTURE_CANCEL_PIPE_FAILED");
        else {
            { std::lock_guard<std::mutex> lock(mutex_); cancel_[0] = signals[0]; cancel_[1] = signals[1]; }
            if (!Nonblocking(tun_)) Fail("HARMONY_CAPTURE_TUN_NONBLOCK_FAILED");
            else if (!stopping_ && Connect()) Pump();
        }
        std::lock_guard<std::mutex> lock(mutex_);
        std::string tunError, carrierError;
        CloseFD(tun_, tunError); snapshot_.tunClosed = tunError.empty();
        CloseFD(carrier_, carrierError); snapshot_.carrierClosed = carrierError.empty();
        closeConfirmed_ = tunError.empty() && carrierError.empty();
        if (snapshot_.error.empty()) snapshot_.error = !tunError.empty() ? tunError : carrierError;
        snapshot_.active = false; exited_ = true; changed_.notify_all();
    }
};
std::mutex registryMutex;
std::map<std::string, std::shared_ptr<Bridge>> registry;
napi_value Failure(napi_env env, const char *code) { napi_throw_error(env, code, code); return nullptr; }
bool Text(napi_env env, napi_value value, std::string &out, size_t maximum)
{
    napi_valuetype type; size_t size = 0;
    if (napi_typeof(env, value, &type) != napi_ok || type != napi_string || napi_get_value_string_utf8(env, value, nullptr, 0, &size) != napi_ok || size == 0 || size > maximum) return false;
    std::vector<char> bytes(size + 1); napi_get_value_string_utf8(env, value, bytes.data(), bytes.size(), &size); out.assign(bytes.data(), size);
    return out.find('\0') == std::string::npos;
}
bool Number(napi_env env, napi_value value, int64_t &out)
{
    double actual = 0;
    return napi_get_value_double(env, value, &actual) == napi_ok && actual >= -1 && actual <= 9007199254740991.0 &&
        napi_get_value_int64(env, value, &out) == napi_ok && static_cast<double>(out) == actual;
}
napi_value Property(napi_env env, napi_value value, const char *key) { napi_value out; return napi_get_named_property(env, value, key, &out) == napi_ok ? out : nullptr; }
napi_value Value(napi_env env, const Snapshot &state)
{
    napi_value result; napi_create_object(env, &result);
    auto text = [&](const char *key, const std::string &value) { napi_value v; napi_create_string_utf8(env, value.data(), value.size(), &v); napi_set_named_property(env, result, key, v); };
    auto flag = [&](const char *key, bool value) { napi_value v; napi_get_boolean(env, value, &v); napi_set_named_property(env, result, key, v); };
    auto count = [&](const char *key, uint64_t value) { napi_value v; napi_create_double(env, static_cast<double>(value), &v); napi_set_named_property(env, result, key, v); };
    text("bridgeId", state.id); text("ack", state.ack); text("error", state.error);
    flag("acknowledged", state.acknowledged); flag("active", state.active); flag("tunClosed", state.tunClosed);
    flag("carrierClosed", state.carrierClosed); flag("producersRetired", state.retired);
    count("packetsFromTun", state.fromTun); count("packetsToTun", state.toTun); return result;
}
struct Work { napi_async_work work; napi_deferred deferred; std::shared_ptr<Bridge> bridge; int64_t timeout = -1; bool start = false; Snapshot result; };
napi_value Async(napi_env env, const std::shared_ptr<Bridge> &bridge, bool start, int64_t timeout)
{
    auto *work = new Work {}; work->bridge = bridge; work->start = start; work->timeout = timeout;
    napi_value promise, name; napi_create_promise(env, &work->deferred, &promise); napi_create_string_utf8(env, "ViloxCaptureBridge", NAPI_AUTO_LENGTH, &name);
    const auto execute = [](napi_env, void *raw) { auto *w = static_cast<Work *>(raw); w->result = w->start ? w->bridge->Ready() : w->bridge->Join(w->timeout); };
    const auto complete = [](napi_env e, napi_status status, void *raw) {
        auto *w = static_cast<Work *>(raw);
        if (status == napi_ok) napi_resolve_deferred(e, w->deferred, Value(e, w->result));
        else { napi_value message, error; napi_create_string_utf8(e, "HARMONY_CAPTURE_ASYNC_UNCONFIRMED", NAPI_AUTO_LENGTH, &message); napi_create_error(e, nullptr, message, &error); napi_reject_deferred(e, w->deferred, error); }
        napi_delete_async_work(e, w->work); delete w;
    };
    const napi_status created = napi_create_async_work(env, nullptr, name, execute, complete, work, &work->work);
    if (created != napi_ok || napi_queue_async_work(env, work->work) != napi_ok) {
        bridge->Cancel(); if (start) bridge->Abandon();
        if (created == napi_ok) napi_delete_async_work(env, work->work);
        delete work; return Failure(env, "HARMONY_CAPTURE_ASYNC_ADMISSION_FAILED");
    }
    return promise;
}
napi_value Start(napi_env env, napi_callback_info info)
{
    size_t count = 2; napi_value args[2]; napi_get_cb_info(env, info, &count, args, nullptr, nullptr);
    int64_t fd, port, network; Options options;
    if (count != 2 || !Number(env, args[0], fd) || fd < 0 || fd > INT32_MAX ||
        !Text(env, Property(env, args[1], "bridgeId"), options.id, 256) || !Text(env, Property(env, args[1], "host"), options.host, 64) ||
        !Text(env, Property(env, args[1], "handshake"), options.handshake, MAX_HELLO) ||
        !Number(env, Property(env, args[1], "port"), port) || port <= 0 || port > 65535 ||
        !Number(env, Property(env, args[1], "networkId"), network) || network <= 0 || network > INT32_MAX) return Failure(env, "HARMONY_CAPTURE_BRIDGE_OPTIONS_INVALID");
    options.port = static_cast<int>(port); options.networkId = static_cast<int>(network);
    std::lock_guard<std::mutex> lock(registryMutex);
    if (registry.count(options.id)) return Failure(env, "HARMONY_CAPTURE_BRIDGE_ALREADY_ADMITTED");
    const int adopted = fcntl(static_cast<int>(fd), F_DUPFD_CLOEXEC, 0);
    if (adopted < 0) return Failure(env, "HARMONY_CAPTURE_TUN_DUP_FAILED");
    auto bridge = std::make_shared<Bridge>(adopted, std::move(options));
    registry[bridge->options.id] = bridge;
    napi_value promise = Async(env, bridge, true, -1);
    if (promise != nullptr) bridge->Start();
    return promise;
}
std::shared_ptr<Bridge> Find(napi_env env, napi_value value)
{
    std::string id; if (!Text(env, value, id, 256)) return nullptr;
    std::lock_guard<std::mutex> lock(registryMutex); const auto found = registry.find(id); return found == registry.end() ? nullptr : found->second;
}
napi_value Inspect(napi_env env, napi_callback_info info)
{
    size_t count = 1; napi_value arg; napi_get_cb_info(env, info, &count, &arg, nullptr, nullptr);
    const auto bridge = count == 1 ? Find(env, arg) : nullptr; if (!bridge) return Failure(env, "HARMONY_CAPTURE_BRIDGE_UNKNOWN"); return Value(env, bridge->Read());
}
napi_value Activate(napi_env env, napi_callback_info info)
{
    size_t count = 1; napi_value arg; napi_get_cb_info(env, info, &count, &arg, nullptr, nullptr);
    const auto bridge = count == 1 ? Find(env, arg) : nullptr;
    if (!bridge || !bridge->Activate()) return Failure(env, "HARMONY_CAPTURE_ACK_NOT_ACCEPTED");
    napi_value result; napi_get_undefined(env, &result); return result;
}
napi_value Wait(napi_env env, napi_callback_info info, bool stop)
{
    size_t count = 2; napi_value args[2]; napi_get_cb_info(env, info, &count, args, nullptr, nullptr); int64_t timeout = 0;
    const auto bridge = count == 2 ? Find(env, args[0]) : nullptr;
    if (!bridge || !Number(env, args[1], timeout) || timeout < -1) return Failure(env, "HARMONY_CAPTURE_WAIT_INVALID");
    if (stop) bridge->Cancel(); return Async(env, bridge, false, timeout);
}
napi_value WaitOnly(napi_env env, napi_callback_info info) { return Wait(env, info, false); }
napi_value Stop(napi_env env, napi_callback_info info) { return Wait(env, info, true); }
napi_value Release(napi_env env, napi_callback_info info)
{
    size_t count = 1; napi_value arg; napi_get_cb_info(env, info, &count, &arg, nullptr, nullptr);
    std::string id;
    if (count != 1 || !Text(env, arg, id, 256)) return Failure(env, "HARMONY_CAPTURE_BRIDGE_UNKNOWN");
    std::lock_guard<std::mutex> lock(registryMutex);
    const auto found = registry.find(id);
    if (found == registry.end()) return Failure(env, "HARMONY_CAPTURE_BRIDGE_UNKNOWN");
    if (!found->second->Read().retired) return Failure(env, "HARMONY_CAPTURE_BRIDGE_UNRETIRED");
    // In-flight NAPI ready/wait work retains its shared_ptr. The owner has
    // finished control-channel retirement and will no longer look up this ID.
    registry.erase(found);
    napi_value result; napi_get_undefined(env, &result); return result;
}
napi_value Init(napi_env env, napi_value exports)
{
    napi_property_descriptor properties[] = {
        {"start", nullptr, Start, nullptr, nullptr, nullptr, napi_default, nullptr}, {"activate", nullptr, Activate, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"snapshot", nullptr, Inspect, nullptr, nullptr, nullptr, napi_default, nullptr}, {"wait", nullptr, WaitOnly, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"stop", nullptr, Stop, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"release", nullptr, Release, nullptr, nullptr, nullptr, napi_default, nullptr}};
    napi_define_properties(env, exports, sizeof(properties) / sizeof(properties[0]), properties); return exports;
}
napi_module module {1, 0, nullptr, Init, "viloxcapture", nullptr, {nullptr}};
__attribute__((constructor)) void Register() { napi_module_register(&module); }
}
