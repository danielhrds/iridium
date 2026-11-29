//go:build native_smoke

package playback

/*
#cgo CXXFLAGS: -DVIDEO_EDITOR_NATIVE_TESTS
int video_test_event_batches(int *maximum, int *wakeups);
void video_test_fail_render(void);
*/
import "C"

import "os"

func smokeSoftwareDecode(path string) bool {
	return path != "" && path == os.Getenv("VIDEO_EDITOR_TEST_SOFTWARE_DECODE_PATH")
}

// SmokeFailNextRender injects one native render error in validation builds only.
func SmokeFailNextRender() { C.video_test_fail_render() }

var rendererReservedHook func()

// SmokeAfterRendererClientReserved installs a hook on the test's render thread.
func SmokeAfterRendererClientReserved(hook func()) {
	rendererReservedHook = hook
}

func afterRendererClientReserved() {
	if rendererReservedHook != nil {
		rendererReservedHook()
	}
}

func smokeEventBatches() (maximum, wakeups, result int) {
	var batch, wakes C.int
	code := C.video_test_event_batches(&batch, &wakes)
	return int(batch), int(wakes), int(code)
}
