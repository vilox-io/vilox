#include <jni.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include "bridge.h"
#include "_cgo_export.h"

typedef struct {
    JavaVM *vm;
    jobject callbacks;
    jmethodID protect;
    jmethodID event;
    jmethodID resolve_dns;
    jmethodID cancel_dns;
} callback_bridge;

static jstring utf8_string(JNIEnv *env, const char *raw) {
    jsize length = (jsize)strlen(raw);
    jbyteArray bytes = (*env)->NewByteArray(env, length);
    if (!bytes) return NULL;
    (*env)->SetByteArrayRegion(env, bytes, 0, length, (const jbyte *)raw);
    if ((*env)->ExceptionCheck(env)) { (*env)->DeleteLocalRef(env, bytes); return NULL; }
    jclass type = (*env)->FindClass(env, "java/lang/String");
    jmethodID constructor = type ? (*env)->GetMethodID(env, type, "<init>", "([BLjava/lang/String;)V") : NULL;
    jstring charset = constructor ? (*env)->NewStringUTF(env, "UTF-8") : NULL;
    jstring result = charset ? (*env)->NewObject(env, type, constructor, bytes, charset) : NULL;
    if (charset) (*env)->DeleteLocalRef(env, charset);
    if (type) (*env)->DeleteLocalRef(env, type);
    (*env)->DeleteLocalRef(env, bytes);
    return result;
}

static void throw_error(JNIEnv *env, char *error) {
    if (!error) return;
    jclass type = (*env)->FindClass(env, "java/io/IOException");
    jmethodID constructor = type ? (*env)->GetMethodID(env, type, "<init>", "(Ljava/lang/String;)V") : NULL;
    jstring text = constructor ? utf8_string(env, error) : NULL;
    jobject exception = text ? (*env)->NewObject(env, type, constructor, text) : NULL;
    if (exception) { (*env)->Throw(env, exception); (*env)->DeleteLocalRef(env, exception); }
    if (text) (*env)->DeleteLocalRef(env, text);
    if (type) (*env)->DeleteLocalRef(env, type);
    free(error);
}

static void throw_start_error(JNIEnv *env, char *error, int fd_closed) {
    jclass type = (*env)->FindClass(env, "dev/vilox/mobile/vpn/NativeTunnel$StartFailure");
    jmethodID constructor = type ? (*env)->GetMethodID(env, type, "<init>", "(Ljava/lang/String;Z)V") : NULL;
    jstring text = constructor ? utf8_string(env, error) : NULL;
    jobject exception = text ? (*env)->NewObject(env, type, constructor, text, fd_closed ? JNI_TRUE : JNI_FALSE) : NULL;
    if (exception) { (*env)->Throw(env, exception); (*env)->DeleteLocalRef(env, exception); }
    if (text) (*env)->DeleteLocalRef(env, text);
    if (type) (*env)->DeleteLocalRef(env, type);
    free(error);
}

static JNIEnv *callback_env(callback_bridge *bridge, int *attached) {
    JNIEnv *env = NULL;
    *attached = 0;
    jint state = (*bridge->vm)->GetEnv(bridge->vm, (void **)&env, JNI_VERSION_1_6);
    if (state == JNI_OK) return env;
    if (state != JNI_EDETACHED) return NULL;
    /* Android's C JNI ABI types this parameter JNIEnv**, OpenJDK uses void**. */
#ifdef __ANDROID__
    if ((*bridge->vm)->AttachCurrentThread(bridge->vm, &env, NULL) != JNI_OK) return NULL;
#else
    if ((*bridge->vm)->AttachCurrentThread(bridge->vm, (void **)&env, NULL) != JNI_OK) return NULL;
#endif
    *attached = 1;
    return env;
}

int vilox_protect(uintptr_t token, int fd) {
    callback_bridge *bridge = (callback_bridge *)token;
    int attached;
    JNIEnv *env = callback_env(bridge, &attached);
    if (!env) return 0;
    jboolean result = (*env)->CallBooleanMethod(env, bridge->callbacks, bridge->protect, fd);
    if ((*env)->ExceptionCheck(env)) {
        /* The Go transport receives a protection failure, never success. */
        (*env)->ExceptionClear(env);
        result = JNI_FALSE;
    }
    if (attached) (*bridge->vm)->DetachCurrentThread(bridge->vm);
    return result == JNI_TRUE;
}

int vilox_event(uintptr_t token, const char *json) {
    callback_bridge *bridge = (callback_bridge *)token;
    int attached;
    JNIEnv *env = callback_env(bridge, &attached);
    if (!env) return 0;
    jstring text = utf8_string(env, json);
    jboolean result = JNI_FALSE;
    if (text) {
        result = (*env)->CallBooleanMethod(env, bridge->callbacks, bridge->event, text);
        (*env)->DeleteLocalRef(env, text);
    }
    if ((*env)->ExceptionCheck(env)) {
        /* A failed evidence callback stops the Go tunnel. */
        (*env)->ExceptionClear(env);
        result = JNI_FALSE;
    }
    if (attached) (*bridge->vm)->DetachCurrentThread(bridge->vm);
    return result == JNI_TRUE;
}

/* Copy the actual Java failure before detaching this native callback thread. */
static char *dns_exception(JNIEnv *env) {
    jthrowable failure = (*env)->ExceptionOccurred(env);
    if (!failure) return NULL;
    (*env)->ExceptionClear(env);
    jclass type = (*env)->GetObjectClass(env, failure);
    jmethodID describe = type ? (*env)->GetMethodID(env, type, "toString", "()Ljava/lang/String;") : NULL;
    jstring text = describe ? (*env)->CallObjectMethod(env, failure, describe) : NULL;
    char *result = NULL;
    if (!(*env)->ExceptionCheck(env) && text) {
        const char *raw = (*env)->GetStringUTFChars(env, text, NULL);
        if (raw) {
            result = strdup(raw);
            (*env)->ReleaseStringUTFChars(env, text, raw);
        }
    }
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    if (text) (*env)->DeleteLocalRef(env, text);
    if (type) (*env)->DeleteLocalRef(env, type);
    (*env)->DeleteLocalRef(env, failure);
    return result ? result : strdup("VPN_DNS_EXCEPTION_DETAIL_UNAVAILABLE");
}

int vilox_resolve_dns(uintptr_t token, const void *query, size_t query_length, void **answer, size_t *answer_length, char **error) {
    callback_bridge *bridge = (callback_bridge *)token;
    int attached;
    JNIEnv *env = callback_env(bridge, &attached);
    if (!env) { *error = strdup("VPN_DNS_JNI_ATTACH_FAILED"); return 0; }
    jbyteArray input = NULL, output = NULL;
    int ok = 0;
    if (query_length == 0 || query_length > 65535) {
        *error = strdup("VPN_DNS_QUERY_LENGTH_INVALID");
        goto done;
    }
    input = (*env)->NewByteArray(env, (jsize)query_length);
    if (input) (*env)->SetByteArrayRegion(env, input, 0, (jsize)query_length, query);
    if (!(*env)->ExceptionCheck(env) && input) {
        output = (*env)->CallObjectMethod(env, bridge->callbacks, bridge->resolve_dns, input);
    }
    if ((*env)->ExceptionCheck(env)) { *error = dns_exception(env); goto done; }
    if (!output) { *error = strdup("VPN_DNS_CALLBACK_NO_ANSWER"); goto done; }
    jsize size = (*env)->GetArrayLength(env, output);
    if (size == 0 || size > 65535) { *error = strdup("VPN_DNS_ANSWER_LENGTH_INVALID"); goto done; }
    *answer = malloc((size_t)size);
    if (!*answer) { *error = strdup("VPN_DNS_JNI_ALLOCATION_FAILED"); goto done; }
    (*env)->GetByteArrayRegion(env, output, 0, size, *answer);
    if ((*env)->ExceptionCheck(env)) { *error = dns_exception(env); goto done; }
    *answer_length = (size_t)size;
    ok = 1;
done:
    if (output) (*env)->DeleteLocalRef(env, output);
    if (input) (*env)->DeleteLocalRef(env, input);
    if (attached) (*bridge->vm)->DetachCurrentThread(bridge->vm);
    return ok;
}

char *vilox_cancel_dns(uintptr_t token) {
    callback_bridge *bridge = (callback_bridge *)token;
    int attached;
    JNIEnv *env = callback_env(bridge, &attached);
    if (!env) return strdup("VPN_DNS_JNI_ATTACH_FAILED");
    (*env)->CallVoidMethod(env, bridge->callbacks, bridge->cancel_dns);
    char *error = dns_exception(env);
    if (attached) (*bridge->vm)->DetachCurrentThread(bridge->vm);
    return error;
}

JNIEXPORT jlong JNICALL Java_dev_vilox_mobile_vpn_NativeTunnel_start(JNIEnv *env, jclass type, jint fd, jstring config, jobject callbacks) {
    (void)type;
    callback_bridge *bridge = calloc(1, sizeof(*bridge));
    if (!bridge) { int closed = close(fd) == 0; throw_start_error(env, strdup("VPN_JNI_ALLOCATION_FAILED"), closed); return 0; }
    (*env)->GetJavaVM(env, &bridge->vm);
    jclass callback_type = callbacks ? (*env)->GetObjectClass(env, callbacks) : NULL;
    if (callback_type) {
        bridge->protect = (*env)->GetMethodID(env, callback_type, "protect", "(I)Z");
        if (bridge->protect) bridge->event = (*env)->GetMethodID(env, callback_type, "onEvent", "(Ljava/lang/String;)Z");
        if (bridge->event) bridge->resolve_dns = (*env)->GetMethodID(env, callback_type, "resolveDns", "([B)[B");
        if (bridge->resolve_dns) bridge->cancel_dns = (*env)->GetMethodID(env, callback_type, "cancelDns", "()V");
        (*env)->DeleteLocalRef(env, callback_type);
    }
    if (!bridge->protect || !bridge->event || !bridge->resolve_dns || !bridge->cancel_dns || !config) {
        int closed = close(fd) == 0; free(bridge);
        if (!(*env)->ExceptionCheck(env)) throw_start_error(env, strdup("VPN_JNI_ARGUMENT_INVALID"), closed);
        return 0;
    }
    bridge->callbacks = (*env)->NewGlobalRef(env, callbacks);
    const char *raw = bridge->callbacks ? (*env)->GetStringUTFChars(env, config, NULL) : NULL;
    if (!raw) {
        close(fd);
        if (bridge->callbacks) (*env)->DeleteGlobalRef(env, bridge->callbacks);
        free(bridge);
        return 0;
    }
    char *error = NULL;
    int fd_closed = 0;
    jlong handle = ViloxTunnelStart(fd, (char *)raw, (uintptr_t)bridge, &error, &fd_closed);
    (*env)->ReleaseStringUTFChars(env, config, raw);
    if (!handle) {
        (*env)->DeleteGlobalRef(env, bridge->callbacks);
        free(bridge);
        throw_start_error(env, error, fd_closed);
    }
    return handle;
}

JNIEXPORT void JNICALL Java_dev_vilox_mobile_vpn_NativeTunnel_stop(JNIEnv *env, jclass type, jlong handle) {
    (void)type;
    throw_error(env, ViloxTunnelStop(handle));
}

JNIEXPORT jstring JNICALL Java_dev_vilox_mobile_vpn_NativeTunnel_waitForRetirement(JNIEnv *env, jclass type, jlong handle, jlong timeout) {
    (void)type;
    char *raw = ViloxTunnelWait(handle, timeout);
    jstring result = utf8_string(env, raw);
    free(raw);
    return result;
}

JNIEXPORT void JNICALL Java_dev_vilox_mobile_vpn_NativeTunnel_release(JNIEnv *env, jclass type, jlong handle) {
    (void)type;
    uintptr_t token = 0;
    char *error = ViloxTunnelRelease(handle, &token);
    if (error) { throw_error(env, error); return; }
    callback_bridge *bridge = (callback_bridge *)token;
    (*env)->DeleteGlobalRef(env, bridge->callbacks);
    free(bridge);
}
