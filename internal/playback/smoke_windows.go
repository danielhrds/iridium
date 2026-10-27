//go:build native_smoke

package playback

/*
#cgo CXXFLAGS: -DVIDEO_EDITOR_NATIVE_TESTS
int video_test_event_batches(int *maximum, int *wakeups);
*/
import "C"

func smokeEventBatches() (maximum, wakeups, result int) {
	var batch, wakes C.int
	code := C.video_test_event_batches(&batch, &wakes)
	return int(batch), int(wakes), int(code)
}
