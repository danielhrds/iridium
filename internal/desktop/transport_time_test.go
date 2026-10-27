package desktop

import (
	"testing"
	"time"
)

func TestPlaybackTimecodes(t *testing.T) {
	for _, test := range []struct {
		value     time.Duration
		available bool
		want      string
	}{
		{0, false, "--:--:--.---"}, {-time.Second, true, "--:--:--.---"}, {0, true, "00:00:00.000"},
		{time.Hour + 2*time.Minute + 3*time.Second + 456789*time.Microsecond, true, "01:02:03.456"},
		{100 * time.Hour, true, "100:00:00.000"},
	} {
		if got := timecode(test.value, test.available); got != test.want {
			t.Errorf("got %s, want %s", got, test.want)
		}
	}
}
