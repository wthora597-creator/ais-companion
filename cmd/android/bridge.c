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
Java_app_ais_local_companion_CompanionService_startConfigNative(
    JNIEnv *env, jclass cls, jbyteArray configJson
) {
    if (configJson == NULL) return 1;
    jsize length = (*env)->GetArrayLength(env, configJson);
    if (length == 0) return 1;
    jboolean isCopy = JNI_FALSE;
    jbyte *value = (*env)->GetByteArrayElements(env, configJson, &isCopy);
    if (value == NULL) return 1;
    AIS_TRACE("before Go start");
    jint status = aisStartConfigBytes(value, length);
    AIS_TRACE("after Go start");
    if (isCopy == JNI_TRUE) {
        volatile jbyte *bytes = value;
        for (jsize i = 0; i < length; ++i) bytes[i] = 0;
    }
    (*env)->ReleaseByteArrayElements(env, configJson, value, JNI_ABORT);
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
    if (report == NULL) return NULL;
    jsize length = (jsize)strlen(report);
    jbyteArray result = (*env)->NewByteArray(env, length);
    if (result != NULL) (*env)->SetByteArrayRegion(env, result, 0, length, (jbyte *)report);
    free(report);
    return result;
}

JNIEXPORT jbyteArray JNICALL
Java_app_ais_local_companion_CompanionService_controlNative(JNIEnv *env, jclass cls, jbyteArray input) {
    jsize length = input == NULL ? 0 : (*env)->GetArrayLength(env, input);
    jboolean isCopy = JNI_FALSE;
    jbyte *data = length == 0 ? NULL : (*env)->GetByteArrayElements(env, input, &isCopy);
    if (length != 0 && data == NULL) return NULL;
    char *reply = aisControl(data, length);
    if (data != NULL) {
        if (isCopy == JNI_TRUE) {
            volatile jbyte *bytes = data;
            for (jsize i = 0; i < length; ++i) bytes[i] = 0;
        }
        (*env)->ReleaseByteArrayElements(env, input, data, JNI_ABORT);
    }
    if (reply == NULL) return NULL;
    jsize outLen = (jsize)strlen(reply);
    jbyteArray result = (*env)->NewByteArray(env, outLen);
    if (result != NULL) (*env)->SetByteArrayRegion(env, result, 0, outLen, (jbyte *)reply);
    free(reply);
    return result;
}

JNIEXPORT jbyteArray JNICALL
Java_app_ais_local_companion_CompanionService_pollEventsNative(JNIEnv *env, jclass cls) {
    char *events = aisPollEvents();
    if (events == NULL) return NULL;
    jsize length = (jsize)strlen(events);
    jbyteArray result = (*env)->NewByteArray(env, length);
    if (result != NULL) (*env)->SetByteArrayRegion(env, result, 0, length, (jbyte *)events);
    free(events);
    return result;
}

JNIEXPORT jstring JNICALL
Java_app_ais_local_companion_CompanionService_managedAccountNative(JNIEnv *env, jclass cls, jint action, jbyteArray input) {
    jsize length = input == NULL ? 0 : (*env)->GetArrayLength(env, input);
    jboolean isCopy = JNI_FALSE;
    jbyte *data = length == 0 ? NULL : (*env)->GetByteArrayElements(env, input, &isCopy);
    if (length != 0 && data == NULL) return NULL;
    char *state = aisManagedAccount(action, data, length);
    if (data != NULL) {
        if (isCopy == JNI_TRUE) {
            volatile jbyte *bytes = data;
            for (jsize i = 0; i < length; ++i) bytes[i] = 0;
        }
        (*env)->ReleaseByteArrayElements(env, input, data, JNI_ABORT);
    }
    if (state == NULL) return NULL;
    jstring result = (*env)->NewStringUTF(env, state);
    free(state);
    return result;
}
