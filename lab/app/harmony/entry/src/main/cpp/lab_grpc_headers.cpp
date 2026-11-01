#ifdef LAB_GRPC_HOST_TEST
#include <node_api.h>
#include "lab-http-stub.h"
#else
#include <napi/native_api.h>
#include <network/netstack/http_interceptor.h>
#include <dlfcn.h>
#endif
#include <cctype>
#include <map>
#include <mutex>
#include <string>
#include <vector>

namespace {
struct Pending {
    std::string url;
    bool completed = false;
    bool duplicate = false;
    std::vector<std::string> headers;
};
std::mutex lifecycleMutex;
std::mutex recordsMutex;
std::map<std::string, Pending> pending;
bool installed = false;
using InterceptorOperation = int32_t (*)(OH_Http_Interceptor *);
InterceptorOperation addInterceptor = nullptr;
InterceptorOperation removeInterceptor = nullptr;

std::string Trim(std::string value)
{
    const auto start = value.find_first_not_of(" \t\r\n");
    if (start == std::string::npos) return "";
    return value.substr(start, value.find_last_not_of(" \t\r\n") - start + 1);
}
std::string Token(OH_Http_Interceptor_Headers *headers)
{
    std::string token;
    for (auto header = headers; header != nullptr; header = header->next) {
        const std::string line = header->data == nullptr ? "" : header->data;
        const auto colon = line.find(':');
        if (colon == std::string::npos) continue;
        auto name = Trim(line.substr(0, colon));
        for (auto &character : name) character = static_cast<char>(std::tolower(static_cast<unsigned char>(character)));
        if (name != "x-lab-grpc-token") continue;
        if (!token.empty()) return "";
        token = Trim(line.substr(colon + 1));
    }
    return token;
}
OH_Interceptor_Result Capture(OH_Http_Interceptor_Request *request,
    OH_Http_Interceptor_Response *response, int32_t *)
{
    if (request == nullptr || response == nullptr || request->url.buffer == nullptr) return OH_CONTINUE;
    const auto token = Token(request->headers);
    const std::string url(request->url.buffer, request->url.length);
    std::lock_guard<std::mutex> lock(recordsMutex);
    const auto entry = pending.find(token);
    if (entry == pending.end() || entry->second.url != url) return OH_CONTINUE;
    auto &record = entry->second;
    if (record.completed) { record.duplicate = true; return OH_CONTINUE; }
    // The public read-only response interceptor receives the final raw header
    // list, including HTTP/2 trailers. Never modify or reissue this request.
    for (auto header = response->headers; header != nullptr; header = header->next) {
        if (header->data != nullptr) record.headers.emplace_back(header->data);
    }
    record.completed = true;
    return OH_CONTINUE;
}
OH_Http_Interceptor observer {0x4c475250, OH_STAGE_RESPONSE, OH_TYPE_READ_ONLY, Capture, 1};

bool LoadOperations()
{
    if (addInterceptor != nullptr && removeInterceptor != nullptr) return true;
#ifdef LAB_GRPC_HOST_TEST
    addInterceptor = OH_Http_AddReadOnlyInterceptor;
    removeInterceptor = OH_Http_RemoveInterceptor;
#else
    // API24 is an explicit gRPC requirement. Lazy public-symbol loading lets
    // older systems report unavailable before dispatching any RPC.
    static void *library = dlopen("libhttp_interceptor.so", RTLD_NOW | RTLD_LOCAL);
    if (library == nullptr) return false;
    addInterceptor = reinterpret_cast<InterceptorOperation>(dlsym(library, "OH_Http_AddReadOnlyInterceptor"));
    removeInterceptor = reinterpret_cast<InterceptorOperation>(dlsym(library, "OH_Http_RemoveInterceptor"));
#endif
    return addInterceptor != nullptr && removeInterceptor != nullptr;
}
napi_value Fail(napi_env env, const char *message)
{
    napi_throw_error(env, nullptr, message);
    return nullptr;
}
bool String(napi_env env, napi_value value, std::string &result)
{
    size_t size = 0;
    if (napi_get_value_string_utf8(env, value, nullptr, 0, &size) != napi_ok) return false;
    std::vector<char> bytes(size + 1);
    if (napi_get_value_string_utf8(env, value, bytes.data(), bytes.size(), &size) != napi_ok) return false;
    result.assign(bytes.data(), size);
    return true;
}
napi_value Undefined(napi_env env) { napi_value result; napi_get_undefined(env, &result); return result; }
napi_value Begin(napi_env env, napi_callback_info info)
{
    size_t argc = 2; napi_value args[2]; std::string token, url;
    napi_get_cb_info(env, info, &argc, args, nullptr, nullptr);
    if (argc != 2 || !String(env, args[0], token) || !String(env, args[1], url) || token.empty() || url.empty()) {
        return Fail(env, "LAB_GRPC_TRAILERS_INVALID_REGISTRATION");
    }
    std::lock_guard<std::mutex> lifecycle(lifecycleMutex);
    if (!LoadOperations()) return Fail(env, "LAB_GRPC_TRAILERS_UNAVAILABLE: public API24 required");
    if (!installed) {
        if (addInterceptor(&observer) != 0) return Fail(env, "LAB_GRPC_TRAILERS_UNAVAILABLE: interceptor registration rejected");
        installed = true;
    }
    std::lock_guard<std::mutex> lock(recordsMutex);
    if (pending.find(token) != pending.end()) return Fail(env, "LAB_GRPC_TRAILERS_DUPLICATE_TOKEN");
    pending.emplace(token, Pending {url, false, false, {}});
    return Undefined(env);
}
napi_value Read(napi_env env, napi_callback_info info)
{
    size_t argc = 1; napi_value args[1]; std::string token;
    napi_get_cb_info(env, info, &argc, args, nullptr, nullptr);
    if (argc != 1 || !String(env, args[0], token)) return Fail(env, "LAB_GRPC_TRAILERS_INVALID_TOKEN");
    std::lock_guard<std::mutex> lock(recordsMutex);
    const auto entry = pending.find(token);
    if (entry == pending.end() || !entry->second.completed) return Fail(env, "LAB_GRPC_STATUS_UNAVAILABLE");
    if (entry->second.duplicate) return Fail(env, "LAB_GRPC_TRAILERS_DUPLICATE_RESPONSE");
    napi_value result; napi_create_array_with_length(env, entry->second.headers.size(), &result);
    for (size_t index = 0; index < entry->second.headers.size(); index++) {
        napi_value value;
        napi_create_string_utf8(env, entry->second.headers[index].data(), entry->second.headers[index].size(), &value);
        napi_set_element(env, result, index, value);
    }
    return result;
}
napi_value Drop(napi_env env, napi_callback_info info)
{
    size_t argc = 1; napi_value args[1]; std::string token;
    napi_get_cb_info(env, info, &argc, args, nullptr, nullptr);
    if (argc != 1 || !String(env, args[0], token)) return Fail(env, "LAB_GRPC_TRAILERS_INVALID_TOKEN");
    std::lock_guard<std::mutex> lifecycle(lifecycleMutex);
    bool empty;
    { std::lock_guard<std::mutex> lock(recordsMutex); pending.erase(token); empty = pending.empty(); }
    // Never hold the callback's record mutex while unregistering its observer.
    if (empty && installed) {
        if (removeInterceptor(&observer) != 0) return Fail(env, "LAB_GRPC_TRAILERS_CLEANUP_FAILED");
        installed = false;
    }
    return Undefined(env);
}
#ifdef LAB_GRPC_HOST_TEST
#include "lab-grpc-host-fixture.inc"
#endif
napi_value Init(napi_env env, napi_value exports)
{
    napi_property_descriptor methods[] = {
        {"begin", nullptr, Begin, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"read", nullptr, Read, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"drop", nullptr, Drop, nullptr, nullptr, nullptr, napi_default, nullptr}
    };
    napi_define_properties(env, exports, 3, methods);
#ifdef LAB_GRPC_HOST_TEST
    InitFixture(env, exports);
#endif
    return exports;
}
}
#ifdef LAB_GRPC_HOST_TEST
NAPI_MODULE(labgrpc, Init)
#else
static napi_module module = {1, 0, nullptr, Init, "labgrpc", nullptr, {0}};
extern "C" __attribute__((constructor)) void RegisterLabGrpc() { napi_module_register(&module); }
#endif
