#include <jni.h>

// The PhotoPick class, loaded once through the GioView's class loader: a
// thread Go attached sees only the system's classes.
static jclass photoClass;

// loadPhoto loads PhotoPick through view's class loader, once.
static void loadPhoto(JNIEnv *env, jobject view) {
	if (photoClass == NULL && view != NULL) {
		jclass vc = (*env)->GetObjectClass(env, view);
		jclass cc = (*env)->GetObjectClass(env, vc);
		jmethodID getLoader = (*env)->GetMethodID(env, cc, "getClassLoader", "()Ljava/lang/ClassLoader;");
		jobject loader = (*env)->CallObjectMethod(env, vc, getLoader);
		jclass lc = (*env)->GetObjectClass(env, loader);
		jmethodID load = (*env)->GetMethodID(env, lc, "loadClass", "(Ljava/lang/String;)Ljava/lang/Class;");
		jstring name = (*env)->NewStringUTF(env, "com.quanticstudios.pitwall.PhotoPick");
		jobject c = (*env)->CallObjectMethod(env, loader, load, name);
		if ((*env)->ExceptionCheck(env)) {
			(*env)->ExceptionClear(env);
			c = NULL;
		}
		if (c != NULL)
			photoClass = (jclass)(*env)->NewGlobalRef(env, c);
		(*env)->DeleteLocalRef(env, vc);
		(*env)->DeleteLocalRef(env, cc);
		(*env)->DeleteLocalRef(env, loader);
		(*env)->DeleteLocalRef(env, lc);
		(*env)->DeleteLocalRef(env, name);
		if (c != NULL)
			(*env)->DeleteLocalRef(env, c);
	}
}

// pitwallPhoto opens the picker (mode 0), reads the clipboard (1),
// starts taking keyboard images (2) or vibrates (3).
int pitwallPhoto(JavaVM *vm, jobject view, int mode) {
	JNIEnv *env;
	int attached = 0, rc = 0;
	if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) {
		if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK)
			return -1;
		attached = 1;
	}
	loadPhoto(env, view);
	if (photoClass == NULL) {
		rc = -1;
	} else {
		jmethodID m = (*env)->GetStaticMethodID(env, photoClass, "start", "(Landroid/view/View;I)V");
		if (m != NULL) (*env)->CallStaticVoidMethod(env, photoClass, m, view, (jint)mode);
	}
	if ((*env)->ExceptionCheck(env)) {
		(*env)->ExceptionClear(env);
		rc = -1;
	}
	if (attached)
		(*vm)->DetachCurrentThread(vm);
	return rc;
}

void pitwallPhotoBytes(JNIEnv *env, jbyteArray a, void *dst, jsize n) {
	(*env)->GetByteArrayRegion(env, a, 0, n, (jbyte *)dst);
}

int pitwallInstall(JavaVM *vm, jobject view, const char *path) {
	JNIEnv *env;
	int attached = 0, rc = 0;
	if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) {
		if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) return -1;
		attached = 1;
	}
	if (photoClass == NULL) {
		rc = -1;
	} else {
		jmethodID method = (*env)->GetStaticMethodID(env, photoClass, "install", "(Landroid/view/View;Ljava/lang/String;)V");
		jstring link = (*env)->NewStringUTF(env, path);
		if (method != NULL && link != NULL) (*env)->CallStaticVoidMethod(env, photoClass, method, view, link);
		if (link != NULL) (*env)->DeleteLocalRef(env, link);
	}
	if ((*env)->ExceptionCheck(env)) {
		(*env)->ExceptionClear(env);
		rc = -1;
	}
	if (attached) (*vm)->DetachCurrentThread(vm);
	return rc;
}

jsize pitwallPhotoLen(JNIEnv *jni, jbyteArray data) { return (*jni)->GetArrayLength(jni,data); }

// pitwallChars and pitwallRelease wrap a Java string's modified UTF-8, which
// is plain ASCII for the URI-encoded strings PhotoPick sends.
const char *pitwallChars(JNIEnv *jni, jstring s) { return s == NULL ? NULL : (*jni)->GetStringUTFChars(jni, s, NULL); }
void pitwallRelease(JNIEnv *jni, jstring s, const char *c) { if (c != NULL) (*jni)->ReleaseStringUTFChars(jni, s, c); }
jstring pitwallNewString(JNIEnv *jni, const char *s) { return (*jni)->NewStringUTF(jni, s); }

// pitwallOpenURL asks PhotoPick to open url: 1 when an app took it, 0 when
// none would, -1 when Java failed.
int pitwallOpenURL(JavaVM *vm, jobject view, const char *url) {
	JNIEnv *env;
	int attached = 0, rc = -1;
	if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) {
		if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) return -1;
		attached = 1;
	}
	loadPhoto(env, view);
	if (photoClass != NULL) {
		jmethodID method = (*env)->GetStaticMethodID(env, photoClass, "openURL", "(Landroid/view/View;Ljava/lang/String;)Z");
		jstring link = (*env)->NewStringUTF(env, url);
		if (method != NULL && link != NULL)
			rc = (*env)->CallStaticBooleanMethod(env, photoClass, method, view, link) ? 1 : 0;
		if (link != NULL) (*env)->DeleteLocalRef(env, link);
	}
	if ((*env)->ExceptionCheck(env)) {
		(*env)->ExceptionClear(env);
		rc = -1;
	}
	if (attached) (*vm)->DetachCurrentThread(vm);
	return rc;
}
