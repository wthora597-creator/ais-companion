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
Java_app_ais_local_companion_CompanionService_startNative(JNIEnv *env, jclass cls, jstring key, jlong expiresAtMillis) {
    AIS_TRACE("JNI start entry");
    if (key == NULL) return 1;
    const char *value = (*env)->GetStringUTFChars(env, key, NULL);
    if (value == NULL) return 1;
    AIS_TRACE("before Go start");
    jint status = aisStart((char *)value, (long long)expiresAtMillis);
    AIS_TRACE("after Go start");
    (*env)->ReleaseStringUTFChars(env, key, value);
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
