//go:build native_smoke

package playback

import "testing"

func TestNativeEventBatchesYieldAndRearmWake(t *testing.T) {
	maximum, wakeups, result := smokeEventBatches()
	if result != 0 || maximum == 0 || wakeups == 0 {
		t.Fatalf("native event pump: maximum=%d wakeups=%d result=%d", maximum, wakeups, result)
	}
	t.Logf("event drain yielded at %d events per batch, rearmed %d wakes and surfaced queue overflow", maximum, wakeups)
}
