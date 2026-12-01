#include <limits.h>
#include <node_api.h>
#include "libaisfixture.h"

static napi_value decode(napi_env env, napi_callback_info info) {
    napi_value arguments[1], result, count_value, bytes_value;
    size_t argc = 1, size = 0;
    char *data = NULL;
    int count = 0, bytes = 0;
    if (napi_get_cb_info(env, info, &argc, arguments, NULL, NULL) != napi_ok ||
        argc != 1 || napi_get_buffer_info(env, arguments[0], (void **)&data, &size) != napi_ok ||
        size > INT_MAX || ais_fixture_decode(data, (int)size, &count, &bytes) != 0) {
        napi_throw_error(env, NULL, "Invalid offline fixture");
        return NULL;
    }

    napi_create_object(env, &result);
    napi_create_int32(env, count, &count_value);
    napi_create_int32(env, bytes, &bytes_value);
    napi_set_named_property(env, result, "deltas", count_value);
    napi_set_named_property(env, result, "textBytes", bytes_value);
    return result;
}

static napi_value init(napi_env env, napi_value exports) {
    napi_value fn;
    napi_create_function(env, "decode", NAPI_AUTO_LENGTH, decode, NULL, &fn);
    napi_set_named_property(env, exports, "decode", fn);
    return exports;
}
NAPI_MODULE(ais_fixture, init)
