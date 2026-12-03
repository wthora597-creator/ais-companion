#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

#ifdef AIS_ANDROID_TRACE
#include <android/log.h>
#define AIS_TRACE(message) __android_log_write(ANDROID_LOG_INFO, "AISNativeProbe", message)
#else
#define AIS_TRACE(message) ((void)0)
#endif

JNIEXPORT jint JNICALL
Java_app_ais_local_companion_CompanionService_startNative(
    JNIEnv *env, jclass cls, jstring key, jlong expiresAtMillis, jstring cacheDir, jstring proxy
) {
    AIS_TRACE("JNI start entry");
    if (key == NULL) return 1;
    const char *value = (*env)->GetStringUTFChars(env, key, NULL);
    if (value == NULL) return 1;
    const char *cacheValue = cacheDir == NULL ? NULL : (*env)->GetStringUTFChars(env, cacheDir, NULL);
    const char *proxyValue = proxy == NULL ? NULL : (*env)->GetStringUTFChars(env, proxy, NULL);
    AIS_TRACE("before Go start");
    jint status = aisStart((char *)value, (long long)expiresAtMillis, (char *)cacheValue, (char *)proxyValue);
    AIS_TRACE("after Go start");
    if (proxyValue != NULL) (*env)->ReleaseStringUTFChars(env, proxy, proxyValue);
    if (cacheValue != NULL) (*env)->ReleaseStringUTFChars(env, cacheDir, cacheValue);
    (*env)->ReleaseStringUTFChars(env, key, value);
    return status;
}

JNIEXPORT jint JNICALL
Java_app_ais_local_companion_CompanionService_startConfigNative(
    JNIEnv *env, jclass cls, jstring configJson
) {
    if (configJson == NULL) return 1;
    const char *value = (*env)->GetStringUTFChars(env, configJson, NULL);
    if (value == NULL) return 1;
    jint status = aisStartConfig((char *)value);
    (*env)->ReleaseStringUTFChars(env, configJson, value);
    return status;
}

JNIEXPORT void JNICALL
Java_app_ais_local_companion_CompanionService_setFixtureSessionNative(JNIEnv *env, jclass cls, jlong expiresAtMillis) {
    aisSetFixtureSession((long long)expiresAtMillis);
}

JNIEXPORT void JNICALL
Java_app_ais_local_companion_CompanionService_stopNative(JNIEnv *env, jclass cls) {
    aisStop();
}

JNIEXPORT jbyteArray JNICALL
Java_app_ais_local_companion_CompanionService_diagnosticsNative(JNIEnv *env, jclass cls) {
    char *report = aisDiagnostics();
    jsize length = (jsize)strlen(report);
    jbyteArray result = (*env)->NewByteArray(env, length);
    if (result != NULL) (*env)->SetByteArrayRegion(env, result, 0, length, (jbyte *)report);
    free(report);
    return result;
}

JNIEXPORT jbyteArray JNICALL
Java_app_ais_local_companion_CompanionService_controlNative(JNIEnv *env, jclass cls, jbyteArray input) {
    jsize length = input == NULL ? 0 : (*env)->GetArrayLength(env, input);
    jbyte *data = length == 0 ? NULL : (*env)->GetByteArrayElements(env, input, NULL);
    if (length != 0 && data == NULL) return NULL;
    char *reply = aisControl(data, length);
    if (data != NULL) (*env)->ReleaseByteArrayElements(env, input, data, JNI_ABORT);
    jsize outLen = (jsize)strlen(reply);
    jbyteArray result = (*env)->NewByteArray(env, outLen);
    if (result != NULL) (*env)->SetByteArrayRegion(env, result, 0, outLen, (jbyte *)reply);
    free(reply);
    return result;
}

JNIEXPORT jbyteArray JNICALL
Java_app_ais_local_companion_CompanionService_pollEventsNative(JNIEnv *env, jclass cls) {
    char *events = aisPollEvents();
    jsize length = (jsize)strlen(events);
    jbyteArray result = (*env)->NewByteArray(env, length);
    if (result != NULL) (*env)->SetByteArrayRegion(env, result, 0, length, (jbyte *)events);
    free(events);
    return result;
}

JNIEXPORT jstring JNICALL
Java_app_ais_local_companion_CompanionService_managedAccountNative(JNIEnv *env, jclass cls, jint action, jbyteArray input) {
    jsize length = input == NULL ? 0 : (*env)->GetArrayLength(env, input);
    jbyte *data = length == 0 ? NULL : (*env)->GetByteArrayElements(env, input, NULL);
    if (length != 0 && data == NULL) return NULL;
    char *state = aisManagedAccount(action, data, length);
    if (data != NULL) (*env)->ReleaseByteArrayElements(env, input, data, JNI_ABORT);
    jstring result = (*env)->NewStringUTF(env, state);
    free(state);
    return result;
}
