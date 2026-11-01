// Test-only public SDK boundary. Capture, lifecycle and NAPI exports above are
// the same production source; HTTP/2 header bytes come from real libcurl below.
napi_value EmitFixture(napi_env env, napi_callback_info info)
{
    size_t argc = 3; napi_value args[3]; std::string token, url;
    napi_get_cb_info(env, info, &argc, args, nullptr, nullptr);
    if (argc != 3 || !String(env, args[0], token) || !String(env, args[1], url)) return Fail(env, "bad fixture args");
    uint32_t length = 0; napi_get_array_length(env, args[2], &length);
    std::vector<std::string> lines(length);
    std::vector<OH_Http_Interceptor_Headers> headers(length);
    for (uint32_t index = 0; index < length; index++) {
        napi_value value; napi_get_element(env, args[2], index, &value);
        if (!String(env, value, lines[index])) return Fail(env, "bad fixture header");
        headers[index] = {lines[index].data(), index + 1 < length ? &headers[index + 1] : nullptr};
    }
    std::string tokenLine = "X-Lab-Grpc-Token: " + token;
    OH_Http_Interceptor_Headers tokenHeader {tokenLine.data(), nullptr};
    OH_Http_Interceptor_Request request {{url.data(), static_cast<uint32_t>(url.size())}, &tokenHeader};
    OH_Http_Interceptor_Response response {headers.empty() ? nullptr : headers.data()};
    int32_t modified = -1;
    if (hostObserver != nullptr) {
        if (hostObserver->handler(&request, &response, &modified) != OH_CONTINUE || modified != -1) return Fail(env, "observer modified transport");
    }
    return Undefined(env);
}
napi_value StateFixture(napi_env env, napi_callback_info)
{
    napi_value result, size, enabled;
    napi_create_object(env, &result);
    napi_create_uint32(env, static_cast<uint32_t>(pending.size()), &size);
    napi_get_boolean(env, installed, &enabled);
    napi_set_named_property(env, result, "pending", size);
    napi_set_named_property(env, result, "installed", enabled);
    return result;
}
napi_value SupportFixture(napi_env env, napi_callback_info info)
{
    size_t argc = 1; napi_value args[1];
    napi_get_cb_info(env, info, &argc, args, nullptr, nullptr);
    if (argc != 1 || napi_get_value_bool(env, args[0], &hostSupported) != napi_ok) return Fail(env, "bad fixture support");
    return Undefined(env);
}
void InitFixture(napi_env env, napi_value exports)
{
    napi_property_descriptor methods[] = {
        {"emit", nullptr, EmitFixture, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"state", nullptr, StateFixture, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"support", nullptr, SupportFixture, nullptr, nullptr, nullptr, napi_default, nullptr}
    };
    napi_define_properties(env, exports, 3, methods);
}
