package desktop

import (
	"math"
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

func TestBoundaryTimecodesPreserveSubMillisecondPrecision(t *testing.T) {
	for _, test := range []struct {
		value time.Duration
		want  string
	}{
		{12500 * time.Millisecond, "00:00:12.500"},
		{16666666667 * time.Nanosecond, "00:00:16.666666667"},
		{20833333333 * time.Nanosecond, "00:00:20.833333333"},
		{time.Hour + 123456789*time.Nanosecond, "01:00:00.123456789"},
	} {
		if got := boundaryTimecode(test.value); got != test.want {
			t.Fatalf("got %s want %s", got, test.want)
		}
		if got, err := parseTimecode(test.want); err != nil || got != test.value {
			t.Fatalf("precise timecode did not round-trip: %s / %v", got, err)
		}
	}
}

func TestParseTimecode(t *testing.T) {
	for _, value := range []time.Duration{0, time.Millisecond, time.Second / 60, 100*time.Hour + 123*time.Millisecond, time.Duration(math.MaxInt64)} {
		text := timecode(value, true)
		got, err := parseTimecode(text)
		if err != nil || got != value.Truncate(time.Millisecond) {
			t.Fatalf("parse %q: got %s, error=%v", text, got, err)
		}
	}
	for _, text := range []string{"", "-00:00:01.000", "+1:00:00.000", "1:00:00.000", "00:60:00.000", "00:00:60.000", "00:00:01", "00:00:01.00", "00:00:01.0000000000", "00:00:NaN.000", "99999999999999999999999999:00:00.000", "2562048:00:00.000", "00:00:01.00x"} {
		if _, err := parseTimecode(text); err == nil {
			t.Fatalf("accepted invalid timecode %q", text)
		}
	}
}
