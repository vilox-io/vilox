#include <napi/native_api.h>
#include <network/netstack/net_ssl/net_ssl_c.h>
#include <curl/curl.h>
#include <openssl/ssl.h>
#include <algorithm>
#include <atomic>
#include <cctype>
#include <cstring>
#include <map>
#include <memory>
#include <mutex>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>
#include "ThirdPartyNotices.h"

namespace {
constexpr size_t MAX_REQUEST_FRAME = (1U << 20) + 5; // Server request payload limit plus its frame.
// EchoReply preserves the string field and adds count: a one-byte field tag
// followed by a uint64 varint of at most ten bytes (server/grpc.go).
constexpr size_t MAX_RESPONSE_FRAME = MAX_REQUEST_FRAME + 1 + 10;
// OpenHarmony netstack loads preset CA files from this system directory and
// user-installed CA files from per-user directories. The path and uid mapping
// match http_client_constant.cpp and http_exec.h in communication_netstack:
// USER_CERT_ROOT_PATH is the "0" user, and other users use getuid()/200000.
constexpr const char *SYSTEM_CA_PATH = "/etc/security/certificates";
constexpr const char *USER_CA_BASE_PATH = "/data/certificates/user_cacerts/";
constexpr const char *USER_CA_ROOT_PATH = "/data/certificates/user_cacerts/0/";
constexpr uid_t UID_TRANSFORM_DIVISOR = 200000;
struct Request;
struct Environment {
    std::map<std::string, Request *> pending; // Accessed only on the ArkTS thread.
    bool closing = false;
    napi_async_cleanup_hook_handle cleanup = nullptr;
};
struct Request {
    Environment *owner;
    napi_deferred deferred = nullptr;
    napi_async_work work = nullptr;
    std::string token, url, proxyHost, proxyUser, proxyPassword;
    CURL *client = nullptr;
    int32_t proxyPort = 0;
    std::vector<std::string> exclusions;
    std::vector<std::string> requestHeaders;
    std::vector<uint8_t> input, body;
    std::map<std::string, std::string> headers, trailers;
    std::atomic<bool> cancelled {false};
    bool tls = false;
    bool headersComplete = false;
    bool dispatched = false;
    long status = 0;
    long protocol = 0;
    std::string error, stage, code;
    int32_t nativeCode = -1;
    void Fail(const std::string &where, const std::string &reason, const std::string &message, int32_t native = -1)
    { stage = where; code = reason; error = message; nativeCode = native; }
};
std::once_flag curlInitialization;
CURLcode curlInitializationResult = CURLE_FAILED_INIT;

std::string Trim(const std::string &text)
{
    const auto first = text.find_first_not_of(" \t\r\n");
    if (first == std::string::npos) return "";
    return text.substr(first, text.find_last_not_of(" \t\r\n") - first + 1);
}
std::string Lower(std::string text)
{
    for (auto &c : text) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
    return text;
}
bool String(napi_env env, napi_value value, std::string &result)
{
    size_t size = 0;
    if (napi_get_value_string_utf8(env, value, nullptr, 0, &size) != napi_ok) return false;
    std::vector<char> bytes(size + 1);
    if (napi_get_value_string_utf8(env, value, bytes.data(), bytes.size(), &size) != napi_ok) return false;
    result.assign(bytes.data(), size);
    return result.find('\0') == std::string::npos;
}
bool PropertyString(napi_env env, napi_value object, const char *name, std::string &text, bool optional = false)
{
    napi_value value;
    bool present = false;
    if (napi_has_named_property(env, object, name, &present) != napi_ok) return false;
    if (!present) return optional;
    if (napi_get_named_property(env, object, name, &value) != napi_ok) return false;
    napi_valuetype type;
    if (optional && napi_typeof(env, value, &type) == napi_ok && type == napi_undefined) return true;
    return String(env, value, text);
}
napi_value Text(napi_env env, const std::string &text)
{
    napi_value value;
    napi_create_string_utf8(env, text.data(), text.size(), &value);
    return value;
}
napi_value Error(napi_env env, const Request &request)
{
    napi_value value, code;
    napi_create_error(env, nullptr, Text(env, request.error), &value);
    if (request.nativeCode >= 0) napi_create_int32(env, request.nativeCode, &code);
    else code = Text(env, request.code);
    napi_set_named_property(env, value, "code", code);
    napi_set_named_property(env, value, "stage", Text(env, request.stage));
    napi_value count;
    napi_create_uint32(env, request.dispatched ? 1 : 0, &count);
    napi_set_named_property(env, value, "requestCount", count);
    return value;
}
bool Excluded(const std::string &hostname, const std::vector<std::string> &exclusions)
{
    // Match NetworkKit's documented host exclusions, including domain suffixes.
    if (exclusions.size() == 1 && exclusions[0] == "*") return true;
    const auto host = Lower(hostname);
    for (auto exclusion : exclusions) {
        exclusion = Lower(exclusion);
        const auto scheme = exclusion.find("://");
        if (scheme != std::string::npos) exclusion.erase(0, scheme + 3);
        if (exclusion.empty() || exclusion == "*") continue;
        if (host == exclusion || (host.size() > exclusion.size() &&
            host.compare(host.size() - exclusion.size(), exclusion.size(), exclusion) == 0 &&
            host[host.size() - exclusion.size() - 1] == '.')) return true;
    }
    return false;
}
size_t OnHeader(char *data, size_t size, size_t count, void *user)
{
    auto &request = *static_cast<Request *>(user);
    const size_t length = size * count;
    const std::string line(data, length);
    if (line.compare(0, 5, "HTTP/") == 0) {
        // CONNECT/1xx headers belong to earlier blocks, not the final response.
        request.headers.clear(); request.trailers.clear(); request.headersComplete = false;
    } else if (Trim(line).empty()) {
        request.headersComplete = true;
    } else {
        const auto colon = line.find(':');
        if (colon != std::string::npos) {
            auto &fields = request.headersComplete ? request.trailers : request.headers;
            fields[Lower(Trim(line.substr(0, colon)))] = Trim(line.substr(colon + 1));
        }
    }
    return length;
}
size_t OnBody(char *data, size_t size, size_t count, void *user)
{
    auto &request = *static_cast<Request *>(user);
    const size_t length = size * count;
    if (length > MAX_RESPONSE_FRAME - request.body.size()) {
        request.Fail("response_body", "LAB_GRPC_MESSAGE_TOO_LARGE", "gRPC reply exceeds the Lab unary message limit");
        return 0;
    }
    request.body.insert(request.body.end(), data, data + length);
    return length;
}
int OnProgress(void *user, curl_off_t, curl_off_t, curl_off_t, curl_off_t)
{ return static_cast<Request *>(user)->cancelled.load() ? 1 : 0; }
int BeforeRequest(void *user, char *, char *, int, int)
{
    auto &request = *static_cast<Request *>(user);
    // curl can automatically replay REFUSED_STREAM or downgrade HTTP2. This
    // public callback runs before each protocol DO phase, including a replay.
    if (request.cancelled.load()) {
        request.Fail("request", "LAB_GRPC_CANCELLED", "gRPC request cancelled before dispatch");
        return CURL_PREREQFUNC_ABORT;
    }
    if (request.dispatched) {
        request.Fail("request", "LAB_GRPC_REPLAY_REFUSED", "Automatic gRPC request replay is disabled");
        return CURL_PREREQFUNC_ABORT;
    }
    if (request.tls) {
        curl_tlssessioninfo *tls = nullptr;
        const unsigned char *alpn = nullptr;
        unsigned int length = 0;
        if (curl_easy_getinfo(request.client, CURLINFO_TLS_SSL_PTR, &tls) == CURLE_OK &&
            tls && tls->backend == CURLSSLBACKEND_OPENSSL && tls->internals) {
            SSL_get0_alpn_selected(static_cast<SSL *>(tls->internals), &alpn, &length);
        }
        if (length != 2 || std::memcmp(alpn, "h2", 2) != 0) {
            request.Fail("tls_protocol", "LAB_GRPC_TLS_H2_REQUIRED", "TLS peer did not negotiate ALPN h2");
            return CURL_PREREQFUNC_ABORT;
        }
    }
    request.dispatched = true;
    return CURL_PREREQFUNC_OK;
}

bool IsDirectory(const char *path)
{
    struct stat info {};
    return path != nullptr && stat(path, &info) == 0 && S_ISDIR(info.st_mode);
}

std::string UserCaDirectory()
{
    return USER_CA_BASE_PATH + std::to_string(getuid() / UID_TRANSFORM_DIVISOR);
}

void AppendCaPath(std::vector<std::string> &paths, const std::string &path)
{
    if (path.empty() || !IsDirectory(path.c_str())) return;
    if (std::find(paths.begin(), paths.end(), path) == paths.end()) paths.push_back(path);
}

std::string CaPath()
{
    // OpenSSL loads hash-named files from each directory, like netstack's
    // SSL_CTX_load_verify_locations calls. The "0" root is also a valid user
    // scope; the current user directory is derived from the process uid.
    std::vector<std::string> paths;
    AppendCaPath(paths, SYSTEM_CA_PATH);
    AppendCaPath(paths, USER_CA_ROOT_PATH);
    AppendCaPath(paths, UserCaDirectory());
    AppendCaPath(paths, USER_CA_BASE_PATH);
    std::string joined;
    for (const auto &path : paths) {
        if (!joined.empty()) joined += ':';
        joined += path;
    }
    return joined;
}

void Execute(napi_env, void *data)
{
    auto &request = *static_cast<Request *>(data);
    if (request.cancelled.load()) {
        request.Fail("request", "LAB_GRPC_CANCELLED", "gRPC request cancelled before dispatch"); return;
    }
    std::call_once(curlInitialization, [] { curlInitializationResult = curl_global_init(CURL_GLOBAL_DEFAULT); });
    if (curlInitializationResult != CURLE_OK) {
        request.Fail("transport_init", "LAB_GRPC_TRANSPORT_INIT", curl_easy_strerror(curlInitializationResult),
            curlInitializationResult); return;
    }
    std::unique_ptr<CURLU, decltype(&curl_url_cleanup)> url(curl_url(), curl_url_cleanup);
    char *schemeValue = nullptr, *hostValue = nullptr;
    if (!url || curl_url_set(url.get(), CURLUPART_URL, request.url.c_str(), CURLU_NON_SUPPORT_SCHEME) != CURLUE_OK ||
        curl_url_get(url.get(), CURLUPART_SCHEME, &schemeValue, 0) != CURLUE_OK ||
        curl_url_get(url.get(), CURLUPART_HOST, &hostValue, 0) != CURLUE_OK) {
        curl_free(schemeValue); curl_free(hostValue);
        request.Fail("request_prepare", "LAB_GRPC_INVALID_URL", "Invalid gRPC URL"); return;
    }
    const std::string scheme(schemeValue), host(hostValue);
    curl_free(schemeValue); curl_free(hostValue);
    const bool tls = scheme == "https";
    request.tls = tls;
    if (!tls && scheme != "http") {
        request.Fail("request_prepare", "LAB_GRPC_INVALID_URL", "gRPC URL must use HTTP or HTTPS"); return;
    }
    if (!tls) {
        bool permitted = false;
        const auto policy = OH_Netstack_IsCleartextPermittedByHostName(host.c_str(), &permitted);
        if (policy != 0 || !permitted) {
            request.Fail("cleartext_policy", "LAB_GRPC_CLEARTEXT_NOT_PERMITTED",
                "System network security policy rejected cleartext gRPC", policy == 0 ? -1 : policy); return;
        }
    }
    std::unique_ptr<curl_slist, decltype(&curl_slist_free_all)> headers(nullptr, curl_slist_free_all);
    std::unique_ptr<CURL, decltype(&curl_easy_cleanup)> client(curl_easy_init(), curl_easy_cleanup);
    if (!client) { request.Fail("transport_init", "LAB_GRPC_TRANSPORT_INIT", "curl_easy_init failed"); return; }
    curl_slist *list = nullptr;
    for (const auto &header : request.requestHeaders) {
        auto *next = curl_slist_append(list, header.c_str());
        if (next == nullptr) {
            curl_slist_free_all(list);
            request.Fail("request_prepare", "LAB_GRPC_OUT_OF_MEMORY", "Unable to allocate HTTP headers"); return;
        }
        list = next;
    }
    headers.reset(list);
    char error[CURL_ERROR_SIZE] {};
    const bool useProxy = !request.proxyHost.empty() && !Excluded(host, request.exclusions);
    request.client = client.get();
    const std::string caPath = CaPath();
    const CURLcode options[] = {
        curl_easy_setopt(client.get(), CURLOPT_URL, request.url.c_str()),
        curl_easy_setopt(client.get(), CURLOPT_PROTOCOLS_STR, tls ? "https" : "http"),
        curl_easy_setopt(client.get(), CURLOPT_SSL_VERIFYPEER, 1L),
        curl_easy_setopt(client.get(), CURLOPT_SSL_VERIFYHOST, 2L),
        curl_easy_setopt(client.get(), CURLOPT_CAPATH, tls && !caPath.empty() ? caPath.c_str() : nullptr),
        curl_easy_setopt(client.get(), CURLOPT_POST, 1L),
        curl_easy_setopt(client.get(), CURLOPT_POSTFIELDS, request.input.data()),
        curl_easy_setopt(client.get(), CURLOPT_POSTFIELDSIZE_LARGE, static_cast<curl_off_t>(request.input.size())),
        curl_easy_setopt(client.get(), CURLOPT_HTTPHEADER, headers.get()),
        curl_easy_setopt(client.get(), CURLOPT_HTTP_VERSION, CURL_HTTP_VERSION_2_PRIOR_KNOWLEDGE),
        curl_easy_setopt(client.get(), CURLOPT_FOLLOWLOCATION, 0L),
        curl_easy_setopt(client.get(), CURLOPT_MAXREDIRS, 0L),
        curl_easy_setopt(client.get(), CURLOPT_FRESH_CONNECT, 1L),
        // Let libcurl send its normal HTTP/2 connection termination after a
        // unary response. The capture owner still records any unread tail or
        // retirement error; this does not weaken the transport gap contract.
        curl_easy_setopt(client.get(), CURLOPT_FORBID_REUSE, 0L),
        curl_easy_setopt(client.get(), CURLOPT_PREREQFUNCTION, BeforeRequest),
        curl_easy_setopt(client.get(), CURLOPT_PREREQDATA, &request),
        curl_easy_setopt(client.get(), CURLOPT_CONNECTTIMEOUT_MS, 10000L),
        curl_easy_setopt(client.get(), CURLOPT_TIMEOUT_MS, 10000L),
        curl_easy_setopt(client.get(), CURLOPT_NOSIGNAL, 1L),
        curl_easy_setopt(client.get(), CURLOPT_PROXY, useProxy ? request.proxyHost.c_str() : ""),
        curl_easy_setopt(client.get(), CURLOPT_PROXYPORT, static_cast<long>(request.proxyPort)),
        curl_easy_setopt(client.get(), CURLOPT_PROXYTYPE, CURLPROXY_HTTP),
        curl_easy_setopt(client.get(), CURLOPT_PROXYUSERNAME, request.proxyUser.c_str()),
        curl_easy_setopt(client.get(), CURLOPT_PROXYPASSWORD, request.proxyPassword.c_str()),
        curl_easy_setopt(client.get(), CURLOPT_NOPROXY, ""), // System exclusions were applied above, not host env vars.
        curl_easy_setopt(client.get(), CURLOPT_HEADERFUNCTION, OnHeader),
        curl_easy_setopt(client.get(), CURLOPT_HEADERDATA, &request),
        curl_easy_setopt(client.get(), CURLOPT_WRITEFUNCTION, OnBody),
        curl_easy_setopt(client.get(), CURLOPT_WRITEDATA, &request),
        curl_easy_setopt(client.get(), CURLOPT_XFERINFOFUNCTION, OnProgress),
        curl_easy_setopt(client.get(), CURLOPT_XFERINFODATA, &request),
        curl_easy_setopt(client.get(), CURLOPT_NOPROGRESS, 0L),
        curl_easy_setopt(client.get(), CURLOPT_ERRORBUFFER, error)
    };
    for (auto result : options) {
        if (result != CURLE_OK) {
            request.Fail("request_prepare", "LAB_GRPC_TRANSPORT_OPTIONS", curl_easy_strerror(result), result); return;
        }
    }
    const auto result = curl_easy_perform(client.get());
    // Native timeout/cancellation returns here before any object or Promise is
    // released. No ArkTS deadline races a still-running C callback.
    if (result != CURLE_OK) {
        if (request.error.empty()) request.Fail("request", "LAB_GRPC_TRANSPORT_FAILED",
            error[0] == '\0' ? curl_easy_strerror(result) : error, result);
        return;
    }
    curl_easy_getinfo(client.get(), CURLINFO_RESPONSE_CODE, &request.status);
    curl_easy_getinfo(client.get(), CURLINFO_HTTP_VERSION, &request.protocol);
    if (request.protocol != CURL_HTTP_VERSION_2_0) request.Fail("response_protocol", "LAB_GRPC_HTTP2_REQUIRED",
        "gRPC response did not use HTTP2");
}
void ReleaseEnvironment(Environment *owner)
{
    napi_remove_async_cleanup_hook(owner->cleanup);
    delete owner;
}
void BeginEnvironmentCleanup(napi_async_cleanup_hook_handle handle, void *data)
{
    auto *owner = static_cast<Environment *>(data);
    owner->closing = true; owner->cleanup = handle;
    for (const auto &entry : owner->pending) entry.second->cancelled.store(true);
    if (owner->pending.empty()) ReleaseEnvironment(owner);
}
napi_value Fields(napi_env env, const std::map<std::string, std::string> &fields)
{
    napi_value object; napi_create_object(env, &object);
    for (const auto &entry : fields) napi_set_named_property(env, object, entry.first.c_str(), Text(env, entry.second));
    return object;
}
void Complete(napi_env env, napi_status status, void *data)
{
    std::unique_ptr<Request> request(static_cast<Request *>(data));
    auto *owner = request->owner;
    owner->pending.erase(request->token);
    if (!owner->closing) {
        if (status != napi_ok && request->error.empty()) request->Fail("request", "LAB_GRPC_CANCELLED", "Native work cancelled");
        if (!request->error.empty()) napi_reject_deferred(env, request->deferred, Error(env, *request));
        else {
            napi_value response, code, body; void *bytes = nullptr;
            napi_create_object(env, &response);
            napi_create_int64(env, request->status, &code);
            napi_set_named_property(env, response, "responseCode", code);
            napi_create_uint32(env, request->dispatched ? 1 : 0, &code);
            napi_set_named_property(env, response, "requestCount", code);
            napi_set_named_property(env, response, "httpVersion", Text(env, "HTTP/2"));
            napi_set_named_property(env, response, "headers", Fields(env, request->headers));
            napi_set_named_property(env, response, "trailers", Fields(env, request->trailers));
            napi_create_arraybuffer(env, request->body.size(), &bytes, &body);
            if (!request->body.empty()) std::memcpy(bytes, request->body.data(), request->body.size());
            napi_set_named_property(env, response, "body", body);
            napi_resolve_deferred(env, request->deferred, response);
        }
    }
    napi_delete_async_work(env, request->work);
    if (owner->closing && owner->pending.empty()) ReleaseEnvironment(owner);
}
bool ReadArguments(napi_env env, napi_value *args, Request &request)
{
    if (!String(env, args[0], request.token) || request.token.empty() || !String(env, args[1], request.url)) return false;
    napi_value names; uint32_t count = 0;
    if (napi_get_property_names(env, args[2], &names) != napi_ok || napi_get_array_length(env, names, &count) != napi_ok) return false;
    for (uint32_t i = 0; i < count; i++) {
        napi_value key, value; std::string name, text;
        if (napi_get_element(env, names, i, &key) != napi_ok || !String(env, key, name) ||
            napi_get_property(env, args[2], key, &value) != napi_ok || !String(env, value, text) ||
            name.find_first_of("\r\n:") != std::string::npos || text.find_first_of("\r\n") != std::string::npos) return false;
        request.requestHeaders.push_back(name + ": " + text);
    }
    void *body = nullptr; size_t length = 0;
    if (napi_get_arraybuffer_info(env, args[3], &body, &length) != napi_ok || length < 5 || length > MAX_REQUEST_FRAME) return false;
    request.input.assign(static_cast<uint8_t *>(body), static_cast<uint8_t *>(body) + length);
    if (!PropertyString(env, args[4], "host", request.proxyHost) ||
        !PropertyString(env, args[4], "username", request.proxyUser, true) ||
        !PropertyString(env, args[4], "password", request.proxyPassword, true)) return false;
    napi_value port, exclusions;
    if (napi_get_named_property(env, args[4], "port", &port) != napi_ok ||
        napi_get_value_int32(env, port, &request.proxyPort) != napi_ok || request.proxyPort < 0 || request.proxyPort > 65535 ||
        napi_get_named_property(env, args[4], "exclusionList", &exclusions) != napi_ok ||
        napi_get_array_length(env, exclusions, &count) != napi_ok) return false;
    for (uint32_t i = 0; i < count; i++) {
        napi_value value; std::string exclusion;
        if (napi_get_element(env, exclusions, i, &value) != napi_ok || !String(env, value, exclusion)) return false;
        request.exclusions.push_back(exclusion);
    }
    return true;
}
napi_value Post(napi_env env, napi_callback_info info)
{
    size_t argc = 5; napi_value args[5]; void *data = nullptr;
    napi_get_cb_info(env, info, &argc, args, nullptr, &data);
    auto *owner = static_cast<Environment *>(data);
    auto request = std::make_unique<Request>(); request->owner = owner;
    if (argc != 5 || !ReadArguments(env, args, *request)) {
        napi_throw_type_error(env, "LAB_GRPC_INVALID_REQUEST", "Invalid unary gRPC request arguments"); return nullptr;
    }
    if (owner->closing || owner->pending.find(request->token) != owner->pending.end()) {
        napi_throw_error(env, "LAB_GRPC_REQUEST_UNAVAILABLE", "Request token is active or environment is closing"); return nullptr;
    }
    napi_value promise;
    napi_create_promise(env, &request->deferred, &promise);
    const auto created = napi_create_async_work(env, nullptr, Text(env, "LabGrpcPost"), Execute, Complete,
        request.get(), &request->work);
    const auto queued = created == napi_ok ? napi_queue_async_work(env, request->work) : created;
    if (queued != napi_ok) {
        request->Fail("request_prepare", "LAB_GRPC_QUEUE_FAILED", "Unable to queue native gRPC request");
        napi_reject_deferred(env, request->deferred, Error(env, *request));
        if (created == napi_ok) napi_delete_async_work(env, request->work);
        return promise;
    }
    owner->pending.emplace(request->token, request.get());
    request.release();
    return promise;
}
napi_value Cancel(napi_env env, napi_callback_info info)
{
    size_t argc = 1; napi_value arg; void *data = nullptr; std::string token;
    napi_get_cb_info(env, info, &argc, &arg, nullptr, &data);
    if (argc != 1 || !String(env, arg, token)) {
        napi_throw_type_error(env, "LAB_GRPC_INVALID_TOKEN", "Invalid gRPC cancellation token"); return nullptr;
    }
    auto *owner = static_cast<Environment *>(data);
    const auto entry = owner->pending.find(token);
    if (entry != owner->pending.end()) entry->second->cancelled.store(true);
    napi_value result; napi_get_undefined(env, &result); return result;
}
napi_value Init(napi_env env, napi_value exports)
{
    auto owner = std::make_unique<Environment>();
    if (napi_add_async_cleanup_hook(env, BeginEnvironmentCleanup, owner.get(), &owner->cleanup) != napi_ok) {
        napi_throw_error(env, "LAB_GRPC_INIT_FAILED", "Unable to register native request cleanup"); return nullptr;
    }
    napi_property_descriptor methods[] = {
        {"post", nullptr, Post, nullptr, nullptr, nullptr, napi_default, owner.get()},
        {"cancel", nullptr, Cancel, nullptr, nullptr, nullptr, napi_default, owner.get()}
    };
    napi_define_properties(env, exports, 2, methods);
    owner.release();
    return exports;
}
}
static napi_module module = {1, 0, nullptr, Init, "labgrpc", nullptr, {0}};
extern "C" __attribute__((constructor)) void RegisterLabGrpc() { napi_module_register(&module); }
