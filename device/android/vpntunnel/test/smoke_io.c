#include <jni.h>
#include <sys/socket.h>
#include <sys/poll.h>
#include <unistd.h>
#include <errno.h>

JNIEXPORT jintArray JNICALL Java_VpnTunnelSmoke_packets(JNIEnv *env, jclass type) {
    (void)type;
    int pair[2];
    if (socketpair(AF_UNIX, SOCK_DGRAM, 0, pair) != 0) return NULL;
    jint values[] = {pair[0], pair[1]};
    jintArray result = (*env)->NewIntArray(env, 2);
    if (result) (*env)->SetIntArrayRegion(env, result, 0, 2, values);
    return result;
}
JNIEXPORT jboolean JNICALL Java_VpnTunnelSmoke_send(JNIEnv *env, jclass type, jint fd, jbyteArray bytes) {
    (void)type;
    jsize size = (*env)->GetArrayLength(env, bytes);
    jbyte *raw = (*env)->GetByteArrayElements(env, bytes, NULL);
    ssize_t sent = send(fd, raw, size, 0);
    (*env)->ReleaseByteArrayElements(env, bytes, raw, JNI_ABORT);
    return sent == size;
}
JNIEXPORT jbyteArray JNICALL Java_VpnTunnelSmoke_receive(JNIEnv *env, jclass type, jint fd, jint timeout) {
    (void)type;
    struct pollfd event = {fd, POLLIN, 0};
    if (poll(&event, 1, timeout) != 1) return NULL;
    char raw[65535];
    ssize_t size = recv(fd, raw, sizeof(raw), 0);
    if (size <= 0) return NULL;
    jbyteArray result = (*env)->NewByteArray(env, size);
    if (result) (*env)->SetByteArrayRegion(env, result, 0, size, (const jbyte *)raw);
    return result;
}
JNIEXPORT jboolean JNICALL Java_VpnTunnelSmoke_connected(JNIEnv *env, jclass type, jint fd) {
    (void)env; (void)type;
    struct sockaddr_storage address;
    socklen_t size = sizeof(address);
    return getpeername(fd, (struct sockaddr *)&address, &size) == 0;
}
JNIEXPORT void JNICALL Java_VpnTunnelSmoke_closeFd(JNIEnv *env, jclass type, jint fd) {
    (void)env; (void)type; close(fd);
}
