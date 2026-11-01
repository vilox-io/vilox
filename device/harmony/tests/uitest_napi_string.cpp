/*
 * Copyright (c) 2021-2022 Huawei Device Co., Ltd.
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

#include <node_api.h>
#include <string>

// Exercise the real NAPI string copy, not a JS slice or a fake successful SDK.
// JsStrToCppStr matches the official arkxtest NAPI boundary at commit
// f59296c77aac5037a9335c317af58de3a0c22ecb, uitest/napi/uitest_napi.cpp.
// GenericCallback JSON.stringify's its complete argument array before this.
namespace {
using std::string;
constexpr size_t NAPI_MAX_BUF_LEN = 1024;
#define NAPI_CALL_BASE(env, expression, failure) do { if ((expression) != napi_ok) return failure; } while (false)
string JsStrToCppStr(napi_env env, napi_value jsStr)
{
    if (jsStr == nullptr) return "";
    napi_valuetype type;
    NAPI_CALL_BASE(env, napi_typeof(env, jsStr, &type), "");
    if (type == napi_undefined || type == napi_null) return "";
    size_t bufSize = 0;
    char buf[NAPI_MAX_BUF_LEN] = {0};
    NAPI_CALL_BASE(env, napi_get_value_string_utf8(env, jsStr, buf, NAPI_MAX_BUF_LEN, &bufSize), "");
    return string(buf, bufSize);
}
napi_value Copy(napi_env env, napi_callback_info info)
{
    size_t argc = 1;
    napi_value argv[1], result;
    NAPI_CALL_BASE(env, napi_get_cb_info(env, info, &argc, argv, nullptr, nullptr), nullptr);
    const string copied = JsStrToCppStr(env, argc ? argv[0] : nullptr);
    NAPI_CALL_BASE(env, napi_create_string_utf8(env, copied.data(), copied.size(), &result), nullptr);
    return result;
}
napi_value Init(napi_env env, napi_value exports)
{
    napi_value function;
    NAPI_CALL_BASE(env, napi_create_function(env, "copy", NAPI_AUTO_LENGTH, Copy, nullptr, &function), nullptr);
    NAPI_CALL_BASE(env, napi_set_named_property(env, exports, "copy", function), nullptr);
    return exports;
}
}
NAPI_MODULE(uitest_napi_string, Init)
