package mobile

/*
#include <jni.h>
int pitwallAnimatorsOn(JavaVM *vm);
*/
import "C"

import (
	"runtime"
	"unsafe"

	"gioui.org/app"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

func init() {
	tick = func() {
		photo.Lock()
		view := photo.view
		photo.Unlock()
		if view != 0 {
			callPhoto(view, 3)
		}
	}
}

// followSystemMotion stops the app's moves while Android's animations are
// off (Remove animations, or an animator duration scale of 0).
func followSystemMotion() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if on := C.pitwallAnimatorsOn((*C.JavaVM)(unsafe.Pointer(app.JavaVM()))); on >= 0 {
		anim.SetReduced(on == 0)
	}
}
