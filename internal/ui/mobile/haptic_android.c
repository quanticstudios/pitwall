#include <jni.h>

// pitwallAnimatorsOn is ValueAnimator.areAnimatorsEnabled: 1 or 0, or -1
// when Java failed. It needs API 26, and the APK's minimum is 28.
int pitwallAnimatorsOn(JavaVM *vm) {
	JNIEnv *env;
	int attached = 0, rc = -1;
	if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) {
		if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) return -1;
		attached = 1;
	}
	jclass c = (*env)->FindClass(env, "android/animation/ValueAnimator");
	if (c != NULL) {
		jmethodID m = (*env)->GetStaticMethodID(env, c, "areAnimatorsEnabled", "()Z");
		if (m != NULL) rc = (*env)->CallStaticBooleanMethod(env, c, m) ? 1 : 0;
		(*env)->DeleteLocalRef(env, c);
	}
	if ((*env)->ExceptionCheck(env)) {
		(*env)->ExceptionClear(env);
		rc = -1;
	}
	if (attached) (*vm)->DetachCurrentThread(vm);
	return rc;
}
